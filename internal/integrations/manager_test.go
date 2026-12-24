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
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func integrationFixture(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TAMUMUX_HOME", root)
	paths, err := config.ResolvePaths("sandbox")
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(paths)
	m.findOpenCode = func(context.Context) (string, string) { return "opencode", "v2.6.7" }
	plugin := filepath.Join(root, "Plugin Bundle", "opencode-tamumux")
	if err := os.MkdirAll(plugin, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAMUMUX_PLUGIN_DIR", plugin)
	return m, root
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func fixtureContents(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestOpenCodeJSONCMergeAndRemove(t *testing.T) {
	ctx := context.Background()
	m, root := integrationFixture(t)
	path := filepath.Join(root, "opencode.jsonc")
	const original = `{
  // before providers
  "provider": {
    "unrelated": {"name": "https://example.test/with//slashes"}, // keep inline
  },
  "plugins": ["original-plugin", /* keep array note */],
  "theme": "custom", // keep theme note
}
`
	writeFixture(t, path, original)
	req := ipc.IntegrationActionRequest{ConfigPath: path, DryRun: true, ModelID: "mock-model"}
	preview, err := m.Install(ctx, "opencode", req)
	if err != nil || !preview.Changed || preview.BackupPath != "" || !strings.Contains(preview.Diff, "tamumux-status.md") ||
		!strings.Contains(preview.Diff, "{env:TAMUMUX_LOCAL_API_KEY}") || fixtureContents(t, path) != original {
		t.Fatalf("dry run: %+v, %v", preview, err)
	}
	if _, err := os.Stat(filepath.Join(root, "commands")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote commands: %v", err)
	}
	req.DryRun = false
	first, err := m.Install(ctx, "opencode", req)
	if err != nil || !first.Changed || !first.Status.Configured || !first.Status.PluginInstalled || first.Diff != preview.Diff {
		t.Fatalf("install: %+v, %v", first, err)
	}
	if backup := fixtureContents(t, first.BackupPath); backup != original {
		t.Fatalf("wrong backup: %q", backup)
	}
	if !strings.Contains(first.BackupPath, ".tamumux-") || !strings.HasSuffix(first.BackupPath, "Z.bak") {
		t.Fatalf("backup has no timestamp: %s", first.BackupPath)
	}
	after := fixtureContents(t, path)
	for _, text := range []string{"// before providers", "https://example.test/with//slashes", "// keep inline",
		"/* keep array note */", "// keep theme note", "original-plugin", "@ai-sdk/openai-compatible", "\"baseURL\": \"http://127.0.0.1:4000/v1\""} {
		if !strings.Contains(after, text) {
			t.Errorf("missing %q after install", text)
		}
	}
	twice, err := m.Install(ctx, "opencode", req)
	if err != nil || twice.Changed || twice.BackupPath != "" || twice.Diff != "" || fixtureContents(t, path) != after {
		t.Fatalf("second install: %+v, %v", twice, err)
	}
	cmd := filepath.Join(root, "commands", "tamumux-status.md")
	if content := fixtureContents(t, cmd); !strings.Contains(content, "tamumux status --json") {
		t.Fatal(content)
	}

	removed, err := m.Remove(ctx, "opencode", req)
	if err != nil || !removed.Changed || removed.Status.Configured || removed.Status.PluginInstalled {
		t.Fatalf("remove: %+v, %v", removed, err)
	}
	if backup := fixtureContents(t, removed.BackupPath); backup != after {
		t.Fatal("removal backup differs")
	}
	if _, err := os.Stat(cmd); !os.IsNotExist(err) {
		t.Fatalf("managed command remains: %v", err)
	}
	afterRemove := fixtureContents(t, path)
	if strings.Contains(afterRemove, "tamumux") {
		t.Fatal(afterRemove)
	}
	for _, text := range []string{"// before providers", "\"unrelated\"", "// keep inline", "/* keep array note */", "\"theme\": \"custom\"", "// keep theme note"} {
		if !strings.Contains(afterRemove, text) {
			t.Errorf("missing %q after remove", text)
		}
	}
	repeat, err := m.Remove(ctx, "opencode", req)
	if err != nil || repeat.Changed || fixtureContents(t, path) != afterRemove {
		t.Fatalf("second remove: %+v, %v", repeat, err)
	}
}

func TestOpenCodePreservesCustomizedEntries(t *testing.T) {
	m, root := integrationFixture(t)
	ctx := context.Background()
	path := filepath.Join(root, "opencode.json")
	req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "mock"}
	if _, err := m.Install(ctx, "opencode", req); err != nil {
		t.Fatal(err)
	}
	req.ModelID = "added"
	if _, err := m.Install(ctx, "opencode", req); err != nil {
		t.Fatal(err)
	}
	content := fixtureContents(t, path)
	if !strings.Contains(content, "\"added\"") {
		t.Fatal("new model was not installed")
	}
	writeFixture(t, path, strings.ReplaceAll(content, "TamuMux", "Family provider"))
	command := filepath.Join(root, "commands", "tamumux-status.md")
	writeFixture(t, command, "my own command\n")
	result, err := m.Remove(ctx, "opencode", req)
	if err != nil || !result.Status.Configured || result.Status.PluginInstalled ||
		!strings.Contains(result.Message, "customized") || !strings.Contains(fixtureContents(t, path), "Family provider") ||
		fixtureContents(t, command) != "my own command\n" {
		t.Fatalf("customized removal: %+v, %v", result, err)
	}
	// Installing over a truly customized provider still refuses unless Adopt is set.
	if _, err := m.Install(ctx, "opencode", req); err == nil {
		t.Fatal("expected install over customized provider to fail without Adopt")
	}
	adoptPath := filepath.Join(root, "adopt-dir", "opencode.json")
	writeFixture(t, adoptPath, `{"provider":{"tamumux":{"name":"Family provider","npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://127.0.0.1:4000/v1"}}}}`)
	if _, err := m.Install(ctx, "opencode", ipc.IntegrationActionRequest{ConfigPath: adoptPath, ModelID: "added"}); err == nil {
		t.Fatal("expected customized provider in adopt-dir to fail without Adopt")
	}
	if _, err := m.Install(ctx, "opencode", ipc.IntegrationActionRequest{ConfigPath: adoptPath, ModelID: "added", Adopt: true}); err != nil {
		t.Fatalf("install with Adopt failed: %v", err)
	}
	// Auto-adopt a stale TamuMux-generated loopback provider even with empty ownership (e.g. after profile reset).
	stalePath := filepath.Join(root, "stale-dir", "opencode.jsonc")
	writeFixture(t, stalePath, `{"provider":{"tamumux":{"name":"TamuMux","npm":"@ai-sdk/openai-compatible","options":{"baseURL":"http://127.0.0.1:4000/v1","apiKey":"{env:TAMUMUX_LOCAL_API_KEY}"},"headers":{"X-TamuMux-Client":"opencode"},"models":{"gpt-5":{"name":"gpt-5","tool_call":true}}}}}`)
	if res, err := m.Install(ctx, "opencode", ipc.IntegrationActionRequest{ConfigPath: stalePath, ModelID: "claude-sonnet-5-5"}); err != nil {
		t.Fatalf("auto-adopt stale TamuMux provider failed: %v", err)
	} else if !strings.Contains(res.Message, "Adopted") || !strings.Contains(fixtureContents(t, stalePath), `"includeUsage":true`) {
		t.Fatalf("unexpected auto-adopt result: %+v / %s", res, fixtureContents(t, stalePath))
	}
}

func TestOpenCodePreviewRedactsCompactProviderSecret(t *testing.T) {
	m, root := integrationFixture(t)
	path := filepath.Join(root, "opencode.json")
	const secret = "sk-other-provider-secret-9999"
	const original = `{"provider":{"other":{"options":{"apiKey":"` + secret + `"}}}}`
	writeFixture(t, path, original)
	req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "mock", DryRun: true}
	preview, err := m.Install(context.Background(), "opencode", req)
	if err != nil || !preview.Changed || !strings.Contains(preview.Diff, `"apiKey":"[REDACTED]"`) {
		t.Fatal("preview did not show a redacted provider field", err)
	}
	if strings.Contains(preview.Diff, secret) || fixtureContents(t, path) != original {
		t.Fatal("preview exposed the provider key or changed the configuration")
	}

	req.DryRun = false
	applied, err := m.Install(context.Background(), "opencode", req)
	if err != nil || !applied.Status.Configured || applied.Diff != preview.Diff {
		t.Fatal("install did not return the same redacted diff", err)
	}
	if !strings.Contains(fixtureContents(t, path), `"apiKey":"`+secret+`"`) || fixtureContents(t, applied.BackupPath) != original {
		t.Fatal("install did not preserve the provider key and original backup")
	}
}

func TestPreviewRedactsJSONCAndYAMLSecrets(t *testing.T) {
	for _, tc := range []struct {
		name, contents string
		format         previewFormat
		secrets        []string
	}{
		{"config.jsonc", `{"api\u004bey": /* split name and value */ "ordinary-provider-key", "token":` + "\n" +
			`"ordinary-token", "comment": "Bearer example-bearer", "value": "tmx_local_example"} // Authorization: Basic xyz`,
			previewJSON, []string{"ordinary-provider-key", "ordinary-token", "example-bearer", "tmx_local_example", "Basic xyz"}},
		{"config.yaml", "models: [{name: Other, api_key: sample-provider-key, Authorization: Basic abc}]\n" +
			"example: &shared sample-alias-target\nsecret: *shared\nlabel: &field apiKey\n" +
			"other: {*field : sample-aliased-field}\ntoken: |\n  sample-token-first\n  sample-token-last",
			previewYAML, []string{"sample-provider-key", "Basic abc", "sample-alias-target", "sample-aliased-field", "sample-token-first", "sample-token-last"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := fileContents{exists: true, data: tc.contents}
			diff := fileDiff(editPlan{path: tc.name, format: tc.format, before: before})
			if !strings.Contains(diff, "[REDACTED]") || !strings.Contains(diff, "\\ No newline at end of file") {
				t.Fatal("diff did not show redaction and preserve the missing newline")
			}
			for _, secret := range tc.secrets {
				if strings.Contains(diff, secret) {
					t.Error("preview exposed a fixture credential")
				}
			}
		})
	}
}

func TestFindPluginIgnoresWorkingDirectoryAncestors(t *testing.T) {
	t.Setenv("TAMUMUX_PLUGIN_DIR", "")
	root := t.TempDir()
	plugin := filepath.Join(root, "plugins", "opencode-tamumux")
	writeFixture(t, filepath.Join(plugin, "dist", "index.js"), "// untrusted fixture")
	cwd := filepath.Join(root, "nested", "project")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	if got, _ := findPlugin(); got == plugin {
		t.Fatal("default discovery selected the plugin in a working-directory ancestor")
	}
	t.Setenv("TAMUMUX_PLUGIN_DIR", plugin)
	if got, err := findPlugin(); err != nil || got != plugin {
		t.Fatalf("explicit plugin directory: %q, %v", got, err)
	}
}

func TestOpenCodeAbsentIsOptional(t *testing.T) {
	m, _ := integrationFixture(t)
	m.findOpenCode = func(context.Context) (string, string) { return "", "" }
	result, err := m.Install(context.Background(), "opencode", ipc.IntegrationActionRequest{})
	if err != nil || result.Changed || result.Status.Detected || !strings.Contains(result.Message, "tamumux opencode install") {
		t.Fatalf("missing binary: %+v, %v", result, err)
	}
	if !strings.HasPrefix(result.Status.ConfigPath, m.paths.RootDir) {
		t.Fatalf("profile leaked into IDE settings: %s", result.Status.ConfigPath)
	}
}

func TestContinueMergesYAMLAndJSON(t *testing.T) {
	fixtures := map[string]string{
		"config.yaml": "name: Private\nversion: 1\nschema: v1\nmodels:\n  # Preserve this\n  - name: Other\n    provider: openai\n    model: original\nrules: [] # Keep rules\n",
		"config.yml":  "name: Private\nschema: v1\nmodels: [] # Keep rules\n",
		"config.json": "{ \"models\": [{\"title\":\"Other\",\"model\":\"original\"}], \"rules\": [\"keep\"] }\n",
	}
	for name, original := range fixtures {
		t.Run(name, func(t *testing.T) {
			m, root := integrationFixture(t)
			ctx := context.Background()
			path := filepath.Join(root, name)
			writeFixture(t, path, original)
			req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "fixture-chat"}
			result, err := m.Install(ctx, "continue", req)
			if err != nil || !result.Changed || !result.Status.Configured || fixtureContents(t, result.BackupPath) != original {
				t.Fatalf("install: %+v, %v", result, err)
			}
			installed := fixtureContents(t, path)
			secretReference := continueSecret
			if name == "config.json" {
				secretReference = `"apiKey": "TAMUMUX_LOCAL_API_KEY"`
				if !strings.Contains(installed, `"env": [`) {
					t.Fatal(installed)
				}
			}
			if !strings.Contains(installed, secretReference) || !strings.Contains(installed, "http://127.0.0.1:4000/v1") || !strings.Contains(installed, "fixture-chat") {
				t.Fatal(installed)
			}
			again, err := m.Install(ctx, "continue", req)
			if err != nil || again.Changed || fixtureContents(t, path) != installed {
				t.Fatalf("idempotency: %+v, %v", again, err)
			}
			removed, err := m.Remove(ctx, "continue", req)
			if err != nil || !removed.Changed || removed.Status.Configured || fixtureContents(t, result.BackupPath) != original {
				t.Fatalf("remove: %+v, %v", removed, err)
			}
			out := fixtureContents(t, path)
			if strings.Contains(out, LocalKeyEnv) {
				t.Fatal(out)
			}
			if name != "config.json" && out != original || name == "config.json" && (!strings.Contains(out, "original") || !strings.Contains(out, "\"rules\": [\"keep\"]")) {
				t.Fatalf("unrelated configuration changed:\n%s", out)
			}
		})
	}
}

