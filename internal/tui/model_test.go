package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func press(m *Model, key tea.KeyType) tea.Cmd {
	_, cmd := m.Update(tea.KeyMsg{Type: key})
	return cmd
}

func textKey(m *Model, r string) tea.Cmd {
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
	return cmd
}

func offlineModel(t *testing.T) *Model {
	t.Helper()
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	paths, err := config.ResolvePaths("tui-test")
	if err != nil {
		t.Fatal(err)
	}
	return New(context.Background(), ipc.NewClient(paths))
}

func TestDashboardFitsMonochrome80x24(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := offlineModel(t)
	_, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View()
	if !strings.Contains(view, "[OFFLINE]") || !strings.Contains(view, "start tamumuxd") {
		t.Fatal(view)
	}
	if press(m, tea.KeyEnter) == nil {
		t.Fatal("offline start is unavailable")
	}
	m.offline, m.busy = false, false
	m.data.status = api.ServiceStatus{Running: true, Profile: "test", InferenceURL: "http://127.0.0.1:4000/v1", Buckets: []api.BucketStatus{
		{Bucket: api.BudgetBucket{Name: "Commercial cloud"}, WarningTriggered: true},
		{Bucket: api.BudgetBucket{Name: "TAMUS hosted"}, HardStopped: true},
	}}
	m.data.accounts = []api.Account{{ID: "account", Name: "Personal", Enabled: true}}
	m.data.keys = []api.Credential{{AccountID: "account", Alias: "TAMU key", Enabled: true, State: api.CredStateCooldown}}
	for i := Overview; i < viewCount; i++ {
		m.view = i
		view := m.View()
		lines := strings.Split(view, "\n")
		if len(lines) != 24 {
			t.Fatalf("%s drew %d rows", tabNames[i], len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > 80 || strings.ContainsRune(line, '\x1b') {
				t.Fatalf("invalid monochrome row: %q", line)
			}
		}
		if !strings.Contains(view, "["+tabNames[i]+"]") {
			t.Fatal(view)
		}
		switch i {
		case Overview:
			for _, state := range []string{"[ACTIVE]", "[WARN]", "[EXHAUSTED]"} {
				if !strings.Contains(view, state) {
					t.Errorf("missing %s in %s", state, view)
				}
			}
		case Keys:
			if !strings.Contains(view, "[COOLDOWN]") {
				t.Fatal(view)
			}
		}
	}
}

func TestOverviewLiveUsageAndRowDetails(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := offlineModel(t)
	m.offline = false
	reset := time.Now().Add(90 * time.Minute)
	remaining := int64(750000)
	m.data.status = api.ServiceStatus{
		InferenceURL: "http://127.0.0.1:4000/v1", AnthropicURL: "http://127.0.0.1:4000",
		ActiveInFlight: 1, AccountsCount: 1, CredentialsCount: 2,
		TodayRequests: 3, TodayInputTokens: 42, TodayOutputTokens: 8, TodayTotalTokens: 50, TodayCostMicroUSD: 250000,
		Buckets: []api.BucketStatus{
			{Bucket: api.BudgetBucket{ID: "cloud", Name: "Commercial Cloud", DailyLimitMicroUSD: 1000000},
				LocalSpendWindowMicroUSD: 250000, ProjectedRemainingMicroUSD: &remaining, ResetAt: reset},
			{Bucket: api.BudgetBucket{ID: "hosted", Name: "TAMUS Hosted", DailyLimitMicroUSD: 1000000}, ResetAt: reset},
		},
		AccountSummaries: []api.AccountUsageSummary{{
			AccountID: "acct_a", AccountName: "Research", BucketID: "cloud", BucketName: "Commercial Cloud",
			Enabled: false, KeysTotal: 2, KeysHealthy: 1, RequestsToday: 3, InputTokensToday: 42, OutputTokensToday: 8,
			TotalTokensToday: 50, KnownCostTodayMicroUSD: 250000, DailyLimitMicroUSD: 1000000, ResetAt: reset,
		}},
	}
	for _, want := range []string{
		"OpenAI: http://127.0.0.1:4000/v1", "Anthropic: http://127.0.0.1:4000",
		"1 in flight · 1 accounts · 2 keys", "Tokens today: 42 in · 8 out · 50 total",
		"Cost: $0.25 · Requests: 3", "Commercial Cloud  [###-------]", "TAMUS Hosted",
		"Projected remaining: $0.75", "[PAUSED] Research  1/2 keys", "3 req · 50 tokens · $0.25 / $1.00",
	} {
		if got := m.View(); !strings.Contains(got, want) {
			t.Errorf("missing %q in dashboard:\n%s", want, got)
		}
	}
	press(m, tea.KeyEnter)
	if got := m.View(); !strings.Contains(got, "Budget window spend: $0.25 / $1.00") ||
		!strings.Contains(got, "Today's requests: 3") || m.form != nil {
		t.Fatal(got)
	}
	press(m, tea.KeyEsc)
	textKey(m, "b")
	if m.form == nil {
		t.Fatal("budget snapshot shortcut stopped working")
	}
	press(m, tea.KeyEsc)
	m.selection = 2
	press(m, tea.KeyEnter)
	if got := m.View(); !strings.Contains(got, "Account ID: acct_a") ||
		!strings.Contains(got, "Tokens today: 42 in · 8 out · 50 total") || !strings.Contains(got, "Resets in") {
		t.Fatal(got)
	}
	m.data.status.AccountSummaries[0].OutputTokensToday++
	m.data.status.AccountSummaries[0].TotalTokensToday++
	if got := m.View(); !strings.Contains(got, "Tokens today: 42 in · 9 out · 51 total") {
		t.Fatal(got)
	}
	press(m, tea.KeyEsc)
	m.data.status.AccountSummaries = nil
	m.data.accounts = []api.Account{{ID: "legacy", Name: "Legacy account", Enabled: true, BudgetBucketID: "cloud"}}
	if got := m.View(); !strings.Contains(got, "[ACTIVE] Legacy account") || !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
}

func TestKeyboardNavigationSearchHelpQuit(t *testing.T) {
	m := offlineModel(t)
	m.offline = false
	press(m, tea.KeyTab)
	if m.view != Keys {
		t.Fatal("Tab did not advance")
	}
	press(m, tea.KeyShiftTab)
	if m.view != Overview {
		t.Fatal("Shift+Tab did not go back")
	}
	m.data.status.Buckets = []api.BucketStatus{
		{Bucket: api.BudgetBucket{Name: "Commercial cloud"}},
		{Bucket: api.BudgetBucket{Name: "TAMUS hosted"}},
	}
	textKey(m, "j")
	if m.selection != 1 {
		t.Fatal("j did not move down")
	}
	textKey(m, "k")
	if m.selection != 0 {
		t.Fatal("k did not move up")
	}
	textKey(m, "/")
	textKey(m, "hosted")
	if got := m.View(); !strings.Contains(got, "TAMUS hosted") || strings.Contains(got, "Commercial cloud") {
		t.Fatal(got)
	}
	press(m, tea.KeyEnter)
	if m.searching || m.search != "hosted" {
		t.Fatal("Enter did not preserve filter")
	}
	press(m, tea.KeyEsc)
	if m.search != "" {
		t.Fatal("Esc did not clear filter")
	}
	textKey(m, "?")
	if got := m.View(); !strings.Contains(got, "Keyboard shortcuts") || !strings.Contains(got, "Shift+Tab") {
		t.Fatal(got)
	}
	press(m, tea.KeyEsc)
	if m.showHelp {
		t.Fatal("Esc did not close help")
	}
	cmd := textKey(m, "q")
	if cmd == nil {
		t.Fatal("q was ignored")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not quit")
	}
}

func TestConfirmationsAndMaskedKeyInput(t *testing.T) {
	m := offlineModel(t)
	m.offline, m.view = false, Keys
	m.data.accounts = []api.Account{{ID: "a", Name: "TAMU", Enabled: true}}
	m.data.keys = []api.Credential{{ID: "k", AccountID: "a", Alias: "Primary", Enabled: true, State: api.CredStateActive}}
	for _, tc := range []struct {
		index           int
		shortcut, title string
	}{
		{0, "d", "Remove account"}, {1, "d", "Remove key"}, {1, "r", "Rotate local bearer key"},
	} {
		m.selection = tc.index
		if cmd := textKey(m, tc.shortcut); cmd != nil || m.dialog == nil || !strings.Contains(m.View(), tc.title) {
			t.Fatalf("%s did not open confirmation", tc.title)
		}
		if tc.shortcut == "d" && !strings.Contains(m.View(), "provider") {
			t.Fatal(m.View())
		}
		if cmd := press(m, tea.KeyEsc); cmd != nil || m.dialog != nil {
			t.Fatal("Esc triggered a mutation")
		}
	}
	if cmd := textKey(m, "d"); cmd != nil || m.dialog == nil {
		t.Fatal("delete did not require confirmation")
	}
	if cmd := textKey(m, "y"); cmd == nil || m.dialog != nil {
		t.Fatal("confirmation did not return mutation")
	}
	m.busy = false
	m.selection = 1
	textKey(m, "x")
	press(m, tea.KeyTab)
	textKey(m, "synthetic-secret")
	got := m.View()
	if strings.Contains(got, "synthetic-secret") || !strings.Contains(got, strings.Repeat("•", len("synthetic-secret"))) {
		t.Fatalf("password is not masked: %s", got)
	}
	press(m, tea.KeyEsc)
	if m.form != nil || strings.Contains(m.View(), "synthetic-secret") {
		t.Fatal("password survived cancellation")
	}
}

func TestIPCEventRefreshReadsNewStateWithoutRestart(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	paths, err := config.ResolvePaths("tui-stream")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ipc.GenerateAndWriteControlToken(paths)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := ipc.ListenControl(paths.ControlSocket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	updates := make(chan struct{})
	var state atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		count := state.Load()
		_ = json.NewEncoder(w).Encode(api.ServiceStatus{Running: true, Profile: paths.Profile, AccountsCount: int(count),
			TodayInputTokens: 16 * count, TodayOutputTokens: 4 * count, TodayTotalTokens: 20 * count})
	})
	mux.HandleFunc("GET /control/v1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_ = http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-updates:
			fmt.Fprint(w, "data: {\"type\":\"account\",\"summary\":\"account changed\"}\n\n")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}
	})
	server := &http.Server{Handler: ipc.RequireControlAuth(token, mux)}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	m := New(ctx, ipc.NewClient(paths))
	_, _ = m.Update(m.refresh()())
	if m.offline || m.data.status.AccountsCount != 0 {
		t.Fatal("initial IPC fetch failed")
	}
	subscribe := m.stream()
	done := make(chan struct{})
	go func() { _ = subscribe(); close(done) }()
	state.Store(2)
	close(updates)
	select {
	case event := <-m.incoming:
		_, cmd := m.Update(liveEvent(event))
		batch, ok := cmd().(tea.BatchMsg)
		if !ok {
			t.Fatal("live notification did not schedule a refresh")
		}
		for _, sub := range batch {
			m.incoming <- api.ControlEvent{Type: "probe"}
			out := sub()
			if loadedMsg, ok := out.(loaded); ok {
				_, _ = m.Update(loadedMsg)
			}
			select {
			case <-m.incoming:
			default:
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("authenticated IPC event was not delivered")
	}
	if m.data.status.AccountsCount != 2 || !strings.Contains(m.View(), "2 accounts") ||
		!strings.Contains(m.View(), "Tokens today: 32 in · 8 out · 40 total") {
		t.Fatal("updated state did not appear in the existing model")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("event subscription did not stop")
	}
}

func setupMockControl(t *testing.T, mux http.Handler) config.Paths {
	t.Helper()
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	paths, err := config.ResolvePaths("tui-mock")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ipc.GenerateAndWriteControlToken(paths)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := ipc.ListenControl(paths.ControlSocket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: ipc.RequireControlAuth(token, mux)}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close(); _ = listener.Close() })
	return paths
}

