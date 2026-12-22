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
		_ = json.NewEncoder(w).Encode(api.ServiceStatus{Running: true, Profile: paths.Profile, AccountsCount: int(state.Load())})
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
	if m.data.status.AccountsCount != 2 || !strings.Contains(m.View(), "2 accounts") {
		t.Fatal("updated state did not appear in the existing model")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("event subscription did not stop")
	}
}