func TestVerifySeparatesGatewayTestFromClientTraffic(t *testing.T) {
	m, _ := integrationFixture(t)
	const secret = "synthetic-local-key"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+secret ||
			r.UserAgent() != "tamumux-gateway-self-test" {
			t.Errorf("bad request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"object":"list","data":[{"id":"mock-fixture"}]}`)
	}))
	defer srv.Close()
	_, portString, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		t.Fatal(err)
	}
	opts := VerifyOptions{LocalKey: secret, InferencePort: port}
	result, err := m.Verify(context.Background(), "cline", opts)
	if err != nil || !result.SelfTestPassed || result.ClientTrafficSeen || result.LastClientTrafficAt != nil {
		t.Fatalf("gateway only: %+v, %v", result, err)
	}
	seen := time.Now().UTC()
	opts.ClientTraffic = map[string]time.Time{"cline": seen}
	result, err = m.Verify(context.Background(), "cline", opts)
	if err != nil || !result.SelfTestPassed || !result.ClientTrafficSeen || !result.LastClientTrafficAt.Equal(seen) {
		t.Fatalf("observed traffic: %+v, %v", result, err)
	}
	if snippet := Snippet("cursor", port, ""); !strings.Contains(snippet, "remote proxy") || !strings.Contains(snippet, "127.0.0.1") {
		t.Fatal(snippet)
	}
}