func TestNumberKeysQuickAddOneClickAndModels(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	const secret = "sk-tui-quick-canary-42"
	var gotAccount api.Account
	var gotCred ipc.UpsertCredentialRequest
	var gotInstall ipc.IntegrationActionRequest
	var gotPrice api.ModelPrice
	var refreshed atomic.Int64

	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ServiceStatus{Running: true, Profile: "tui-mock", InferencePort: 4000, InferenceURL: "http://127.0.0.1:4000/v1"})
	})
	mux.HandleFunc("PUT /control/v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotAccount)
		gotAccount.ID = "acct_quick"
		_ = json.NewEncoder(w).Encode(gotAccount)
	})
	mux.HandleFunc("PUT /control/v1/credentials", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotCred)
		_ = json.NewEncoder(w).Encode(api.Credential{ID: "cred_quick", AccountID: gotCred.AccountID, Alias: gotCred.Alias, HasSecret: true, Enabled: true, State: api.CredStateActive})
	})
	mux.HandleFunc("POST /control/v1/credentials/cred_quick/test", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(ipc.TestCredentialResult{OK: true, HTTPStatus: 200, LatencyMs: 55, ModelsCount: 2})
	})
	mux.HandleFunc("GET /control/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") == "true" {
			refreshed.Add(1)
		}
		_ = json.NewEncoder(w).Encode([]api.ModelInfo{{ID: "gpt-4.1", BucketKey: api.BucketCommercialCloud, SupportsChat: true}})
	})
	mux.HandleFunc("PUT /control/v1/prices", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotPrice)
		_ = json.NewEncoder(w).Encode(gotPrice)
	})
	mux.HandleFunc("POST /control/v1/integrations/opencode/install", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotInstall)
		_ = json.NewEncoder(w).Encode(ipc.IntegrationActionResult{
			Changed: true,
			Message: "OpenCode connected.",
			Status:  api.IntegrationStatus{ID: "opencode", Name: "OpenCode", Supported: true, Configured: true, PluginInstalled: true},
		})
	})

	paths := setupMockControl(t, mux)
	m := New(context.Background(), ipc.NewClient(paths))
	m.offline = false
	m.data.status = api.ServiceStatus{
		Running:       true,
		ActiveOwnerID: "default",
		InferencePort: 4000,
		Buckets: []api.BucketStatus{
			{Bucket: api.BudgetBucket{ID: "commercial_cloud", OwnerID: "default", BucketKey: api.BucketCommercialCloud, Name: "Commercial Cloud"}},
		},
	}

	// Number keys 1-7 jump directly to matching tabs.
	for i := Overview; i < viewCount; i++ {
		textKey(m, fmt.Sprintf("%d", int(i)+1))
		if m.view != i {
			t.Fatalf("key %d went to view %d, want %d", int(i)+1, m.view, i)
		}
	}

	// Quick add API key from empty Keys view.
	textKey(m, "2")
	m.busy = false
	textKey(m, "a")
	if m.form == nil || m.form.title != "Quick add API key" {
		t.Fatalf("expected Quick add API key form, got %+v", m.form)
	}
	press(m, tea.KeyTab) // bucket
	press(m, tea.KeyTab) // alias
	press(m, tea.KeyTab) // secret
	textKey(m, secret)
	if strings.Contains(m.View(), secret) {
		t.Fatal("secret leaked in masked form view")
	}
	cmd := press(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("quick add did not return command")
	}
	res := cmd()
	_, _ = m.Update(res)
	if !gotAccount.SupportsTools || !gotAccount.SupportsResponses || !gotAccount.SupportsStreaming {
		t.Fatalf("quick add account missing capabilities: %+v", gotAccount)
	}
	if gotCred.Secret != secret || gotCred.Alias != "tamu-primary" {
		t.Fatalf("unexpected credential payload: alias=%q hasSecret=%t", gotCred.Alias, gotCred.Secret != "")
	}
	if strings.Contains(m.feedback, secret) || strings.Contains(m.View(), secret) {
		t.Fatal("secret leaked after quick add")
	}
	if !strings.Contains(m.feedback, "saved & verified") || refreshed.Load() != 1 {
		t.Fatalf("expected verified + model refresh, got feedback=%q refreshed=%d", m.feedback, refreshed.Load())
	}

	// Integrations view shows [plugin]/[no plugin] and i triggers one-click install without a form.
	textKey(m, "6")
	m.busy = false
	m.data.clients = []api.IntegrationStatus{
		{ID: "opencode", Name: "OpenCode", Version: "v2.6.7", Supported: true, PluginInstalled: false},
		{ID: "continue", Name: "Continue", Supported: true},
	}
	if got := m.View(); !strings.Contains(got, "[no plugin]") {
		t.Fatalf("expected [no plugin] badge: %s", got)
	}
	m.data.clients[0].PluginInstalled = true
	if got := m.View(); !strings.Contains(got, "[plugin]") {
		t.Fatalf("expected [plugin] badge: %s", got)
	}
	cmd = textKey(m, "i")
	if m.form != nil || cmd == nil {
		t.Fatal("expected immediate one-click OpenCode install without form")
	}
	_, _ = m.Update(cmd())
	if !gotInstall.SyncServiceEnv || gotInstall.DryRun {
		t.Fatalf("unexpected OpenCode install payload: %+v", gotInstall)
	}

	// Models view r refreshes models with count feedback, p sets price.
	textKey(m, "3")
	m.busy = false
	m.data.models = []api.ModelInfo{{ID: "gpt-4.1", BucketKey: api.BucketCommercialCloud, SupportsChat: true}}
	cmd = textKey(m, "r")
	if cmd == nil {
		t.Fatal("models refresh returned nil cmd")
	}
	_, _ = m.Update(cmd())
	if !strings.Contains(m.feedback, "Refreshed 1 model(s).") {
		t.Fatalf("unexpected refresh feedback: %q", m.feedback)
	}
	m.busy = false
	textKey(m, "p")
	if m.form == nil || !strings.Contains(m.form.title, "gpt-4.1") {
		t.Fatalf("expected price form, got %+v", m.form)
	}
	textKey(m, "1000000")
	press(m, tea.KeyTab)
	textKey(m, "2000000")
	cmd = press(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("price form returned nil cmd")
	}
	_, _ = m.Update(cmd())
	if gotPrice.ModelID != "gpt-4.1" || gotPrice.InputMicroUSDPerMTok != 1000000 || gotPrice.OutputMicroUSDPerMTok != 2000000 {
		t.Fatalf("unexpected price saved: %+v", gotPrice)
	}
}

