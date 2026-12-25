package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
	"github.com/jeelo-byte/tamumux/internal/store"
)

func TestListenCollision(t *testing.T) {
	l, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	a := l.Addr().(*net.TCPAddr)
	if a.IP.String() != "127.0.0.1" {
		t.Fatal(a)
	}
	if l2, err := Listen(a.Port); err == nil {
		l2.Close()
		t.Fatal("duplicate listen")
	} else if !strings.Contains(err.Error(), "Settings") {
		t.Fatal(err)
	}
}

func TestAuthHostOriginAndAllowlist(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	for _, tt := range []struct {
		method, path, host, auth, origin string
		status                           int
	}{
		{"GET", "/healthz", "localhost:4000", "", "", 200},
		{"GET", "/healthz", "[::1]:4000", "", "https://approved.example", 200},
		{"GET", "/healthz", "127.0.0.1", "", "", 403},
		{"GET", "/healthz", "127.0.0.1:5000", "", "", 403},
		{"GET", "/healthz", "evil.example:4000", "", "", 403},
		{"GET", "/healthz", "localhost:4000", "", "https://evil.example", 403},
		{"GET", "/healthz", "localhost:4000", "", "*", 403},
		{"GET", "/v1/models", "localhost:4000", "", "", 401},
		{"GET", "/v1/models", "localhost:4000", "Bearer incorrect", "", 401},
		{"POST", chatPath, "localhost:4000", "Bearer " + keyA, "", 401},
		{"POST", responsePath, "localhost:4000", "Bearer " + local, "null", 403},
		{"GET", "/v1/models/0", "localhost:4000", "", "", 404},
		{"POST", "/openai/verify", "localhost:4000", "", "", 404},
		{"GET", "/api/v1/chats/stats/usage", "localhost:4000", "", "", 404},
		{"GET", "/control/v1/status", "localhost:4000", "", "", 404},
		{"GET", "/v1/%6dodels", "localhost:4000", "", "", 404},
		{"GET", "/v1/../v1/models", "localhost:4000", "", "", 404},
		{"HEAD", "/v1/models", "localhost:4000", "", "", 404},
		{"GET", chatPath, "localhost:4000", "", "", 404},
	} {
		w := f.do(tt.method, tt.path, prompt, func(r *http.Request) {
			r.Host = tt.host
			r.Header.Set("Authorization", tt.auth)
			r.Header.Set("Origin", tt.origin)
		})
		if w.Code != tt.status {
			t.Errorf("%v: %d", tt, w.Code)
		}
		var e api.OpenAIErrorResponse
		if tt.status != 200 && (json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Error.Code == "") {
			t.Error(w.Body.String())
		}
		if tt.status == 200 {
			var v map[string]string
			if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v) != 3 || v["status"] != "ok" || v["service"] != "tamumux" || v["version"] == "" {
				t.Fatal(w.Body.String())
			}
		}
	}
	for _, field := range []string{"Origin", "Authorization"} {
		w := f.do("GET", "/v1/models", "", func(r *http.Request) {
			r.Header.Add(field, "https://approved.example")
			r.Header.Add(field, "https://approved.example")
		})
		if w.Code < 400 {
			t.Fatal(field)
		}
	}
	_ = f.v.Set(localKeyRef, "replacement")
	if w := f.do("POST", chatPath, prompt); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if f.mock.Count() != 0 {
		t.Fatal("unauthorized request reached upstream")
	}
}