func TestInvalidJSONCIsNeverOverwritten(t *testing.T) {
	m, root := integrationFixture(t)
	const original = "{\"provider\": {}, \"provider\": {}}"
	path := filepath.Join(root, "opencode.jsonc")
	writeFixture(t, path, original)
	_, err := m.Install(context.Background(), "opencode", ipc.IntegrationActionRequest{ConfigPath: path})
	if err == nil || fixtureContents(t, path) != original {
		t.Fatalf("malformed config was accepted: %v", err)
	}
}

func TestContinueKeepsSharedLegacyEnvironmentReference(t *testing.T) {
	m, root := integrationFixture(t)
	ctx := context.Background()
	path := filepath.Join(root, "config.json")
	original := "{\n  // Legacy loader accepts JSONC\n  \"models\": [],\n  \"env\": [\"OTHER_KEY\"],\n}\n"
	writeFixture(t, path, original)
	req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "fixture"}
	if _, err := m.Install(ctx, "continue", req); err != nil {
		t.Fatal(err)
	}
	source := fixtureContents(t, path)
	doc, err := parseObject(source, true)
	if err != nil {
		t.Fatal(err)
	}
	source = appendJSON(source, doc.field("models"), "", map[string]string{
		"title": "Another local client entry", "model": "fixture", "provider": "openai", "apiKey": LocalKeyEnv,
	})
	writeFixture(t, path, source)
	result, err := m.Remove(ctx, "continue", req)
	if err != nil || result.Status.Configured {
		t.Fatalf("remove: %+v %v", result, err)
	}
	out := fixtureContents(t, path)
	if !strings.Contains(out, "Legacy loader accepts JSONC") || !strings.Contains(out, "OTHER_KEY") ||
		!strings.Contains(out, "Another local client entry") || strings.Count(out, LocalKeyEnv) != 2 {
		t.Fatal(out)
	}
}