func TestNewIntegrationKeyboardActions(t *testing.T) {
	type call struct {
		id, action string
		req        ipc.IntegrationActionRequest
	}
	calls := make(chan call, 20)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /control/v1/integrations/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		id, action := r.PathValue("id"), r.PathValue("action")
		var req ipc.IntegrationActionRequest
		if action != "verify" {
			_ = json.NewDecoder(r.Body).Decode(&req)
		}
		calls <- call{id, action, req}
		state := api.IntegrationStatus{ID: id, Name: id, SelfTestPassed: true}
		if action == "verify" {
			_ = json.NewEncoder(w).Encode(state)
		} else {
			_ = json.NewEncoder(w).Encode(ipc.IntegrationActionResult{Status: state, Message: "Configured."})
		}
	})
	paths := setupMockControl(t, mux)
	m := New(context.Background(), ipc.NewClient(paths))
	m.offline, m.view = false, Integrations
	m.data.status.InferencePort = 4000
	m.data.models = []api.ModelInfo{{ID: "test-model", SupportsChat: true, SupportsResponses: true}}
	for _, id := range []string{"claude-code", "codex", "zed", "aider"} {
		for _, key := range []string{"i", "p", "v", "d"} {
			m.data.clients = []api.IntegrationStatus{{ID: id, Name: id, Supported: true}}
			cmd := textKey(m, key)
			if key == "d" {
				if m.dialog == nil || cmd != nil {
					t.Fatalf("disconnect %s did not show confirmation", id)
				}
				cmd = textKey(m, "y")
			}
			if cmd == nil {
				t.Fatalf("%s did not run for %s", key, id)
			}
			result := cmd().(actionResult)
			if result.err != nil {
				t.Fatal(result.err)
			}
			want := "install"
			if key == "v" {
				want = "verify"
			} else if key == "d" {
				want = "remove"
			}
			select {
			case c := <-calls:
				if c.id != id || c.action != want || c.req.DryRun != (key == "p") {
					t.Fatalf("%s for %s sent %+v", key, id, c)
				}
			default:
				t.Fatalf("%s did not reach IPC for %s", key, id)
			}
			m.busy = false
		}
	}
	m.data.clients = []api.IntegrationStatus{{ID: "roo-code", Name: "Roo Code / Kilo Code", Supported: true}}
	cmd := press(m, tea.KeyEnter)
	if cmd == nil || !strings.Contains(cmd().(actionResult).detail, "OpenAI Compatible") {
		t.Fatal("Roo Code setup details are unavailable")
	}
}