func TestExactMappingAndCredentialReplacement(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	raw := `{"model":"mock-commercial","stream":false,"metadata":{"id":9007199254740993},"tools":[{"function":{"name":"echo"}}],"response_format":{"type":"json_schema","json_schema":{"name":"a"}},"temperature":0.125,"messages":[{"role":"user","content":"hello"}]}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+keyA || r.Header.Get("Cookie") != "" || r.Header.Get("X-Title") != "" || r.Header.Get(mocktamu.FaultHeader) != "" {
			t.Error("unsafe headers")
		}
		if r.URL.RequestURI() != "/openai/chat/completions?bypass_system_prompt=false" {
			t.Error(r.URL)
		}
		b, _ := io.ReadAll(r.Body)
		if string(b) != raw {
			t.Error("changed payload")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer upstream.Close()
	f.accounts[0].BaseURL = upstream.URL + "/openai/"
	w := f.do("POST", chatPath+"?bypass_system_prompt=true", raw, func(r *http.Request) {
		r.Header.Set("X-Title", "OpenCode")
		r.Header.Set("Cookie", "private")
		r.Header.Set(mocktamu.FaultHeader, "invalid")
	})
	if w.Code != 200 || w.Header().Get("X-TamuMux-Request-ID") == "" || w.Header().Get("X-TamuMux-Actual-Model") != "mock-commercial" || w.Header().Get("X-TamuMux-Route-Reason") != "usage_aware" {
		t.Fatal(w.Code, w.Header())
	}
	if f.ConfirmedClients()["opencode"].IsZero() {
		t.Fatal("missing client")
	}
	if reason, model, alias := f.LastRoute(); reason != "usage_aware" || model != "mock-commercial" || alias != "alias-a" {
		t.Fatal(reason, model, alias)
	}
}
func TestNoRedirectOrReplay(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	var count atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	f.accounts[0].BaseURL = redirect.URL
	if w := f.do("POST", chatPath, prompt); w.Code != 502 || len(f.outcomes) != 1 || f.outcomes[0].Status != api.AttemptUncertain {
		t.Fatal(w.Code, f.outcomes)
	}
	if res, err := f.TestCredential(t.Context(), "a"); err != nil || res.OK {
		t.Fatal(res, err)
	}
	if count.Load() != 0 {
		t.Fatal("followed redirect")
	}
}
func TestModelsCacheRefreshStalenessAndCredentialTest(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	now := time.Now()
	f.opts.Now = func() time.Time { return now }
	for range 2 {
		w := f.do("GET", "/v1/models", "")
		if w.Code != 200 || w.Header().Get("X-TamuMux-Models-Stale") != "false" || !strings.Contains(w.Body.String(), "mock-hosted") || strings.Contains(w.Body.String(), "account_ids") {
			t.Fatal(w.Body.String())
		}
	}
	if f.mock.Count() != 2 {
		t.Fatal("cache miss", f.mock.Count())
	}
	models, stale := f.CachedModels()
	if stale || len(models) != 5 {
		t.Fatal(models)
	}
	models[0].AccountIDs[0] = "corrupt"
	if m, _ := f.CachedModels(); m[0].AccountIDs[0] == "corrupt" {
		t.Fatal("shared cache")
	}
	res, err := f.TestCredential(t.Context(), "a")
	if err != nil || !res.OK || res.ModelsCount != 5 || f.mock.Count() != 3 {
		t.Fatal(res, err)
	}
	for _, h := range f.mock.History() {
		if h.Path != "/openai/models" || h.Method != "GET" {
			t.Fatal(h)
		}
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"object":"list","data":[{"id":""}]}`)
	}))
	defer bad.Close()
	for i := range f.accounts {
		f.accounts[i].BaseURL = bad.URL
	}
	if _, err = f.RefreshModels(t.Context()); err == nil {
		t.Fatal("accepted invalid envelope")
	}
	now = now.Add(time.Hour)
	if w := f.do("GET", "/v1/models", ""); w.Code != 200 || w.Header().Get("X-TamuMux-Models-Stale") != "true" || !strings.Contains(w.Body.String(), `"stale":true`) {
		t.Fatal(w.Body.String())
	}
	f.policy.ActiveOwnerID = "other"
	if m, stale := f.CachedModels(); !stale || m != nil {
		t.Fatal("cache crossed owners")
	}
}