func TestSelectOpenCodeSkipsBrokenAndUnsupported(t *testing.T) {
	candidates := openCodeCandidates("darwin", "/Users/demo", func(string) (string, error) {
		return "/Users/demo/.opencode/bin/opencode", nil
	}, func(string) string { return "" })
	if len(candidates) < 2 || candidates[0] != "/Users/demo/.opencode/bin/opencode" || candidates[1] != "/opt/homebrew/bin/opencode" {
		t.Fatalf("unexpected darwin candidates: %v", candidates)
	}
	bin, ver := selectOpenCode(candidates, func(p string) bool {
		return p == "/Users/demo/.opencode/bin/opencode" || p == "/usr/local/bin/opencode" || p == "/opt/homebrew/bin/opencode"
	}, func(p string) (string, error) {
		switch p {
		case "/Users/demo/.opencode/bin/opencode":
			return "", fmt.Errorf("signal: killed")
		case "/usr/local/bin/opencode":
			return "opencode v1.9.0", nil
		case "/opt/homebrew/bin/opencode":
			return "opencode v2.6.7", nil
		default:
			return "", fmt.Errorf("unexpected")
		}
	})
	if bin != "/opt/homebrew/bin/opencode" || ver != "v2.6.7" {
		t.Fatalf("got (%q, %q), want (/opt/homebrew/bin/opencode, v2.6.7)", bin, ver)
	}
	// If none are supported, return the first existing candidate.
	bin, ver = selectOpenCode([]string{"/broken", "/old"}, func(string) bool { return true }, func(p string) (string, error) {
		if p == "/broken" {
			return "", fmt.Errorf("killed")
		}
		return "opencode v1.5.0", nil
	})
	if bin != "/broken" || ver != "" {
		t.Fatalf("fallback got (%q, %q), want (/broken, \"\")", bin, ver)
	}
}