func TestQuickAddBothBucketsAndSingleBucketOverride(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	const secret = "sk-tui-both-canary-99"
	var gotAccounts []api.Account
	var gotCreds []ipc.UpsertCredentialRequest
	var testedIDs []string
	var refreshed atomic.Int64

	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ServiceStatus{Running: true, Profile: "tui-mock", InferencePort: 4000, InferenceURL: "http://127.0.0.1:4000/v1"})
	})
	mux.HandleFunc("PUT /control/v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		var acc api.Account
		_ = json.NewDecoder(r.Body).Decode(&acc)
		acc.ID = fmt.Sprintf("acct_%d", len(gotAccounts)+1)
		gotAccounts = append(gotAccounts, acc)
		_ = json.NewEncoder(w).Encode(acc)
	})
	mux.HandleFunc("PUT /control/v1/credentials", func(w http.ResponseWriter, r *http.Request) {
		var req ipc.UpsertCredentialRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotCreds = append(gotCreds, req)
		id := fmt.Sprintf("cred_%d", len(gotCreds))
		_ = json.NewEncoder(w).Encode(api.Credential{ID: id, AccountID: req.AccountID, Alias: req.Alias, HasSecret: true, Enabled: true, State: api.CredStateActive})
	})
	mux.HandleFunc("POST /control/v1/credentials/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		testedIDs = append(testedIDs, r.PathValue("id"))
		_ = json.NewEncoder(w).Encode(ipc.TestCredentialResult{OK: true, HTTPStatus: 200, LatencyMs: 40, ModelsCount: 6})
	})
	mux.HandleFunc("GET /control/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") == "true" {
			refreshed.Add(1)
		}
		_ = json.NewEncoder(w).Encode([]api.ModelInfo{
			{ID: "gpt-4.1", BucketKey: api.BucketCommercialCloud, SupportsChat: true},
			{ID: "qwen3-coder", BucketKey: api.BucketTAMUSHosted, SupportsChat: true},
		})
	})

	paths := setupMockControl(t, mux)
	m := New(context.Background(), ipc.NewClient(paths))
	m.offline, m.view = false, Keys
	m.data.status = api.ServiceStatus{
		Running:       true,
		ActiveOwnerID: "default",
		InferencePort: 4000,
		Buckets: []api.BucketStatus{
			{Bucket: api.BudgetBucket{ID: "commercial_cloud", OwnerID: "default", BucketKey: api.BucketCommercialCloud, Name: "Commercial Cloud"}},
			{Bucket: api.BudgetBucket{ID: "tamus_hosted", OwnerID: "default", BucketKey: api.BucketTAMUSHosted, Name: "TAMUS Hosted"}},
		},
	}

	// Open quick add from empty Keys view; default bucket should be "both".
	textKey(m, "a")
	if m.form == nil || m.form.title != "Quick add API key" {
		t.Fatalf("expected Quick add API key form, got %+v", m.form)
	}
	if m.form.fields[1].value != "both" {
		t.Fatalf("expected default bucket 'both', got %q", m.form.fields[1].value)
	}
	formView := m.View()
	if !strings.Contains(formView, "Commercial Cloud ($20/day)") {
		t.Fatalf("expected dual-bucket explanation in form view:\n%s", formView)
	}
	for _, line := range strings.Split(formView, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("form line exceeds 80 columns: %q", line)
		}
	}

	press(m, tea.KeyTab) // bucket ("both")
	press(m, tea.KeyTab) // alias ("tamu-primary")
	press(m, tea.KeyTab) // secret
	textKey(m, secret)
	if strings.Contains(m.View(), secret) {
		t.Fatal("secret leaked in masked form view")
	}
	cmd := press(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("quick add both did not return command")
	}
	_, _ = m.Update(cmd())

	if len(gotAccounts) != 2 {
		t.Fatalf("expected 2 accounts created, got %d: %+v", len(gotAccounts), gotAccounts)
	}
	if gotAccounts[0].BudgetBucketID != "commercial_cloud" || gotAccounts[0].Name != "TAMU Commercial" {
		t.Fatalf("unexpected commercial account: %+v", gotAccounts[0])
	}
	if gotAccounts[1].BudgetBucketID != "tamus_hosted" || gotAccounts[1].Name != "TAMU Hosted" {
		t.Fatalf("unexpected hosted account: %+v", gotAccounts[1])
	}
	if len(gotCreds) != 2 || gotCreds[0].Secret != secret || gotCreds[1].Secret != secret {
		t.Fatalf("expected same secret saved to both accounts, got %d creds", len(gotCreds))
	}
	if gotCreds[0].AccountID != gotAccounts[0].ID || gotCreds[1].AccountID != gotAccounts[1].ID {
		t.Fatalf("credentials mapped to wrong accounts: %+v", gotCreds)
	}
	if len(testedIDs) != 2 || refreshed.Load() != 1 {
		t.Fatalf("expected both credentials tested and models refreshed once, got tested=%v refreshed=%d", testedIDs, refreshed.Load())
	}
	if strings.Contains(m.feedback, secret) || strings.Contains(m.View(), secret) {
		t.Fatal("secret leaked after quick add both")
	}
	if !strings.Contains(m.feedback, "Commercial Cloud & TAMUS Hosted") {
		t.Fatalf("unexpected dual-bucket feedback: %q", m.feedback)
	}

	// Single-bucket override still works when user types a specific bucket ID.
	gotAccounts, gotCreds, testedIDs = nil, nil, nil
	m.busy = false
	textKey(m, "a")
	press(m, tea.KeyCtrlU)
	textKey(m, "My Hosted")
	press(m, tea.KeyTab) // bucket
	press(m, tea.KeyCtrlU)
	textKey(m, "tamus_hosted")
	press(m, tea.KeyTab) // alias
	press(m, tea.KeyTab) // secret
	textKey(m, secret)
	cmd = press(m, tea.KeyEnter)
	if cmd == nil {
		t.Fatal("single-bucket quick add did not return command")
	}
	_, _ = m.Update(cmd())
	if len(gotAccounts) != 1 || gotAccounts[0].BudgetBucketID != "tamus_hosted" || gotAccounts[0].Name != "My Hosted" {
		t.Fatalf("unexpected single-bucket account: %+v", gotAccounts)
	}
	if len(gotCreds) != 1 || gotCreds[0].Secret != secret {
		t.Fatalf("unexpected single-bucket creds: %d", len(gotCreds))
	}
}

