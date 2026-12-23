package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func TestSettingsUpdateLiveOriginsAndPort(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	t.Setenv("TAMUMUX_VAULT", "file")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := StartDaemon(ctx, DaemonOptions{Profile: "settings-live", EphemeralPort: true})
	if err != nil {
		t.Fatalf("StartDaemon: %v", err)
	}
	defer func() { _ = d.Shutdown(context.Background(), true) }()

	client := ipc.NewClient(d.Paths())
	settings, err := client.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	oldPort := d.InferencePort()
	if settings.InferencePort != oldPort {
		t.Fatalf("GET settings port %d, live %d", settings.InferencePort, oldPort)
	}

	if code := healthz(t, oldPort, "https://live.example"); code != http.StatusForbidden {
		t.Fatalf("unconfigured origin: %d", code)
	}

	settings.AllowedOrigins = []string{"https://live.example"}
	if _, err := client.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings origins: %v", err)
	}
	if code := healthz(t, oldPort, "https://live.example"); code != http.StatusOK {
		t.Fatalf("live origin after save: %d", code)
	}

	newPort := freeLoopbackPort(t)
	settings.InferencePort = newPort
	if _, err := client.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings port: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for d.InferencePort() != newPort && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if d.InferencePort() != newPort {
		t.Fatalf("live port %d, want %d", d.InferencePort(), newPort)
	}
	if code := healthz(t, newPort, "https://live.example"); code != http.StatusOK {
		t.Fatalf("healthz on rebound port: %d", code)
	}

	blocked, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Close()
	busy := blocked.Addr().(*net.TCPAddr).Port
	settings.InferencePort = busy
	if _, err := client.UpdateSettings(ctx, settings); err == nil {
		t.Fatal("expected bind failure for occupied port")
	} else if !strings.Contains(err.Error(), "409") && !strings.Contains(strings.ToLower(err.Error()), "bind") && !strings.Contains(err.Error(), "cannot bind") {
		t.Fatalf("bind failure: %v", err)
	}
	if d.InferencePort() != newPort {
		t.Fatalf("failed rebind changed live port to %d", d.InferencePort())
	}
	if code := healthz(t, newPort, "https://live.example"); code != http.StatusOK {
		t.Fatalf("old listener should keep serving after failed rebind: %d", code)
	}
}

func TestSessionPinRetentionUsesLogRetentionDays(t *testing.T) {
	if got := sessionPinRetention(1); got != 7*24*time.Hour {
		t.Fatalf("floor: %s", got)
	}
	if got := sessionPinRetention(30); got != 30*24*time.Hour {
		t.Fatalf("retention: %s", got)
	}
}

func healthz(t *testing.T, port int, origin string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+itoa(port)+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("healthz %d: %v", port, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	n := v
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