func TestFindPluginCandidatesDarwinHelpers(t *testing.T) {
	candidates := findPluginCandidates("/opt/homebrew/bin/tamumux", "/Applications/TamuMux.app/Contents/Helpers/tamumux", "darwin")
	want := filepath.Join("/Applications/TamuMux.app/Contents/Helpers/..", "PlugIns", "opencode-tamumux")
	found := false
	for _, c := range candidates {
		if filepath.Clean(c) == filepath.Clean(want) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %q in darwin candidates: %v", want, candidates)
	}
}

func TestEditOpenCodeMultipleModelsAndServiceEnv(t *testing.T) {
	m, root := integrationFixture(t)
	ctx := context.Background()
	path := filepath.Join(root, "opencode.jsonc")
	writeFixture(t, path, "{\n  // keep comment\n  \"theme\": \"dark\"\n}\n")
	req := ipc.IntegrationActionRequest{
		ConfigPath: path,
		ModelIDs:   []string{"claude-haiku-4-5", "gpt-4.1"},
	}
	first, err := m.Install(ctx, "opencode", req)
	if err != nil || !first.Changed || !first.Status.Configured || !first.Status.PluginInstalled {
		t.Fatalf("install multi-model: %+v, %v", first, err)
	}
	after := fixtureContents(t, path)
	for _, s := range []string{"// keep comment", `"claude-haiku-4-5"`, `"gpt-4.1"`, `"tool_call": true`} {
		if !strings.Contains(after, s) {
			t.Errorf("missing %q in %s", s, after)
		}
	}
	again, err := m.Install(ctx, "opencode", req)
	if err != nil || again.Changed || fixtureContents(t, path) != after {
		t.Fatalf("multi-model not idempotent: %+v, %v", again, err)
	}
	removed, err := m.Remove(ctx, "opencode", req)
	if err != nil || !removed.Changed || removed.Status.Configured || removed.Status.PluginInstalled {
		t.Fatalf("remove multi-model: %+v, %v", removed, err)
	}
	if strings.Contains(fixtureContents(t, path), "tamumux") {
		t.Fatalf("tamumux remained after remove: %s", fixtureContents(t, path))
	}

	servicePath := filepath.Join(root, "service.json")
	writeFixture(t, servicePath, `{"password":"keep-existing-password","env":{"OTHER":"1"}}`)
	const localKey = "tmx_local_synthetic_test_value_1234"
	if err := syncOpenCodeServiceEnv(servicePath, localKey); err != nil {
		t.Fatalf("syncOpenCodeServiceEnv: %v", err)
	}
	updated := fixtureContents(t, servicePath)
	for _, s := range []string{`"password": "keep-existing-password"`, `"OTHER": "1"`, `"` + LocalKeyEnv + `": "` + localKey + `"`} {
		if !strings.Contains(updated, s) {
			t.Errorf("missing %q in service.json: %s", s, updated)
		}
	}
	// Malformed service.json must not be overwritten.
	badPath := filepath.Join(root, "bad-service.json")
	writeFixture(t, badPath, "{broken")
	if err := syncOpenCodeServiceEnv(badPath, localKey); err == nil || fixtureContents(t, badPath) != "{broken" {
		t.Fatalf("malformed service.json should fail unchanged: err=%v content=%q", err, fixtureContents(t, badPath))
	}
}