func TestAutoUpdateCheckOnLaunchAndDirectApply(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var settingsCalls, checkCalls, applyCalls atomic.Int64
	var autoCheckEnabled atomic.Bool
	autoCheckEnabled.Store(true)
	var appliedReq ipc.UpdateApplyRequest

	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/settings", func(w http.ResponseWriter, _ *http.Request) {
		settingsCalls.Add(1)
		_ = json.NewEncoder(w).Encode(config.Settings{AutoCheckUpdates: autoCheckEnabled.Load()})
	})
	mux.HandleFunc("GET /control/v1/update/check", func(w http.ResponseWriter, _ *http.Request) {
		checkCalls.Add(1)
		_ = json.NewEncoder(w).Encode(api.UpdateCheckResult{
			CurrentVersion:  "0.5.0",
			LatestVersion:   "v0.6.0",
			UpdateAvailable: true,
		})
	})
	mux.HandleFunc("POST /control/v1/update/apply", func(w http.ResponseWriter, r *http.Request) {
		applyCalls.Add(1)
		_ = json.NewDecoder(r.Body).Decode(&appliedReq)
		_ = json.NewEncoder(w).Encode(ipc.UpdateActionResult{OK: true, Version: appliedReq.Version, Message: "Update v0.6.0 staged."})
	})

	paths := setupMockControl(t, mux)

	// 1. Skips dev builds completely.
	for _, devVer := range []string{"", "dev", "DEV-abc123", "0.0.0"} {
		m := New(context.Background(), ipc.NewClient(paths))
		_, cmd := m.Update(loaded{view: Overview, rangeName: "today", data: viewData{status: api.ServiceStatus{Running: true, Version: devVer}}})
		if cmd != nil {
			t.Fatalf("expected nil cmd for dev version %q", devVer)
		}
		if !m.autoUpdateChecked {
			t.Fatalf("expected autoUpdateChecked=true for %q", devVer)
		}
	}
	if settingsCalls.Load() != 0 || checkCalls.Load() != 0 {
		t.Fatalf("expected 0 calls for dev builds, got settings=%d check=%d", settingsCalls.Load(), checkCalls.Load())
	}

	// 2. Skips CheckUpdate when auto_check_updates is false.
	autoCheckEnabled.Store(false)
	mDisabled := New(context.Background(), ipc.NewClient(paths))
	_, cmd := mDisabled.Update(loaded{view: Overview, rangeName: "today", data: viewData{status: api.ServiceStatus{Running: true, Version: "0.5.0"}}})
	if cmd == nil {
		t.Fatal("expected auto-check cmd for release build")
	}
	_, _ = mDisabled.Update(cmd())
	if settingsCalls.Load() != 1 || checkCalls.Load() != 0 {
		t.Fatalf("expected settings=1 check=0 when disabled, got settings=%d check=%d", settingsCalls.Load(), checkCalls.Load())
	}
	if mDisabled.update != nil {
		t.Fatalf("expected nil update when auto_check_updates=false, got %+v", mDisabled.update)
	}

	// 3. Runs once on launch when auto_check_updates is true, displays banner, and allows U apply from Overview.
	autoCheckEnabled.Store(true)
	settingsCalls.Store(0)
	checkCalls.Store(0)
	m := New(context.Background(), ipc.NewClient(paths))
	m.feedback = "existing notice"
	_, cmd = m.Update(loaded{view: Overview, rangeName: "today", data: viewData{status: api.ServiceStatus{Running: true, Profile: "default", Version: "0.5.0"}}})
	if cmd == nil {
		t.Fatal("expected auto-check cmd on first online loaded")
	}
	// Second loaded message must NOT re-trigger auto-check.
	_, secondCmd := m.Update(loaded{view: Overview, rangeName: "today", data: viewData{status: api.ServiceStatus{Running: true, Profile: "default", Version: "0.5.0"}}})
	if secondCmd != nil {
		t.Fatal("expected auto-check to run only once")
	}
	_, _ = m.Update(cmd())
	if settingsCalls.Load() != 1 || checkCalls.Load() != 1 {
		t.Fatalf("expected settings=1 check=1, got settings=%d check=%d", settingsCalls.Load(), checkCalls.Load())
	}
	if m.feedback != "existing notice" {
		t.Fatalf("autoUpdateResult clobbered feedback: %q", m.feedback)
	}
	if m.update == nil || !m.update.UpdateAvailable || m.update.LatestVersion != "v0.6.0" {
		t.Fatalf("unexpected update state: %+v", m.update)
	}

	// Verify banner on Overview and no duplicate 'v' prefix.
	view := m.View()
	if !strings.Contains(view, "[UPDATE v0.6.0 · U apply]") {
		t.Fatalf("expected update indicator in Overview header:\n%s", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("line exceeds 80 columns: %q", line)
		}
	}

	// Help text mentions U apply update.
	textKey(m, "?")
	if got := m.View(); !strings.Contains(got, "Apply available update") {
		t.Fatalf("help view missing U apply update:\n%s", got)
	}
	press(m, tea.KeyEsc)

	// Press U from Overview to open direct apply confirmation dialog.
	if applyCmd := textKey(m, "U"); applyCmd != nil || m.dialog == nil {
		t.Fatal("expected U to open confirmation dialog without immediate mutation")
	}
	if m.dialog.title != "Apply update v0.6.0?" {
		t.Fatalf("unexpected dialog title: %q", m.dialog.title)
	}
	wantWarning := "TamuMux will verify the signed download, back up your data, update the service, CLI/TUI, updater and bundled desktop app together, then restart the service."
	if m.dialog.warning != wantWarning {
		t.Fatalf("unexpected dialog warning: %q", m.dialog.warning)
	}
	dialogView := m.View()
	for _, line := range strings.Split(dialogView, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("dialog line exceeds 80 columns: %q", line)
		}
	}
	if !strings.Contains(dialogView, "Apply update v0.6.0?") || !strings.Contains(dialogView, "restart the service.") {
		t.Fatalf("dialog text truncated or missing:\n%s", dialogView)
	}

	// Confirm with 'y' and verify ApplyUpdate IPC call.
	confirmCmd := textKey(m, "y")
	if confirmCmd == nil || m.dialog != nil {
		t.Fatal("confirming U dialog did not return apply command")
	}
	_, _ = m.Update(confirmCmd())
	if applyCalls.Load() != 1 || appliedReq.Version != "v0.6.0" {
		t.Fatalf("unexpected ApplyUpdate call: count=%d req=%+v", applyCalls.Load(), appliedReq)
	}
	if m.feedback != "Update v0.6.0 staged." {
		t.Fatalf("unexpected feedback after apply: %q", m.feedback)
	}
}

