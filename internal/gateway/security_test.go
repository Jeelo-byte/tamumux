package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
	"github.com/jeelo-byte/tamumux/internal/router"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/vault"
)

const secretID = "sk-canary0123456789abcdef"

// reply serves one fixed response from every account of the fixture.
func (f *fixture) reply(t *testing.T, status int, contentType, body string) {
	t.Helper()
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") && status == 200 && !strings.Contains(body, `"list"`) {
			f.mock.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(u.Close)
	for i := range f.accounts {
		f.accounts[i].BaseURL = u.URL
	}
}

func TestDailyExhaustionNeedsAffirmativeEvidence(t *testing.T) {
	const cc = api.BucketCommercialCloud
	for _, tt := range []struct {
		code, msg string
		want      bool
	}{
		{"daily_quota_exhausted", "", true},
		{"daily_quota_exhausted", "Daily commercial_cloud quota exhausted. Resets at midnight Central.", true},
		{"", "Your daily allowance is exhausted. It resets at midnight.", true},
		{"", "Daily budget of $20.00 has been exceeded; resets at 00:00 CST", true},
		{"", "You have used up your daily commercial_cloud quota, which resets at midnight and not before.", true},
		{"", "This is not a rate limit: daily quota exhausted, resets at midnight.", true},

		{"daily_quota_exhausted", "Daily quota is not exhausted. Temporary rate limit.", false},
		{"daily_quota_exhausted", "Allowance hasn\u2019t been exceeded", false},
		{"", "Your daily quota is not exhausted. It resets at midnight.", false},
		{"", "Your daily quota has not yet been fully exhausted and resets at midnight.", false},
		{"", "Daily allowance isn't used up; resets at midnight.", false},
		{"", "daily quota exhausted: false, reset: midnight", false},
		{"", "If your daily quota is exhausted, wait for the reset.", false},
		{"", "Requests stop once the daily budget is exceeded, until the reset.", false},
		{"", "Daily quota is nearly exhausted. Resets at midnight.", false},
		{"", "Rate limit exceeded. Daily quota resets at midnight.", false},
		{"", "Rate limit exceeded, daily quota resets at midnight.", false},
		{"", "Daily quota resets soon rate limit exceeded", false},
		{"", "Daily quota exhausted. Correction: quota not exhausted. Resets at midnight.", false},
		{"", "Daily quota exhausted.", false}, // no reset, as before
		{"", "Daily tamus_hosted quota exhausted. Resets at midnight.", false},
		{"rate_limit_exceeded", "Too many requests", false},
	} {
		if got := (wireError{Code: tt.code, Message: tt.msg}).daily(cc); got != tt.want {
			t.Errorf("%q %q: %v", tt.code, tt.msg, got)
		}
	}
}

func TestInvalidKeyNeedsAffirmativeEvidence(t *testing.T) {
	for _, tt := range []struct {
		code, msg string
		want      bool
	}{
		{"invalid_api_key", "Missing API key", true},
		{"api_key_revoked", "", true},
		{"", "Invalid API key", true},
		{"", "Incorrect API key provided: abc.", true},
		{"", "invalid x-api-key", true},
		{"", "Invalid or expired token", true},
		{"", "The API key is not valid. Please pass a valid API key.", true},
		{"", "Your API key has been revoked.", true},
		{"", "Your session has expired or the token is invalid. Please sign in again.", true},

		{"", "", false},
		{"", "Unauthorized", false},
		{"", "401 Unauthorized", false},
		{"", "Authentication service unavailable", false},
		{"", "Your API key does not expire", false},
		{"", "The API key is not invalid; try again later", false},
		{"", "This API key has not been revoked or expired.", false},
		{"", "This is not an invalid API key error", false},
		{"", "If the API key is invalid, replace it.", false},
		{"", "Check whether your API key is expired.", false},
		{"", "Invalid API key: false", false},
		{"", "API key is not valid for this model", false},
		{"", "Invalid model for this key", false},
		{"", "Your key lacks permission: invalid API key scope", false},
		{"invalid_api_key", "The key isn't revoked or expired", false},
		{"insufficient_permissions", "Invalid API key", false},
	} {
		for _, status := range []int{401, 403} {
			if got := (wireError{Code: tt.code, Message: tt.msg}).invalid(status); got != tt.want {
				t.Errorf("%d %q %q: %v", status, tt.code, tt.msg, got)
			}
		}
		if (wireError{Code: tt.code, Message: tt.msg}).invalid(400) {
			t.Errorf("400 %q condemned a key", tt.msg)
		}
	}
}

