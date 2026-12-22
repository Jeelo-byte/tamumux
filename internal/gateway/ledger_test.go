package gateway

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
	"github.com/jeelo-byte/tamumux/internal/router"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/vault"
)

// Exercise the exact daemon wiring against a disposable real SQLite ledger.
func TestLedgerIntegration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	upstream := mocktamu.NewServer(mocktamu.Options{KeyFaults: map[string]string{keyA: "invalid"}})
	defer upstream.Close()
	v := vault.NewMemoryVault()
	_ = v.Set(localKeyRef, local)
	for i, bucket := range []string{store.DefaultCommercialBucketID, store.DefaultHostedBucketID} {
		model := []string{"mock-commercial", "mock-hosted"}[i]
		_, err = st.UpsertAccount(api.Account{ID: bucket, Name: bucket, OwnerID: store.DefaultOwnerID, BudgetBucketID: bucket, ProviderType: api.ProviderTAMU, BaseURL: upstream.URL(), UpstreamPrefix: "/openai", Enabled: true, SupportsResponses: i == 0, SupportsStreaming: true, SupportsTools: true, FallbackEligible: i == 1, AllowedModels: []string{model}, MaxConcurrency: 2})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, k := range []string{keyA, keyB, "upstream-private-C"} {
		id := string(rune('a' + i))
		a := store.DefaultCommercialBucketID
		if i == 2 {
			a = store.DefaultHostedBucketID
		}
		_ = v.Set("cred_"+id, k)
		if _, err = st.UpsertCredential(api.Credential{ID: id, AccountID: a, Alias: "alias-" + id, Enabled: true, HasSecret: true, Priority: i + 1, VaultRef: "cred_" + id}); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := st.GetRoutingPolicy()
	if err != nil {
		t.Fatal(err)
	}
	policy.FallbackConsent = true
	policy.FallbackAccountID = store.DefaultHostedBucketID
	policy.FallbackModel = "mock-hosted"
	if _, err = st.UpsertRoutingPolicy(policy); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	clock := func() time.Time { return now }
	engine := router.New(st, clock)
	gw := New(Options{Store: st, Router: engine, Vault: v, Now: clock})
	defer gw.Close()
	do := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host = "localhost:4000"
		r.Header.Set("Authorization", "Bearer "+local)
		r.Header.Set("User-Agent", "opencode")
		w := httptest.NewRecorder()
		gw.Handler().ServeHTTP(w, r)
		return w
	}
	w := do(chatPath, streaming)
	if w.Code != 200 || upstream.Count() != 2 || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal(w.Code, w.Body.String(), upstream.History())
	}
	attempts, err := st.ListAttempts(w.Header().Get("X-TamuMux-Request-ID"))
	if err != nil || len(attempts) != 2 || !attempts[0].Finalized || attempts[0].Status != api.AttemptRejected || !attempts[1].Finalized || attempts[1].Status != api.AttemptCompleted || attempts[1].InputTokens != 17 || attempts[1].OutputTokens != 6 || attempts[1].ClientName != "opencode" || attempts[1].TokenProvenance != api.TokenMeasured || attempts[1].CostMicroUSD != nil {
		t.Fatal(err, attempts)
	}
	if c, _ := st.GetCredential("a"); c.State != api.CredStateInvalid {
		t.Fatal(c)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w := do(chatPath, prompt); w.Code != 200 {
				t.Error(w.Code, w.Body.String())
			}
		}()
	}
	wg.Wait()
	if engine.ActiveInFlight() != 0 || upstream.MaxConcurrent() > 2 {
		t.Fatal("reservation leak or concurrency exceeded")
	}
	w = do(responsePath, `{"model":"mock-commercial","input":"hi"}`)
	var response payload
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if a, c, m, ok, err := st.GetSessionPin(response.ID); err != nil || !ok || a != store.DefaultCommercialBucketID || c != "b" || m != "mock-commercial" {
		t.Fatal(a, c, m, ok, err)
	}
	upstream.SetFault(keyB, "validation")
	if w := do(chatPath, prompt); w.Code != 422 {
		t.Fatal(w.Code)
	}
	upstream.SetFault(keyB, "rate")
	before := upstream.Count()
	for range 2 {
		if w := do(chatPath, prompt); w.Code != 429 || w.Header().Get("Retry-After") == "" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if upstream.Count() != before+1 {
		t.Fatal("retried rate limit")
	}
	now = now.Add(5 * time.Second)
	upstream.SetFault(keyB, "quota-commercial")
	w = do(chatPath, prompt)
	if w.Code != 200 || w.Header().Get("X-TamuMux-Actual-Model") != "mock-hosted" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	if b, err := st.GetBucket(store.DefaultCommercialBucketID); err != nil || b.ExhaustedUntil == nil || !b.ExhaustedUntil.After(now) {
		t.Fatal(b, err)
	}
	for _, file := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		for _, secret := range []string{mocktamu.Canary, keyA, keyB, local, "private-prompt-canary", "Howdy"} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("private content in ledger")
			}
		}
	}
}