func TestExperimentalMultiAccountPoolingToggleInKeysAndModels(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	policy := api.RoutingPolicy{
		ID:                           "default",
		DefaultStrategy:              api.StrategyUsageAware,
		ExperimentalMultiAccountPool: false,
	}
	var putCalls atomic.Int64

	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ServiceStatus{Running: true, Profile: "tui-mock"})
	})
	mux.HandleFunc("GET /control/v1/accounts", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.Account{})
	})
	mux.HandleFunc("GET /control/v1/credentials", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.Credential{})
	})
	mux.HandleFunc("GET /control/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.ModelInfo{})
	})
	mux.HandleFunc("GET /control/v1/routing/policy", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(policy)
	})
	mux.HandleFunc("PUT /control/v1/routing/policy", func(w http.ResponseWriter, r *http.Request) {
		putCalls.Add(1)
		var next api.RoutingPolicy
		_ = json.NewDecoder(r.Body).Decode(&next)
		policy = next
		_ = json.NewEncoder(w).Encode(policy)
	})

	paths := setupMockControl(t, mux)
	m := New(context.Background(), ipc.NewClient(paths))
	m.offline, m.view = false, Keys

	// Footer shows P pool and fits in 80 columns.
	keysView := m.View()
	if !strings.Contains(keysView, "P pool") {
		t.Fatalf("Keys footer missing P pool:\n%s", keysView)
	}
	if strings.Contains(keysView, "[EXPERIMENTAL POOLING ON]") {
		t.Fatalf("unexpected pooling badge when disabled:\n%s", keysView)
	}

	// Press P in Keys view opens TAMU policy warning dialog.
	if cmd := textKey(m, "P"); cmd != nil || m.dialog == nil {
		t.Fatal("expected P to open confirmation dialog when enabling pooling")
	}
	if m.dialog.title != "Enable Experimental Multi-Account Pooling?" {
		t.Fatalf("unexpected dialog title: %q", m.dialog.title)
	}
	if !strings.Contains(m.dialog.warning, "TAMU AI acceptable-use policies") || !strings.Contains(m.dialog.warning, "policy compliance") {
		t.Fatalf("unexpected warning text: %q", m.dialog.warning)
	}
	dialogView := m.View()
	for _, line := range strings.Split(dialogView, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Fatalf("pooling dialog line exceeds 80 columns: %q", line)
		}
	}
	if !strings.Contains(dialogView, "TAMU AI acceptable-use") || !strings.Contains(dialogView, "policy compliance.") {
		t.Fatalf("pooling dialog text truncated:\n%s", dialogView)
	}

	// Esc cancels without mutating policy.
	press(m, tea.KeyEsc)
	if m.dialog != nil || putCalls.Load() != 0 {
		t.Fatalf("Esc did not cleanly cancel pooling dialog: dialog=%v puts=%d", m.dialog, putCalls.Load())
	}

	// Confirm enabling pooling with y.
	textKey(m, "P")
	cmd := textKey(m, "y")
	if cmd == nil || m.dialog != nil {
		t.Fatal("confirming pooling dialog did not return update command")
	}
	_, refreshCmd := m.Update(cmd())
	if putCalls.Load() != 1 || !policy.ExperimentalMultiAccountPool {
		t.Fatalf("expected ExperimentalMultiAccountPool=true, puts=%d policy=%+v", putCalls.Load(), policy)
	}
	// Run refresh so Keys view picks up updated routing policy.
	if refreshCmd != nil {
		_, _ = m.Update(refreshCmd())
	}
	if got := m.View(); !strings.Contains(got, "[EXPERIMENTAL POOLING ON]") {
		t.Fatalf("expected [EXPERIMENTAL POOLING ON] in Keys header:\n%s", got)
	}

	// Switch to Models view and verify badge + P disables cleanly without confirmation dialog.
	m.view = Models
	m.data.routing = policy
	if got := m.View(); !strings.Contains(got, "[EXPERIMENTAL POOLING ON]") || !strings.Contains(got, "P pool") {
		t.Fatalf("expected pooling badge and footer hint in Models view:\n%s", got)
	}
	disableCmd := textKey(m, "P")
	if disableCmd == nil || m.dialog != nil {
		t.Fatal("disabling pooling should toggle immediately without confirmation dialog")
	}
	_, refreshCmd = m.Update(disableCmd())
	if putCalls.Load() != 2 || policy.ExperimentalMultiAccountPool {
		t.Fatalf("expected ExperimentalMultiAccountPool=false, puts=%d policy=%+v", putCalls.Load(), policy)
	}
	if m.feedback != "Experimental multi-account pooling disabled." {
		t.Fatalf("unexpected disable feedback: %q", m.feedback)
	}
	if refreshCmd != nil {
		_, _ = m.Update(refreshCmd())
	}
	if got := m.View(); strings.Contains(got, "[EXPERIMENTAL POOLING ON]") {
		t.Fatalf("pooling badge remained after disabling:\n%s", got)
	}
}