func TestAmbiguousDenialsKeepKeysAndBudgets(t *testing.T) {
	for _, tt := range []struct {
		name, body  string
		status      int
		invalidated bool
	}{
		{"bare 401", `{"detail":"Unauthorized"}`, 401, false},
		{"unreadable 401", `<html>gateway login</html>`, 401, false},
		{"negated 401", `{"error":{"message":"API key does not expire"}}`, 401, false},
		{"negated 429", `{"error":{"message":"Daily quota not exhausted, resets at midnight"}}`, 429, false},
		{"FastAPI 401", `{"detail":"Invalid API key"}`, 401, true},
		{"numeric code", `{"error":{"code":401,"message":"Invalid API key"}}`, 401, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := setup(t, mocktamu.Options{})
			f.reply(t, tt.status, "application/json", tt.body)
			w := f.do("POST", chatPath, prompt)
			if f.invalid["a"] != tt.invalidated || len(f.exhausted) != 0 {
				t.Fatal(w.Code, f.invalid, f.exhausted)
			}
			if !tt.invalidated && (w.Code != tt.status || len(f.outcomes) != 1) {
				t.Fatal("ambiguous denial was retried on another key", w.Code, f.outcomes)
			}
		})
	}
	// Discovery uses the same rule.
	f := setup(t, mocktamu.Options{})
	f.reply(t, 401, "application/json", `{"detail":"Unauthorized"}`)
	if _, err := f.RefreshModels(t.Context()); err == nil || len(f.invalid) != 0 {
		t.Fatal(err, f.invalid)
	}
}

func TestSecretShapedModelIDsAreRejected(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	f.reply(t, 200, "application/json", fmt.Sprintf(`{"object":"list","data":[{"id":"fine"},{"id":%q}]}`, secretID))
	if models, err := f.RefreshModels(t.Context()); err == nil {
		t.Fatal(models)
	}
	if models, _ := f.CachedModels(); len(models) != 0 {
		t.Fatal(models)
	}
	res, err := f.TestCredential(t.Context(), "a")
	if err != nil || res.OK || strings.Contains(fmt.Sprint(res), "canary") {
		t.Fatal(res, err)
	}
}

func TestSecretShapedResponseIDsAreNotPinned(t *testing.T) {
	const response = `{"id":%q,"status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`
	for _, stream := range []bool{false, true} {
		for id, want := range map[string]int{secretID: 0, "resp_1": 1} {
			f := setup(t, mocktamu.Options{})
			contentType, body := "application/json", fmt.Sprintf(response, id)
			if stream {
				contentType, body = "text/event-stream", "event: response.completed\ndata: {\"response\":"+body+"}\n\n"
			}
			f.reply(t, 200, contentType, body)
			w := f.do("POST", responsePath, fmt.Sprintf(`{"model":"mock-commercial","input":"hi","stream":%v}`, stream))
			if w.Code != 200 || len(f.pins) != want || len(f.outcomes) != 1 {
				t.Fatal(stream, id, w.Code, f.pins, f.outcomes)
			}
			if failed := f.outcomes[0].ReasonCode == "session_pin_failed"; failed != (want == 0) {
				t.Fatal(stream, id, f.outcomes[0].ReasonCode)
			}
		}
	}
}