func TestSupportedOpenCodeVersion(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantOK    bool
		wantToken string
	}{
		{"bare_2_6_7", "2.6.7", true, "2.6.7"},
		{"v_prefix_2_6_7", "v2.6.7", true, "v2.6.7"},
		{"opencode_prefix_crlf", "opencode 2.6.7\r\n", true, "2.6.7"},
		{"opencode_v_prefix_lf", "opencode v2.6.7\n", true, "v2.6.7"},
		{"titlecase_prefix_crlf", "OpenCode v2.6.7\r\n", true, "v2.6.7"},
		{"slash_prefix", "opencode/2.6.7", true, "2.6.7"},
		{"cli_slash_prefix", "opencode-cli/v2.6.7", true, "v2.6.7"},
		{"at_prefix", "opencode@2.6.7", true, "2.6.7"},
		{"equals_prefix", "version=2.6.7", true, "2.6.7"},
		{"parens", "OpenCode (v2.6.7)", true, "v2.6.7"},
		{"ansi_colored", "\x1b[32m2.6.7\x1b[0m\r\n", true, "2.6.7"},
		{"ansi_prefixed", "\x1b[1;36mopencode v2.6.7\x1b[0m\r\n", true, "v2.6.7"},
		{"utf8_bom", "\ufeff2.6.7\r\n", true, "2.6.7"},
		{"utf16le_nul_bytes", "2\x00.\x006\x00.\x007\x00\r\x00\n\x00", true, "2.6.7"},
		{"multiline_node_warning_opencode", "(node:1234) DeprecationWarning\r\nUsing node v22.14.0\r\nopencode v2.6.7\r\n", true, "v2.6.7"},
		{"multiline_npm_warn_bare", "npm warn config 10.9.0\r\n2.6.7\r\n", true, "2.6.7"},
		{"inline_runtime_suffix", "opencode v2.6.7 (node v22.14.0)", true, "v2.6.7"},
		{"two_part_2_6", "2.6", true, "2.6"},
		{"two_part_v2_7", "opencode v2.7", true, "v2.7"},
		{"exact_min_2_6_0", "2.6.0", true, "2.6.0"},
		{"prerelease_2_6_7", "v2.6.7-rc.1", true, "v2.6.7-rc.1"},
		{"build_meta_2_6_7", "2.6.7+win64", true, "2.6.7+win64"},
		{"newer_minor_2_7_0", "2.7.0", true, "2.7.0"},
		{"double_digit_minor_2_10_0", "2.10.0", true, "2.10.0"},
		{"major_3_0_0", "3.0.0", true, "3.0.0"},
		{"major_v3_1_2", "opencode v3.1.2\r\n", true, "v3.1.2"},
		{"older_0_9_9", "0.9.9", false, "0.9.9"},
		{"older_1_2_3", "1.2.3", false, "1.2.3"},
		{"older_1_9_9", "opencode v1.9.9", false, "v1.9.9"},
		{"older_2_0_0", "2.0.0", false, "2.0.0"},
		{"older_2_5_0", "2.5.0", false, "2.5.0"},
		{"older_2_5_9", "2.5.9", false, "2.5.9"},
		{"older_2_5_10", "opencode v2.5.10\r\n", false, "v2.5.10"},
		{"empty", "", false, ""},
		{"whitespace", "  \r\n\t ", false, ""},
		{"no_version", "error: unknown flag --version", false, ""},
		{"ipv4_not_version", "listening on 127.0.0.1:4000", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := supportedVersion(tc.raw); got != tc.wantOK {
				t.Fatalf("supportedVersion(%q) = %v, want %v", tc.raw, got, tc.wantOK)
			}
			disp, _, _, _, ok := parseOpenCodeVersion(tc.raw)
			if tc.wantToken != "" {
				if !ok || disp != tc.wantToken {
					t.Fatalf("parseOpenCodeVersion(%q) = (%q, ok=%v), want (%q, true)", tc.raw, disp, ok, tc.wantToken)
				}
			} else if ok {
				t.Fatalf("parseOpenCodeVersion(%q) unexpectedly matched %q", tc.raw, disp)
			}
		})
	}
}