func TestGroupRowsAndOverviewPools(t *testing.T) {
	m := offlineModel(t)
	m.offline, m.view = false, Keys
	now := time.Now()
	cooldown := now.Add(5 * time.Minute)
	commercial := api.BucketStatus{
		Bucket: api.BudgetBucket{DailyLimitMicroUSD: 20_000_000}, LocalSpendWindowMicroUSD: 6_180_000,
	}
	hosted := api.BucketStatus{
		Bucket: api.BudgetBucket{DailyLimitMicroUSD: 100_000_000}, LocalSpendWindowMicroUSD: 12_430_000,
	}
	globalCommercial := api.GlobalBucketPoolSummary{
		DailyLimitMicroUSD: 20_000_000, ObservedSpendMicroUSD: 6_180_000,
		ResetAt: now.Add(time.Hour), KeysHealthy: 2, KeysRateLimited: 1, KeysLimitReached: 1,
	}
	globalHosted := api.GlobalBucketPoolSummary{DailyLimitMicroUSD: 100_000_000, ObservedSpendMicroUSD: 12_430_000}
	m.data.status.GlobalCommercial, m.data.status.GlobalHosted = &globalCommercial, &globalHosted
	m.data.groups = []api.PoolGroupSummary{
		{Owner: api.Owner{ID: "research", Name: "Research"}, PoolingEnabled: true},
		{Owner: api.Owner{ID: "default", Name: "Default"}, LocalKeyMasked: "tmx_local_••••7a73",
			Commercial: globalCommercial, Hosted: globalHosted,
			Keys: []api.KeyPoolStatus{
				{Credential: api.Credential{ID: "cred_primary", Alias: "Primary"}, OwnerID: "default",
					IsActive: true, EffectiveStatus: "active", Commercial: &commercial, Hosted: &hosted},
				{Credential: api.Credential{ID: "cred_ready", Alias: "Spare"}, EffectiveStatus: "active"},
				{Credential: api.Credential{ID: "cred_retry", Alias: "Retry", CooldownUntil: &cooldown}, EffectiveStatus: "rate_limited"},
				{Credential: api.Credential{ID: "cred_spent", Alias: "Spent"}, EffectiveStatus: "limit_reached", StatusDetail: "Commercial limit reached"},
			}},
	}
	m.data.keys = []api.Credential{{ID: "cred_primary"}}
	rows := m.rows()
	if len(rows) != 6 {
		t.Fatalf("expected two groups and four key rows, got %d", len(rows))
	}
	for index, want := range []string{
		"[GROUP] Default • Single active key (Primary) • 4 keys • Com $6.18/$20.00 · Host $12.43/$100.00 • Key tmx_local_••••7a73",
		"[ACTIVE] Primary (cred_primary) • Com $6.18/$20.00 • Host $12.43/$100.00",
		"[READY] Spare", "[RATE LIMITED] Retry", "[LIMIT REACHED] Spent", "[GROUP] Research • Auto-pooling",
	} {
		if !strings.Contains(rows[index].text, want) {
			t.Errorf("row %d = %q, want %q", index, rows[index].text, want)
		}
	}
	if !strings.Contains(rows[3].secondary, "Retry in ") || rows[4].secondary != "Commercial limit reached" {
		t.Fatalf("missing cooldown or limit detail: %+v %+v", rows[3], rows[4])
	}
	if _, ok := rows[1].payload.(api.KeyPoolStatus); !ok {
		t.Fatalf("key row payload type = %T", rows[1].payload)
	}
	m.view = Overview
	rows = m.rows()
	if !strings.Contains(rows[0].text, "Commercial  $6.18/$20.00") ||
		!strings.Contains(rows[0].secondary, "Resets in ") ||
		!strings.Contains(rows[0].secondary, "2 healthy · 1 rate limited · 1 limit reached") ||
		!strings.Contains(rows[1].text, "Hosted  $12.43/$100.00") {
		t.Fatalf("missing global pool breakdown: %+v", rows[:2])
	}
	for _, want := range []string{"tmx_local_••••7a73", "[RATE LIMITED] Retry", "Commercial limit reached"} {
		if !strings.Contains(rows[2].detail, want) {
			t.Errorf("missing %q in group detail: %s", want, rows[2].detail)
		}
	}
}

