package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
	"github.com/jeelo-byte/tamumux/internal/store"
	"github.com/jeelo-byte/tamumux/internal/vault"
)

const (
	keyA         = "upstream-private-A"
	keyB         = "upstream-private-B"
	local        = "local-secret-canary"
	chatPath     = "/v1/chat/completions"
	responsePath = "/v1/responses"
	prompt       = `{"model":"mock-commercial","messages":[{"role":"user","content":"private-prompt-canary"}]}`
	streaming    = `{"model":"mock-commercial","stream":true,"messages":[{"role":"user","content":"hi"}]}`
)

type fixture struct {
	*Server
	v           *vault.MemoryVault
	mock        *mocktamu.Server
	policy      api.RoutingPolicy
	owners      []api.Owner
	accounts    []api.Account
	creds       []api.Credential
	buckets     map[string]api.BudgetBucket
	pins        map[string][3]string
	invalid     map[string]bool
	cooldown    map[string]time.Time
	exhausted   map[string]time.Time
	unavailable bool
	calls       int
	records     []api.RequestRecord
	audit       []api.AuditEvent
	outcomes    []AttemptOutcome
	finished    chan AttemptOutcome
	lock        sync.Mutex
}

func setup(t *testing.T, opts mocktamu.Options) *fixture {
	t.Helper()
	m := mocktamu.NewServer(opts)
	t.Cleanup(m.Close)
	f := &fixture{mock: m, v: vault.NewMemoryVault(), policy: api.RoutingPolicy{ActiveOwnerID: store.DefaultOwnerID, MaxAttempts: 4, FallbackAccountID: "hosted", FallbackModel: "mock-hosted"}, buckets: map[string]api.BudgetBucket{}, pins: map[string][3]string{}, invalid: map[string]bool{}, cooldown: map[string]time.Time{}, exhausted: map[string]time.Time{}, finished: make(chan AttemptOutcome, 100)}
	for i, id := range []string{"commercial", "hosted"} {
		bucket := []api.BucketKey{api.BucketCommercialCloud, api.BucketTAMUSHosted}[i]
		f.buckets[id] = api.BudgetBucket{ID: id, OwnerID: store.DefaultOwnerID, BucketKey: bucket, ResetTimezone: "America/Chicago"}
		f.accounts = append(f.accounts, api.Account{ID: id, OwnerID: store.DefaultOwnerID, BudgetBucketID: id, Enabled: true, ProviderType: api.ProviderMock, BaseURL: m.URL(), UpstreamPrefix: "/openai", SupportsResponses: true, SupportsStreaming: true, SupportsTools: true, FallbackEligible: true})
	}
	_ = f.v.Set(localKeyRef, local)
	for i, k := range []string{keyA, keyB, "upstream-private-C"} {
		id := string(rune('a' + i))
		a := "commercial"
		if i == 2 {
			a = "hosted"
		}
		f.creds = append(f.creds, api.Credential{ID: id, Alias: "alias-" + id, AccountID: a, VaultRef: "cred_" + id, Enabled: true, State: api.CredStateActive, HasSecret: true})
		_ = f.v.Set("cred_"+id, k)
	}
	settings := config.DefaultSettings()
	settings.AllowedOrigins = []string{"*", "https://approved.example"}
	f.Server = New(Options{Settings: settings, Store: f, Router: f, Vault: f.v, Events: ipc.NewEventBus(), Accounting: AccountingFuncs{Chat: accounting.EstimateChatPayloadTokens, Responses: accounting.EstimateResponsesPayloadTokens, Cost: accounting.ComputeCost, Window: accounting.WindowBounds}})
	t.Cleanup(f.Close)
	return f
}
func (f *fixture) GetRoutingPolicy() (api.RoutingPolicy, error) { return f.policy, nil }
func (f *fixture) ListOwners() ([]api.Owner, error)             { return f.owners, nil }
func (f *fixture) ListAccounts() ([]api.Account, error)         { return f.accounts, nil }
func (f *fixture) ListCredentials() ([]api.Credential, error)   { return f.creds, nil }
func (f *fixture) GetAccount(id string) (api.Account, error) {
	for _, a := range f.accounts {
		if a.ID == id {
			return a, nil
		}
	}
	return api.Account{}, errors.New("missing")
}
func (f *fixture) GetCredential(id string) (api.Credential, error) {
	for _, c := range f.creds {
		if c.ID == id {
			return c, nil
		}
	}
	return api.Credential{}, errors.New("missing")
}
func (f *fixture) GetBucket(id string) (api.BudgetBucket, error) { return f.buckets[id], nil }
func (f *fixture) FindEffectivePriceForBucket(string, api.BucketKey, time.Time) (*api.ModelPrice, error) {
	return &api.ModelPrice{InputMicroUSDPerMTok: 1e6, OutputMicroUSDPerMTok: 2e6}, nil
}
func (f *fixture) GetSessionPin(id string) (string, string, string, bool, error) {
	p, ok := f.pins[id]
	return p[0], p[1], p[2], ok, nil
}
func (f *fixture) CreateRequest(api.RequestRecord) error { return nil }
func (f *fixture) CompleteRequest(rec api.RequestRecord) error {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.records = append(f.records, rec)
	return nil
}
func (f *fixture) AppendAudit(e api.AuditEvent) error {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.audit = append(f.audit, e)
	return nil
}
func (f *fixture) MarkCredentialInvalid(id, reason string) error { f.invalid[id] = true; return nil }
func (f *fixture) MarkCredentialCooldown(id string, until time.Time, reason string) error {
	f.cooldown[id] = until
	return nil
}
func (f *fixture) MarkBucketExhausted(id string, until time.Time) error {
	f.exhausted[id] = until
	return nil
}
func (f *fixture) PinSession(id, a, c, m string) error { f.pins[id] = [3]string{a, c, m}; return nil }
func (f *fixture) SelectAndReserve(ctx context.Context, q RouteRequest) (*Reservation, api.SimulateRouteResponse, error) {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.calls++
	if !f.unavailable {
		for _, c := range f.creds {
			if f.invalid[c.ID] || q.ExcludeCredentialIDs[c.ID] || q.ExcludeBucketIDs[c.AccountID] {
				continue
			}
			model, reason, fallback := q.Model, "usage_aware", false
			if c.AccountID == "hosted" && model != "mock-hosted" {
				if !q.AllowFallback {
					continue
				}
				model, reason, fallback = "mock-hosted", "quota_fallback", true
			} else if c.AccountID != "hosted" && model == "mock-hosted" {
				continue
			}
			a, _ := f.GetAccount(c.AccountID)
			if q.OwnerID != "" && a.OwnerID != q.OwnerID {
				continue
			}
			if target := a.ModelAliases[model]; target != "" {
				model = target
			}
			return &Reservation{AttemptID: fmt.Sprint(f.calls), Account: a, Credential: c, Bucket: f.buckets[a.ID], ResolvedModel: model, RouteReason: reason, FallbackUsed: fallback, StartedAt: time.Now()}, api.SimulateRouteResponse{}, nil
		}
	}
	return nil, api.SimulateRouteResponse{}, errors.New("internal routing detail")
}
func (f *fixture) Settle(ctx context.Context, _ *Reservation, out AttemptOutcome) error {
	f.lock.Lock()
	defer f.lock.Unlock()
	if ctx.Err() != nil {
		panic("settlement inherited downstream cancellation")
	}
	f.outcomes = append(f.outcomes, out)
	f.finished <- out
	return nil
}
func (f *fixture) do(method, path, body string, configure ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:4000"
	r.Header.Set("Authorization", "Bearer "+local)
	for _, fn := range configure {
		fn(r)
	}
	w := httptest.NewRecorder()
	f.Handler().ServeHTTP(w, r)
	return w
}
func (f *fixture) listen(t *testing.T) string {
	l, err := Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	f.opts.Settings.InferencePort = l.Addr().(*net.TCPAddr).Port
	s := httptest.NewUnstartedServer(f.Handler())
	_ = s.Listener.Close()
	s.Listener = l
	s.Start()
	t.Cleanup(s.Close)
	return "http://127.0.0.1:" + strconv.Itoa(f.opts.Settings.InferencePort)
}