func TestOpenCodeWindowsCandidatesAndSelection(t *testing.T) {
	home := filepath.Join("C:", "Users", "Alice Smith")
	appData := filepath.Join(home, "AppData", "Roaming")
	localAppData := filepath.Join(home, "AppData", "Local")
	programData := filepath.Join("C:", "ProgramData")
	env := map[string]string{
		"APPDATA":      appData,
		"LOCALAPPDATA": localAppData,
		"ProgramData":  programData,
	}
	npmCmd := filepath.Join(appData, "npm", "opencode.cmd")
	candidates := openCodeCandidates("windows", home, func(name string) (string, error) {
		if name == "opencode" {
			return npmCmd, nil
		}
		return "", fmt.Errorf("not found")
	}, func(k string) string { return env[k] })

	wantPresent := []string{
		filepath.Join(appData, "npm", "node_modules", "@opencode", "cli", "bin", "opencode.exe"),
		filepath.Join(appData, "npm", "node_modules", "opencode-ai", "bin", "opencode.exe"),
		npmCmd,
		filepath.Join(home, ".opencode", "bin", "opencode.exe"),
		filepath.Join(home, ".bun", "bin", "opencode.exe"),
		filepath.Join(home, "scoop", "shims", "opencode.exe"),
		filepath.Join(localAppData, "Microsoft", "WinGet", "Links", "opencode.exe"),
		filepath.Join(programData, "chocolatey", "bin", "opencode.exe"),
		filepath.Join(localAppData, "Programs", "OpenCode", "opencode.exe"),
	}
	indexOf := func(target string) int {
		for i, c := range candidates {
			if strings.EqualFold(c, target) {
				return i
			}
		}
		return -1
	}
	for _, want := range wantPresent {
		if indexOf(want) < 0 {
			t.Fatalf("expected %q in windows candidates: %v", want, candidates)
		}
	}
	guiIdx := indexOf(filepath.Join(localAppData, "Programs", "OpenCode", "opencode.exe"))
	bunIdx := indexOf(filepath.Join(home, ".bun", "bin", "opencode.exe"))
	if guiIdx <= bunIdx {
		t.Fatalf("expected Programs\\OpenCode GUI binary (%d) after CLI paths like .bun (%d)", guiIdx, bunIdx)
	}

	// Extensionless shim from PATH on Windows should probe .exe/.cmd/.bat first.
	shim := filepath.Join(appData, "npm", "opencode")
	shimCandidates := openCodeCandidates("windows", home, func(name string) (string, error) {
		if name == "opencode" {
			return shim, nil
		}
		return "", fmt.Errorf("not found")
	}, func(k string) string { return env[k] })
	if len(shimCandidates) < 4 || shimCandidates[0] != shim+".exe" || shimCandidates[1] != shim+".cmd" || shimCandidates[2] != shim+".bat" || shimCandidates[3] != shim {
		t.Fatalf("unexpected extensionless windows shim candidates: %v", shimCandidates[:min(5, len(shimCandidates))])
	}

	// Selection normalizes ANSI/CRLF output and skips failing wrappers.
	bunBin := filepath.Join(home, ".bun", "bin", "opencode.exe")
	bin, ver := selectOpenCode(candidates, func(p string) bool {
		return strings.EqualFold(p, npmCmd) || strings.EqualFold(p, bunBin)
	}, func(p string) (string, error) {
		if strings.EqualFold(p, npmCmd) {
			return "", fmt.Errorf("context deadline exceeded")
		}
		return "\ufeff\x1b[32mopencode v2.6.7\x1b[0m\r\n", nil
	})
	if !strings.EqualFold(bin, bunBin) || ver != "v2.6.7" {
		t.Fatalf("got (%q, %q), want (%q, v2.6.7)", bin, ver, bunBin)
	}

	// Windows cmd.exe command line formatting preserves spaces in both script path and args.
	cmdLine := formatWindowsCmdLine(`C:\Users\Alice Smith\AppData\Roaming\npm\opencode.cmd`, "run", "--standalone", "Read the synthetic fixture.txt")
	wantCmdLine := `cmd.exe /d /s /c ""C:\Users\Alice Smith\AppData\Roaming\npm\opencode.cmd" run --standalone "Read the synthetic fixture.txt""`
	if cmdLine != wantCmdLine {
		t.Fatalf("formatWindowsCmdLine = %q, want %q", cmdLine, wantCmdLine)
	}
}