func TestPrivate422AndClientLabels(t *testing.T) {
	f := setup(t, mocktamu.Options{Faults: "validation"})
	events, stop := f.opts.Events.Subscribe()
	defer stop()
	w := f.do("POST", chatPath, prompt, func(r *http.Request) {
		r.Header.Set("X-TamuMux-Client", "opencode "+keyA)
		r.Header.Set("User-Agent", local)
	})
	if w.Code != 422 || len(f.audit) != 1 || len(f.outcomes) != 1 {
		t.Fatal(w.Code, f.audit)
	}
	var ev api.ControlEvent
	select {
	case ev = <-events:
	default:
		t.Fatal("no event")
	}
	all := fmt.Sprint(w.Body.String(), w.Header(), ev, f.audit, f.records, f.outcomes, f.ConfirmedClients())
	for _, secret := range []string{local, keyA, "private-prompt-canary", mocktamu.Canary, `"detail":`, `"input":`} {
		if strings.Contains(all, secret) {
			t.Error("sensitive content escaped")
		}
	}
}
func TestRejectAmbiguousOrMalformedJSON(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	for _, raw := range []string{`{}`, `null`, `{"model":"secret","model":"mock-commercial"}`, `{"model":"mock-commercial","MODEL":"other"}`, `{"model":"mock-commercial","stream":"true"}`, `{"model":"mock-commercial"}{}`} {
		if w := f.do("POST", chatPath, raw); w.Code != 400 {
			t.Fatal(raw, w.Code)
		}
	}
	if f.mock.Count() != 0 {
		t.Fatal("sent malformed requests")
	}
}

func TestDiscoverAcceptsOpenWebUIModelsWithoutObjectField(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/openai/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// Live TAMU Open WebUI returns {"data":[...]} without a top-level "object":"list" field.
		_, _ = w.Write([]byte(`{"data":[{"id":"claude-haiku-4-5","object":"model","owned_by":"openai"},{"id":"gpt-4.1-nano","object":"model","owned_by":"openai"}]}`))
	}))
	defer up.Close()

	f := setup(t, mocktamu.Options{})
	f.accounts[0].BaseURL = up.URL
	res, err := f.TestCredential(context.Background(), f.creds[0].ID)
	if err != nil || !res.OK || res.ModelsCount != 2 {
		t.Fatalf("expected Open WebUI envelope to pass discovery, got res=%+v err=%v", res, err)
	}
}

