package ipc

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
)

func TestInstanceLockSingleInstance(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "daemon.lock")
	l1, err := AcquireInstanceLock(lockPath)
	if err != nil {
		t.Fatalf("first lock failed: %v", err)
	}
	defer l1.Release()

	if _, err := AcquireInstanceLock(lockPath); err == nil {
		t.Fatalf("expected second lock acquisition to fail")
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("release failed: %v", err)
	}
	l2, err := AcquireInstanceLock(lockPath)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	_ = l2.Release()
}

func TestIPCControlAuthAndSSE(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	paths, err := config.ResolvePaths("ipc-test")
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	token, err := GenerateAndWriteControlToken(paths)
	if err != nil {
		t.Fatalf("GenerateAndWriteControlToken: %v", err)
	}
	ln, err := ListenControl(paths.ControlSocket)
	if err != nil {
		t.Fatalf("ListenControl: %v", err)
	}
	defer ln.Close()

	bus := NewEventBus()
	mux := http.NewServeMux()
	mux.HandleFunc("/control/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	mux.HandleFunc("/control/v1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", 500)
			return
		}
		ch, unsub := bus.Subscribe()
		defer unsub()
		flusher.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-ch:
				raw, _ := json.Marshal(ev)
				_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
				flusher.Flush()
			}
		}
	})

	srv := &http.Server{Handler: RequireControlAuth(token, mux)}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	client := NewClient(paths)
	if err := client.Ping(context.Background()); err != nil {
		t.Fatalf("IPC Ping failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got := make(chan api.ControlEvent, 1)
	go func() {
		_ = client.SubscribeEvents(ctx, func(ev api.ControlEvent) {
			select {
			case got <- ev:
			default:
			}
		})
	}()
	time.Sleep(150 * time.Millisecond)
	bus.Publish("policy", "policy updated", nil)

	select {
	case ev := <-got:
		if ev.Type != "policy" {
			t.Fatalf("expected policy event, got %s", ev.Type)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for IPC SSE event")
	}
}
