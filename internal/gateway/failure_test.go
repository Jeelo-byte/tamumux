package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
)

func TestConfirmedInvalidKeyRotation(t *testing.T) {
	for _, mode := range []string{"invalid", "invalid403"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, mocktamu.Options{KeyFaults: map[string]string{keyA: mode}})
			w := f.do("POST", chatPath, prompt)
			history := f.mock.History()
			if w.Code != 200 || !f.invalid["a"] || f.invalid["b"] || len(history) != 2 || history[0].KeyNumber == history[1].KeyNumber {
				t.Fatal(w.Code, f.invalid, history)
			}
			if len(f.records) != 1 || len(f.outcomes) != 2 || f.outcomes[0].Status != api.AttemptRejected || f.outcomes[1].Status != api.AttemptCompleted || f.audit[0].LocalRequestID != f.audit[1].LocalRequestID || f.audit[0].AttemptID == f.audit[1].AttemptID {
				t.Fatal(f.outcomes)
			}
		})
	}
}
func TestRateLimitSharedAcrossKeys(t *testing.T) {
	for _, mode := range []string{"rate", "rate-date", "rate-bare"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t, mocktamu.Options{RetryAfter: 10 * time.Second, KeyFaults: map[string]string{keyA: mode}})
			f.policy.FallbackConsent = true
			w := f.do("POST", chatPath, prompt)
			retry := w.Header().Get("Retry-After")
			if w.Code != 429 || retry == "" || len(f.exhausted) != 0 || len(f.invalid) != 0 || !f.cooldown["a"].After(time.Now()) {
				t.Fatal(w.Code, retry, f.cooldown)
			}
			if mode == "rate" && retry != "10" {
				t.Fatal(retry)
			}
			if mode == "rate-date" {
				if d, err := http.ParseTime(retry); err != nil || !d.Equal(f.cooldown["a"]) {
					t.Fatal(d, err)
				}
			}
			f.invalid["a"] = true // simulate a selector returning a sibling
			if w := f.do("POST", chatPath, prompt); w.Code != 429 || f.mock.Count() != 1 {
				t.Fatal("rotated through fair-use limit", w.Code, f.mock.Count())
			}
		})
	}
	now := time.Now()
	for n := range 20 {
		when, _ := retryAt(now, "bogus", n)
		if when.Sub(now) < time.Second || when.Sub(now) > 65*time.Second {
			t.Fatal("backoff bounds")
		}
	}
}
func TestExplicitQuotaAndConsent(t *testing.T) {
	for _, tt := range []struct {
		name    string
		consent bool
		raw     string
		status  int
	}{
		{"no_consent", false, prompt, 429},
		{"opt_in", true, prompt, 200},
		{"no_tool_continuation", true, `{"model":"mock-commercial","messages":[{"role":"assistant","content":"history"},{"role":"tool","content":"result"}]}`, 429},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reset := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
			f := setup(t, mocktamu.Options{KeyFaults: map[string]string{keyA: "quota-commercial"}, ResetAt: reset})
			f.policy.FallbackConsent = tt.consent
			w := f.do("POST", chatPath, tt.raw)
			if w.Code != tt.status || !f.exhausted["commercial"].Equal(reset) || len(f.exhausted) != 1 {
				t.Fatal(w.Code, f.exhausted)
			}
			if tt.status == 200 {
				if f.mock.Count() != 2 || f.mock.History()[1].Model != "mock-hosted" || w.Header().Get("X-TamuMux-Actual-Model") != "mock-hosted" || w.Header().Get("X-TamuMux-Route-Reason") != "quota_fallback" || !f.records[0].FallbackUsed {
					t.Fatal(w.Header(), f.mock.History())
				}
			} else if f.mock.Count() != 1 {
				t.Fatal("unexpected fallback")
			}
		})
	}
	f := setup(t, mocktamu.Options{Faults: "quota-hosted"})
	if w := f.do("POST", chatPath, prompt); w.Code != 429 || len(f.exhausted) != 0 {
		t.Fatal("mismatched evidence exhausted bucket")
	}
	other := setup(t, mocktamu.Options{Faults: "quota-hosted"})
	if w := other.do("POST", chatPath, strings.Replace(prompt, "mock-commercial", "mock-hosted", 1)); w.Code != 429 || len(other.exhausted) != 1 || !other.exhausted["hosted"].After(time.Now()) {
		t.Fatal(other.exhausted)
	}
}

func TestFinalDenialsAndAmbiguousAcceptance(t *testing.T) {
	for _, tt := range []struct {
		mode    string
		status  int
		outcome api.AttemptStatus
	}{
		{"policy400", 400, api.AttemptRejected}, {"policy403", 403, api.AttemptRejected}, {"validation", 422, api.AttemptRejected}, {"500", 502, api.AttemptUncertain},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			f := setup(t, mocktamu.Options{Faults: tt.mode})
			f.policy.FallbackConsent = true
			w := f.do("POST", chatPath, prompt)
			if w.Code != tt.status || f.mock.Count() != 1 || len(f.invalid) != 0 || len(f.outcomes) != 1 || f.outcomes[0].Status != tt.outcome || f.outcomes[0].CostMicroUSD != nil {
				t.Fatal(w.Code, f.outcomes)
			}
		})
	}
}
func TestUnavailableAndBoundedAttempts(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	f.unavailable = true
	if w := f.do("POST", chatPath, prompt); w.Code != 503 || f.mock.Count() != 0 || !strings.Contains(w.Body.String(), "no_eligible_route") {
		t.Fatal(w.Code, w.Body.String())
	}
	f.unavailable = false
	f.policy.MaxAttempts = 1
	f.mock.SetFault(keyA, "invalid")
	if w := f.do("POST", chatPath, prompt); w.Code != 503 || f.mock.Count() != 1 {
		t.Fatal(w.Code, f.mock.Count())
	}
}
func TestHeaderTimeoutAndInvalidSuccessBody(t *testing.T) {
	for _, stall := range []bool{true, false} {
		f := setup(t, mocktamu.Options{})
		u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if stall {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(200 * time.Millisecond):
					return
				}
			}
			_, _ = w.Write([]byte(`{"error":{"message":"private-prompt-canary"}}`))
		}))
		f.accounts[0].BaseURL = u.URL
		f.client.Transport.(*http.Transport).ResponseHeaderTimeout = 50 * time.Millisecond
		w := f.do("POST", chatPath, prompt)
		u.Close()
		if w.Code != 502 || strings.Contains(w.Body.String(), "private-prompt-canary") || f.calls != 1 || f.outcomes[0].Status != api.AttemptUncertain {
			t.Fatal(w.Code, f.outcomes)
		}
	}
}