func TestCORSPreflightOptions(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	for _, tc := range []struct {
		path, origin string
		wantStatus   int
		wantMethods  string
	}{
		{"/healthz", "https://approved.example", http.StatusNoContent, "GET, OPTIONS"},
		{"/v1/models", "https://approved.example", http.StatusNoContent, "GET, OPTIONS"},
		{"/v1/chat/completions", "https://approved.example", http.StatusNoContent, "POST, OPTIONS"},
		{"/v1/responses", "https://approved.example", http.StatusNoContent, "POST, OPTIONS"},
		{"/v1/messages", "https://approved.example", http.StatusNoContent, "POST, OPTIONS"},
		{"/v1/messages/count_tokens", "https://approved.example", http.StatusNoContent, "POST, OPTIONS"},
		{"/v1/messages", "https://evil.example", http.StatusForbidden, ""},
		{"/v1/unknown", "https://approved.example", http.StatusNotFound, ""},
	} {
		w := f.do(http.MethodOptions, tc.path, "", func(r *http.Request) {
			r.Header.Del("Authorization")
			r.Header.Set("Origin", tc.origin)
		})
		if w.Code != tc.wantStatus {
			t.Errorf("OPTIONS %s origin=%s: got %d, want %d", tc.path, tc.origin, w.Code, tc.wantStatus)
		}
		if tc.wantMethods != "" {
			if got := w.Header().Get("Access-Control-Allow-Methods"); got != tc.wantMethods {
				t.Errorf("OPTIONS %s Allow-Methods=%q, want %q", tc.path, got, tc.wantMethods)
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.origin {
				t.Errorf("OPTIONS %s Allow-Origin=%q, want %q", tc.path, got, tc.origin)
			}
		}
	}
}

func TestUpdateSettingsLiveOriginsAndTimeouts(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	if w := f.do("GET", "/healthz", "", func(r *http.Request) {
		r.Header.Set("Origin", "https://later.example")
	}); w.Code != 403 {
		t.Fatalf("origin should start forbidden, got %d", w.Code)
	}
	next := config.DefaultSettings()
	next.InferencePort = 4000
	next.AllowedOrigins = []string{"https://later.example"}
	next.IdleTimeoutSeconds = 7
	next.ConnectTimeoutSeconds = 3
	next.TTFBTimeoutSeconds = 9
	next.ModelsCacheTTLSeconds = 11
	f.UpdateSettings(next)
	if w := f.do("GET", "/healthz", "", func(r *http.Request) {
		r.Header.Set("Origin", "https://later.example")
	}); w.Code != 200 {
		t.Fatalf("updated origin should be allowed, got %d %s", w.Code, w.Body.String())
	}
	if w := f.do("GET", "/healthz", "", func(r *http.Request) {
		r.Header.Set("Origin", "https://approved.example")
	}); w.Code != 403 {
		t.Fatalf("previous origin should be revoked, got %d", w.Code)
	}
	f.mu.RLock()
	idle, ttl := f.idle, f.ttl
	port := f.opts.Settings.InferencePort
	f.mu.RUnlock()
	if idle != 7*time.Second || ttl != 11*time.Second || port != 4000 {
		t.Fatalf("live snapshot idle=%s ttl=%s port=%d", idle, ttl, port)
	}
}

func TestExperimentalMultiAccountPoolDiscoveryAndFailover(t *testing.T) {
	t.Run("model discovery across owners and cache invalidation on toggle", func(t *testing.T) {
		owner2Up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/openai/models" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"owner2-special","object":"model","owned_by":"tamu"}]}`))
		}))
		defer owner2Up.Close()

		f := setup(t, mocktamu.Options{})
		f.buckets["commercial2"] = api.BudgetBucket{ID: "commercial2", OwnerID: "owner2", BucketKey: api.BucketCommercialCloud, ResetTimezone: "America/Chicago"}
		f.accounts = append(f.accounts, api.Account{ID: "commercial2", OwnerID: "owner2", BudgetBucketID: "commercial2", Enabled: true, ProviderType: api.ProviderMock, BaseURL: owner2Up.URL, UpstreamPrefix: "/openai", SupportsResponses: true, SupportsStreaming: true, SupportsTools: true})
		f.creds = append(f.creds, api.Credential{ID: "d", Alias: "alias-d", AccountID: "commercial2", VaultRef: "cred_d", Enabled: true, State: api.CredStateActive, HasSecret: true})
		_ = f.v.Set("cred_d", "upstream-private-D")

		// Disabled: only active owner's models are discovered.
		w := f.do("GET", "/v1/models", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "owner2-special") {
			t.Fatalf("disabled pooling should not discover owner2 models: %d %s", w.Code, w.Body.String())
		}

		// Toggling pooling on immediately invalidates cache and discovers owner2's models.
		f.policy.ExperimentalMultiAccountPool = true
		if _, stale := f.CachedModels(); !stale {
			t.Fatal("toggling ExperimentalMultiAccountPool on did not invalidate model cache")
		}
		models, err := f.RefreshModels(t.Context())
		if err != nil || !slices.ContainsFunc(models, func(m api.ModelInfo) bool { return m.ID == "owner2-special" }) {
			t.Fatalf("pooled control-plane refresh should discover models across owners: %v %v", models, err)
		}
		w = f.do("GET", "/v1/models", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "owner2-special") {
			t.Fatalf("default local key should see only its group's models: %d %s", w.Code, w.Body.String())
		}
		if _, err := f.RefreshModels(t.Context()); err != nil {
			t.Fatal(err)
		}

		// Toggling pooling off immediately invalidates cache and hides owner2's models again.
		f.policy.ExperimentalMultiAccountPool = false
		if _, stale := f.CachedModels(); !stale {
			t.Fatal("toggling ExperimentalMultiAccountPool off did not invalidate model cache")
		}
		w = f.do("GET", "/v1/models", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "owner2-special") {
			t.Fatalf("disabling pooling should hide owner2 models: %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("swaps to second bucket in the same group on daily_quota_exhausted without fallback consent", func(t *testing.T) {
		const keyD = "upstream-private-D"
		f := setup(t, mocktamu.Options{KeyFaults: map[string]string{keyA: "quota-commercial"}})
		f.policy.ExperimentalMultiAccountPool = true
		f.policy.FallbackConsent = false
		f.policy.MaxAttempts = 1 // verify pooling allows failover even when MaxAttempts is small
		f.buckets["commercial2"] = api.BudgetBucket{ID: "commercial2", OwnerID: store.DefaultOwnerID, BucketKey: api.BucketCommercialCloud, ResetTimezone: "America/Chicago"}
		f.accounts = append(f.accounts, api.Account{ID: "commercial2", OwnerID: store.DefaultOwnerID, BudgetBucketID: "commercial2", Enabled: true, ProviderType: api.ProviderMock, BaseURL: f.mock.URL(), UpstreamPrefix: "/openai", SupportsResponses: true, SupportsStreaming: true, SupportsTools: true})
		f.creds = append(f.creds, api.Credential{ID: "d", Alias: "alias-d", AccountID: "commercial2", VaultRef: "cred_d", Enabled: true, State: api.CredStateActive, HasSecret: true})
		_ = f.v.Set("cred_d", keyD)

		w := f.do("POST", chatPath, prompt)
		if w.Code != 200 {
			t.Fatalf("expected pooled quota failover to succeed, got %d %s", w.Code, w.Body.String())
		}
		if len(f.exhausted) != 1 || f.exhausted["commercial"].IsZero() {
			t.Fatalf("expected primary commercial bucket marked exhausted, got %+v", f.exhausted)
		}
		if _, _, alias := f.LastRoute(); alias != "alias-d" {
			t.Fatalf("expected request served by second account's alias-d, got %q", alias)
		}
		if f.mock.Count() != 2 {
			t.Fatalf("expected 2 upstream attempts (quota fail + pooled retry), got %d", f.mock.Count())
		}
	})

	t.Run("swaps to second bucket in the same group on 429 rate_limited", func(t *testing.T) {
		const keyD = "upstream-private-D"
		f := setup(t, mocktamu.Options{RetryAfter: 10 * time.Second, KeyFaults: map[string]string{keyA: "rate"}})
		f.policy.ExperimentalMultiAccountPool = true
		f.policy.FallbackConsent = false
		f.buckets["commercial2"] = api.BudgetBucket{ID: "commercial2", OwnerID: store.DefaultOwnerID, BucketKey: api.BucketCommercialCloud, ResetTimezone: "America/Chicago"}
		f.accounts = append(f.accounts, api.Account{ID: "commercial2", OwnerID: store.DefaultOwnerID, BudgetBucketID: "commercial2", Enabled: true, ProviderType: api.ProviderMock, BaseURL: f.mock.URL(), UpstreamPrefix: "/openai", SupportsResponses: true, SupportsStreaming: true, SupportsTools: true})
		f.creds = append(f.creds, api.Credential{ID: "d", Alias: "alias-d", AccountID: "commercial2", VaultRef: "cred_d", Enabled: true, State: api.CredStateActive, HasSecret: true})
		_ = f.v.Set("cred_d", keyD)

		w := f.do("POST", chatPath, prompt)
		if w.Code != 200 {
			t.Fatalf("expected pooled 429 failover to succeed, got %d %s", w.Code, w.Body.String())
		}
		if !f.cooldown["a"].After(time.Now()) {
			t.Fatalf("expected primary credential marked rate-limit cooldown, got %+v", f.cooldown)
		}
		if _, _, alias := f.LastRoute(); alias != "alias-d" {
			t.Fatalf("expected request served by second account's alias-d, got %q", alias)
		}
		if f.mock.Count() != 2 {
			t.Fatalf("expected 2 upstream attempts (429 + pooled retry), got %d", f.mock.Count())
		}
	})
}