func TestOpenCodeDescribeLimitationMessages(t *testing.T) {
	m, _ := integrationFixture(t)
	ctx := context.Background()

	m.findOpenCode = func(context.Context) (string, string) { return "/usr/bin/opencode", "" }
	st, err := m.Status(ctx, "opencode", "")
	if err != nil || !st.Detected || st.Supported || !strings.Contains(st.Limitation, "could not be read") {
		t.Fatalf("unreadable version status: %+v, %v", st, err)
	}

	m.findOpenCode = func(context.Context) (string, string) { return "/usr/bin/opencode", "v2.5.9" }
	st, err = m.Status(ctx, "opencode", "")
	if err != nil || !st.Detected || st.Supported || !strings.Contains(st.Limitation, "v2.5.9") || !strings.Contains(st.Limitation, "v2.6 or newer") {
		t.Fatalf("older version status: %+v, %v", st, err)
	}

	m.findOpenCode = func(context.Context) (string, string) { return "/usr/bin/opencode", "2.6.7" }
	st, err = m.Status(ctx, "opencode", "")
	if err != nil || !st.Detected || !st.Supported || st.Limitation != "" {
		t.Fatalf("supported 2.6.7 status: %+v, %v", st, err)
	}
}

func TestOpenCodeProbeCacheAvoidsRepeatedSubprocessSpawns(t *testing.T) {
	m, _ := integrationFixture(t)
	ctx := context.Background()

	fakeBin := filepath.Join(t.TempDir(), "opencode.exe")
	if err := os.WriteFile(fakeBin, []byte("fake"), 0o700); err != nil {
		t.Fatal(err)
	}

	calls := 0
	m.findOpenCode = nil
	m.openCodeProbe = func(context.Context) (string, string) {
		calls++
		return fakeBin, "v2.6.7"
	}

	for i := 0; i < 4; i++ {
		st, err := m.Status(ctx, "opencode", "")
		if err != nil || !st.Detected || !st.Supported {
			t.Fatalf("call %d: unexpected status %+v, err=%v", i, st, err)
		}
	}
	if calls != 1 {
		t.Fatalf("expected OpenCode probe to be cached across repeated Status calls, got %d probes", calls)
	}

	// Explicit install invalidates the probe cache.
	if _, err := m.Install(ctx, "opencode", ipc.IntegrationActionRequest{DryRun: true}); err != nil {
		t.Fatalf("dry-run install: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected Install to re-probe OpenCode once, got %d probes", calls)
	}

	// Removing the binary invalidates the cached path immediately on next Status.
	if err := os.Remove(fakeBin); err != nil {
		t.Fatal(err)
	}
	m.openCodeProbe = func(context.Context) (string, string) {
		calls++
		return "", ""
	}
	st, err := m.Status(ctx, "opencode", "")
	if err != nil || st.Detected {
		t.Fatalf("expected removed binary to trigger fresh probe, got %+v, err=%v", st, err)
	}
	if calls != 3 {
		t.Fatalf("expected fresh probe after binary removal, got %d probes", calls)
	}
}

func TestOpenCodeAppImagePluginCandidates(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "AppImage")
	t.Setenv("APPDIR", appDir)
	want := filepath.Join(appDir, "usr", "share", "tamumux", "plugins", "opencode-tamumux")
	exe := filepath.Join(appDir, "usr", "bin", "tamumux")
	count := 0
	for _, candidate := range findPluginCandidates(exe, "", "linux") {
		if candidate == want {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("AppImage bundled plugin candidate appeared %d times, want 1", count)
	}
	exe = filepath.Join(t.TempDir(), "tamumux")
	for _, candidate := range findPluginCandidates(exe, "", "linux") {
		if candidate == want {
			return
		}
	}
	t.Fatal("APPDIR fallback was missing when the executable was outside the AppImage")
}