func TestGroupKeyboardActions(t *testing.T) {
	const groupPath = "/control/v1/groups"
	const researchPath = groupPath + "/research"
	group := api.PoolGroupSummary{
		Owner: api.Owner{ID: "research", Name: "Research", Kind: api.OwnerIndividual},
		Keys:  []api.KeyPoolStatus{{OwnerID: "research", Credential: api.Credential{ID: "cred_primary", Alias: "Primary"}}},
	}
	defaultGroup := api.PoolGroupSummary{Owner: api.Owner{ID: "default", Name: "Default"}}
	for _, tc := range []struct {
		name, shortcut, endpoint string
		overview                 bool
		selection                int
		values                   []string
		payload                  string
		confirm                  bool
		detail                   string
	}{
		{name: "create", shortcut: "g", endpoint: "POST " + groupPath, values: []string{"New group"},
			payload: `{"id":"","name":"New group","kind":"individual","created_at":"0001-01-01T00:00:00Z"}`},
		{name: "rename", shortcut: "e", endpoint: "POST " + groupPath, selection: 1, values: []string{"Renamed"},
			payload: `{"id":"research","name":"Renamed","kind":"individual","created_at":"0001-01-01T00:00:00Z"}`},
		{name: "add", shortcut: "a", endpoint: "POST " + researchPath + "/keys", selection: 2,
			values:  []string{"research", "Spare", "sk-upstream-canary"},
			payload: `{"alias":"Spare","secret":"sk-upstream-canary","test_after":true}`},
		{name: "overview add", shortcut: "a", endpoint: "POST " + groupPath + "/default/keys", overview: true,
			values:  []string{"default", "Spare", "sk-upstream-canary"},
			payload: `{"alias":"Spare","secret":"sk-upstream-canary","test_after":true}`},
		{name: "active", shortcut: "A", endpoint: "PUT " + researchPath + "/active-key", selection: 2,
			payload: `{"credential_id":"cred_primary"}`},
		{name: "enter activates", shortcut: "enter", endpoint: "PUT " + researchPath + "/active-key", selection: 2,
			payload: `{"credential_id":"cred_primary"}`},
		{name: "limits", shortcut: "L", endpoint: "PUT " + researchPath + "/limits", selection: 2,
			values:  []string{"6.180001", "100", "85", "yes"},
			payload: `{"commercial_daily_limit_microusd":6180001,"hosted_daily_limit_microusd":100000000,"warn_threshold_pct":85,"hard_cap_enabled":true}`},
		{name: "local key", shortcut: "l", endpoint: "POST " + researchPath + "/local-key/reveal", selection: 1,
			payload: `{"confirm":true}`, confirm: true, detail: "tmx_local_revealed"},
		{name: "rotate local key", shortcut: "r", endpoint: "POST " + researchPath + "/local-key/rotate", selection: 2,
			payload: `{"confirm":true}`, confirm: true, detail: "tmx_local_rotated"},
		{name: "delete group", shortcut: "d", endpoint: "DELETE " + researchPath, selection: 1, confirm: true},
		{name: "delete key", shortcut: "d", endpoint: "DELETE /control/v1/credentials/cred_primary", selection: 2, confirm: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			mux := http.NewServeMux()
			mux.HandleFunc(tc.endpoint, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.payload != "" {
					var got json.RawMessage
					if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
						t.Errorf("decode request: %v", err)
					}
					if string(got) != tc.payload {
						t.Error("unexpected request payload")
					}
				}
				if tc.detail != "" {
					_ = json.NewEncoder(w).Encode(map[string]string{"local_key": tc.detail})
					return
				}
				_, _ = fmt.Fprint(w, "{}")
			})
			paths := setupMockControl(t, mux)
			m := New(context.Background(), ipc.NewClient(paths))
			m.offline, m.view, m.selection = false, Keys, tc.selection
			if tc.overview {
				m.view = Overview
			}
			m.data.groups = []api.PoolGroupSummary{defaultGroup, group}
			var cmd tea.Cmd
			if tc.shortcut == "enter" {
				cmd = press(m, tea.KeyEnter)
			} else {
				cmd = textKey(m, tc.shortcut)
			}
			if tc.confirm {
				if cmd != nil || m.dialog == nil || calls.Load() != 0 {
					t.Fatal("operation must wait for confirmation")
				}
				cmd = press(m, tea.KeyEnter)
			}
			if len(tc.values) > 0 {
				if cmd != nil || m.form == nil || len(m.form.fields) != len(tc.values) {
					t.Fatal("expected an input form")
				}
				if tc.shortcut == "a" && m.form.fields[0].value != tc.values[0] {
					t.Errorf("initial Group ID = %q, want %q", m.form.fields[0].value, tc.values[0])
				}
				for i, value := range tc.values {
					if m.form.fields[i].value != value {
						press(m, tea.KeyCtrlU)
						textKey(m, value)
					}
					if m.form.fields[i].masked && strings.Contains(m.View(), value) {
						t.Fatal("upstream key is visible")
					}
					cmd = press(m, tea.KeyEnter)
				}
			}
			if cmd == nil {
				t.Fatalf("shortcut returned no command, feedback %q", m.feedback)
			}
			result := cmd().(actionResult)
			if result.err != nil || result.detail != tc.detail || calls.Load() != 1 {
				t.Fatalf("operation error %v, detail present %t, calls %d", result.err, result.detail != "", calls.Load())
			}
		})
	}
	m := offlineModel(t)
	m.offline, m.view = false, Keys
	m.data.groups = []api.PoolGroupSummary{defaultGroup}
	if cmd := textKey(m, "d"); cmd != nil || m.dialog != nil || !strings.Contains(m.feedback, "Default group cannot be deleted") {
		t.Fatal("deleting the Default group must be blocked")
	}
}

func TestGroupRefreshListAndStatusFallback(t *testing.T) {
	for _, mode := range []string{"listed", "empty", "missing"} {
		t.Run(mode, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET /control/v1/status", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(api.ServiceStatus{Groups: []api.PoolGroupSummary{{Owner: api.Owner{ID: "status"}}}})
			})
			mux.HandleFunc("GET /control/v1/groups", func(w http.ResponseWriter, _ *http.Request) {
				switch mode {
				case "listed":
					_ = json.NewEncoder(w).Encode([]api.PoolGroupSummary{{Owner: api.Owner{ID: "listed"}}})
				case "empty":
					_, _ = fmt.Fprint(w, "[]")
				case "missing":
					w.WriteHeader(http.StatusNotFound)
				}
			})
			paths := setupMockControl(t, mux)
			for _, view := range []View{Overview, Keys} {
				m := New(context.Background(), ipc.NewClient(paths))
				m.view = view
				result := m.refresh()().(loaded)
				want := "status"
				if mode == "listed" {
					want = "listed"
				}
				if result.err != nil || len(result.data.groups) != 1 || result.data.groups[0].Owner.ID != want {
					t.Fatalf("%v refresh: err %v, groups %+v, want %s", view, result.err, result.data.groups, want)
				}
			}
		})
	}
}
