package integrations

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

// Run against a real OpenCode v2 binary with TAMUMUX_TEST_OPENCODE set to its
// absolute path. The client uses a disposable home and a synthetic gateway.
func TestOpenCodeStandaloneKeySync(t *testing.T) {
	bin := os.Getenv("TAMUMUX_TEST_OPENCODE")
	if bin == "" {
		t.Skip("set TAMUMUX_TEST_OPENCODE to run the standalone OpenCode smoke test")
	}
	m, root := integrationFixture(t)
	plugin, err := filepath.Abs("../../plugins/opencode-tamumux")
	if err != nil {
		t.Fatal(err)
	}
	_, pluginErr := os.Stat(filepath.Join(plugin, "dist", "index.js"))
	if pluginErr == nil {
		t.Setenv("TAMUMUX_PLUGIN_DIR", plugin)
	}
	m.paths.Profile, m.userEnv = config.DefaultProfile, nil
	t.Setenv("TAMUMUX_HOME", "")
	t.Setenv(LocalKeyEnv, "")
	t.Setenv("OPENCODE_DISABLE_MODELS_FETCH", "1")
	t.Setenv("OPENCODE_DISABLE_LSP", "1")
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, root)
	}
	for _, name := range []string{"CONFIG", "DATA", "CACHE", "STATE"} {
		t.Setenv("XDG_"+name+"_HOME", filepath.Join(root, strings.ToLower(name)))
	}
	for _, name := range []string{"OPENCODE_DB", "OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG_DIR"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	m.findOpenCode = func(context.Context) (string, string) { return bin, "2.6.7" }

	var expected atomic.Value
	expected.Store(firstLocalKey)
	var accepted, rejected, healthProbes atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Header.Get("Authorization") == "" {
			healthProbes.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"status":"ok","service":"tamumux"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+expected.Load().(string) {
			rejected.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		accepted.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []string{
			`{"index":0,"delta":{"role":"assistant","content":"synthetic success"},"finish_reason":null}`,
			`{"index":0,"delta":{},"finish_reason":"stop"}`,
		} {
			fmt.Fprintf(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"mock\",\"choices\":[%s]}\n\n", choice)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer gateway.Close()
	_, port, err := net.SplitHostPort(gateway.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSettings(m.paths, config.Settings{InferencePort: portNumber}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "config", "opencode", "opencode.jsonc")
	writeFixture(t, path, "{}\n")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if out, err := m.openCodeRun(ctx, bin, path, "", "auth", "list", "--format", "json", "--standalone"); err != nil {
		t.Fatalf("initialize OpenCode database: %v (%s)", err, demoDiagnostic(out, root, firstLocalKey))
	}
	req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "mock"}
	for _, key := range []string{firstLocalKey, rotatedLocalKey} {
		expected.Store(key)
		before := accepted.Load()
		setup, err := m.InstallWithLocalKey(ctx, "opencode", req, key)
		if err != nil || !setup.Status.Configured {
			t.Fatalf("install: %v", err)
		}
		assertCredentialRedacted(t, setup)
		out, err := m.openCodeRun(ctx, bin, path, "", "run", "--standalone", "--format", "json", "--model", "tamumux/mock", "synthetic ping")
		if err != nil || !strings.Contains(string(out), "synthetic success") || accepted.Load() == before || rejected.Load() != 0 {
			t.Fatalf("standalone request failed (%d accepted, %d unauthorized): %v", accepted.Load()-before, rejected.Load(), err)
		}
	}
	if pluginErr == nil && healthProbes.Load() == 0 {
		t.Fatal("standalone plugin did not probe the configured gateway")
	}
	if _, err := m.Remove(ctx, "opencode", req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fixtureContents(t, filepath.Join(root, "data", "opencode", "auth.json")), "tamumux") {
		t.Fatal("disconnect left the OpenCode legacy credential")
	}
	// Temporarily re-expose the provider to check OpenCode's saved accounts.
	writeFixture(t, path, canonical(map[string]any{
		"provider": map[string]any{"tamumux": openCodeProvider(portNumber, map[string]any{"mock": map[string]any{"name": "mock"}})},
	}))
	out, err := m.openCodeRun(ctx, bin, path, "", "auth", "list", "--format", "json", "--standalone")
	if err != nil || strings.Contains(string(out), "TamuMux managed local key") {
		t.Fatalf("disconnect left an OpenCode standalone credential: %v", err)
	}
}