func TestOutputLimitFollowsTheEndpoint(t *testing.T) {
	for _, tt := range []struct {
		fields          string
		chat, responses int64
	}{
		{``, 0, 0},
		{`,"max_tokens":0`, 0, 0},
		{`,"max_tokens":-5`, 0, 0},
		{`,"max_tokens":7`, 7, 0},
		{`,"max_tokens":7,"max_completion_tokens":9`, 9, 0},
		{`,"max_output_tokens":5`, 0, 5}, // means nothing to chat completions
	} {
		in, err := parseInput([]byte(`{"model":"m"` + tt.fields + `}`))
		if err != nil {
			t.Fatal(tt.fields, err)
		}
		if c, r := in.outputLimit(false), in.outputLimit(true); c != tt.chat || r != tt.responses {
			t.Errorf("%s: chat %d, responses %d", tt.fields, c, r)
		}
	}
	// A differently cased duplicate would be counted here but ignored upstream.
	if _, err := parseInput([]byte(`{"model":"m","max_tokens":900000,"MAX_TOKENS":1}`)); err == nil {
		t.Error("accepted an ambiguous output limit")
	}
}

// The hard cap must hold through the real router whatever name or limit is sent.
func TestHardCapCannotBeBypassed(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	upstream := mocktamu.NewServer(mocktamu.Options{})
	defer upstream.Close()
	v := vault.NewMemoryVault()
	_ = v.Set(localKeyRef, local)
	_ = v.Set("cred_a", keyA)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = st.UpsertAccount(api.Account{ID: "a", Name: "a", OwnerID: store.DefaultOwnerID, BudgetBucketID: store.DefaultCommercialBucketID, ProviderType: api.ProviderTAMU,
		BaseURL: upstream.URL(), UpstreamPrefix: "/openai", Enabled: true, SupportsStreaming: true, SupportsTools: true,
		AllowedModels: []string{"mock-commercial", "protected.unpriced-model"},
		ModelAliases:  map[string]string{"cheap": "mock-commercial", "free": "protected.unpriced-model"}})
	check(err)
	_, err = st.UpsertCredential(api.Credential{ID: "a", AccountID: "a", Alias: "a", Enabled: true, HasSecret: true, VaultRef: "cred_a"})
	check(err)
	// $0.10 is left. Only the resolved mock-commercial has a real price ($10/MTok out).
	for model, out := range map[string]int64{"mock-commercial": 10_000_000, "cheap": 1, "free": 1} {
		_, err = st.UpsertModelPrice(api.ModelPrice{ModelID: model, EffectiveFrom: time.Now().Add(-time.Hour), OutputMicroUSDPerMTok: out})
		check(err)
	}
	b, err := st.GetBucket(store.DefaultCommercialBucketID)
	check(err)
	b.HardCapEnabled, b.DailyLimitMicroUSD = true, 100_000
	_, err = st.UpsertBucket(b)
	check(err)

	gw := New(Options{Store: st, Router: router.New(st, nil), Vault: v})
	defer gw.Close()
	do := func(model, fields string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}]%s}`, model, fields)
		r := httptest.NewRequest("POST", chatPath, strings.NewReader(body))
		r.Host = "localhost:4000"
		r.Header.Set("Authorization", "Bearer "+local)
		w := httptest.NewRecorder()
		gw.Handler().ServeHTTP(w, r)
		return w
	}
	for _, tt := range []struct{ name, model, fields string }{
		{"omitted limit", "mock-commercial", ``},
		{"omitted limit through a cheap alias", "cheap", ``},
		{"large limit through a cheap alias", "cheap", `,"max_tokens":20000`},
		{"alias of an unpriced model", "free", `,"max_tokens":1`},
		{"limit for another endpoint", "mock-commercial", `,"max_output_tokens":1`},
		{"many choices", "mock-commercial", `,"max_tokens":1000,"n":50`},
	} {
		if w := do(tt.model, tt.fields); w.Code != 503 || upstream.Count() != 0 {
			t.Errorf("%s: %d after %d upstream calls", tt.name, w.Code, upstream.Count())
		}
	}
	w := do("cheap", `,"max_tokens":1000`)
	if w.Code != 200 || upstream.Count() != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	attempts, err := st.ListAttempts(w.Header().Get("X-TamuMux-Request-ID"))
	if err != nil || len(attempts) != 1 || attempts[0].ReservedMicroUSD != 10_000 || attempts[0].UpstreamModel != "mock-commercial" {
		t.Fatal(attempts, err)
	}
}
