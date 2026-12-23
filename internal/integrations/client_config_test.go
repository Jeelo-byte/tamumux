package integrations

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func TestNewFileBackedClientConfigLifecycle(t *testing.T) {
	ctx := context.Background()
	const secret = "plain-canary-value-913"
	for _, tc := range []struct {
		id, name, original  string
		expected, preserved []string
	}{
		{
			id: "claude-code", name: "settings.json",
			original:  `{"env":{"LOCAL_TOOL":"keep","ANTHROPIC_AUTH_TOKEN":"` + secret + `"},"model":"previous","other":true}` + "\n",
			expected:  []string{`"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000"`, `"model":"mock-model"`, `"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1"`, `"modelPicker": {`, `"model": "mock-model"`, `"model": "cached-model"`, `"replaceBuiltInOptions": true`},
			preserved: []string{`"LOCAL_TOOL":"keep"`, `"model":"previous"`, `"other":true`, secret},
		},
		{
			id: "codex", name: "config.toml",
			original: `# preferences
model = 'previous' # keep model note
model_provider = "work"
[model_providers.work] # work provider
name = "Work"
experimental_bearer_token = """
plain-canary-value-913
"""
[projects."/workspace"]
trust_level = "trusted"
`,
			expected:  []string{`[model_providers.tamumux]`, `base_url = "http://127.0.0.1:4000/v1"`, `model_provider = "tamumux"`, `model = "mock-model"`, `wire_api = "responses"`, `env_key = "TAMUMUX_LOCAL_API_KEY"`},
			preserved: []string{`model = 'previous' # keep model note`, `model_provider = "work"`, `[model_providers.work] # work provider`, `trust_level = "trusted"`, secret},
		},
		{
			id: "zed", name: "settings.json",
			original: `{
  // keep Zed settings
  "language_models": {
    "openai_compatible": {
      "work": {"api_url": "https://example.test/v1"}, // work provider
    },
  },
  "theme": "Paper",
}
`,
			expected:  []string{`"tamumux":`, `"api_url": "http://127.0.0.1:4000/v1"`, `"name": "mock-model"`, `"name": "cached-model"`},
			preserved: []string{"// keep Zed settings", "// work provider", `"work": {"api_url": "https://example.test/v1"}`, `"theme": "Paper"`},
		},
		{
			id: "aider", name: ".aider.conf.yml",
			original:  "# keep aider settings\nmodel: previous # model note\nopenai-api-key: " + secret + "\nauto-commits: false\n",
			expected:  []string{"openai-api-base: http://127.0.0.1:4000/v1", "model: openai/mock-model # model note"},
			preserved: []string{"# keep aider settings", "model: previous # model note", "auto-commits: false", secret},
		},
	} {
		t.Run(tc.id, func(t *testing.T) {
			m, _ := integrationFixture(t)
			path := filepath.Join(m.paths.RootDir, "clients", tc.id, tc.name)
			status, err := m.Status(ctx, tc.id, "")
			if err != nil || status.ConfigPath != path || !status.Supported || status.Configured {
				t.Fatalf("initial status: %+v %v", status, err)
			}
			writeFixture(t, path, tc.original)
			req := ipc.IntegrationActionRequest{ModelID: "mock-model", ModelIDs: []string{"cached-model"}, DryRun: true}
			preview, err := m.Install(ctx, tc.id, req)
			if err != nil || !preview.Changed || preview.Diff == "" || strings.Contains(preview.Diff, secret) ||
				preview.BackupPath != "" || fixtureContents(t, path) != tc.original {
				t.Fatalf("unsafe or missing preview: %+v %v", preview, err)
			}
			req.DryRun = false
			first, err := m.Install(ctx, tc.id, req)
			if err != nil || !first.Changed || !first.Status.Configured || first.Diff != preview.Diff ||
				first.BackupPath == "" || fixtureContents(t, first.BackupPath) != tc.original ||
				!strings.Contains(first.Message, "tamumux keys local-copy") {
				t.Fatalf("install: %+v %v", first, err)
			}
			content := fixtureContents(t, path)
			for _, expected := range tc.expected {
				if !strings.Contains(content, expected) {
					t.Errorf("missing %q after install:\n%s", expected, content)
				}
			}
			again, err := m.Install(ctx, tc.id, req)
			if err != nil || again.Changed || again.Diff != "" || fixtureContents(t, path) != content {
				t.Fatalf("install was not idempotent: %+v %v", again, err)
			}
			removed, err := m.Remove(ctx, tc.id, ipc.IntegrationActionRequest{})
			if err != nil || !removed.Changed || removed.Status.Configured || strings.Contains(removed.Diff, secret) {
				t.Fatalf("remove: %+v %v", removed, err)
			}
			content = fixtureContents(t, path)
			for _, expected := range tc.preserved {
				if !strings.Contains(content, expected) {
					t.Errorf("missing %q after removal:\n%s", expected, content)
				}
			}
		})
	}
}

func TestCodexDottedTablesAndCustomizedSettings(t *testing.T) {
	m, root := integrationFixture(t)
	path := filepath.Join(root, "config.toml")
	original := "model = 'previous'\r\nmodel_providers.'tamumux'.name = 'TamuMux' # existing setting\r\n" +
		"[profiles.example]\r\nmodel = 'preserve'\r\narray = [\r\n  ']', # note\r\n]\r\n"
	writeFixture(t, path, original)
	ctx := context.Background()
	req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "test"}
	if result, err := m.Install(ctx, "codex", req); err != nil || !result.Status.Configured {
		t.Fatalf("install: %+v %v", result, err)
	}
	content := fixtureContents(t, path)
	content = strings.Replace(content, `model_provider = "tamumux"`, `model_provider = "other"`, 1)
	content = strings.Replace(content, `model_providers.tamumux.wire_api = "responses"`, `model_providers.tamumux.wire_api = "custom"`, 1)
	writeFixture(t, path, content)
	res, err := m.Remove(ctx, "codex", req)
	if err != nil || !strings.Contains(res.Message, "customized") {
		t.Fatalf("remove: %+v %v", res, err)
	}
	content = fixtureContents(t, path)
	for _, want := range []string{`model_provider = "other"`, `model = "test"`, `wire_api = "custom"`, "name = 'TamuMux' # existing setting", "[profiles.example]\r\nmodel = 'preserve'"} {
		if !strings.Contains(content, want) {
			t.Errorf("removal lost %q in %s", want, content)
		}
	}
	if strings.Contains(content, "base_url") || strings.Contains(content, "env_key") {
		t.Fatal(content)
	}
}

func TestTOMLPreviewRedactsMultilineSecrets(t *testing.T) {
	const secret = "plain-canary-value-913"
	const source = "[model_providers.work]\nexperimental_bearer_token = '''\n" + secret + "\n'''\n"
	plan := editPlan{path: "config.toml", format: previewTOML,
		before: fileContents{data: source, exists: true}, after: fileContents{data: "", exists: true}}
	if diff := fileDiff(plan); strings.Contains(diff, secret) || !strings.Contains(diff, "[REDACTED]") {
		t.Fatalf("unsafe diff: %q", diff)
	}
}

func TestNewClientModelSelectionAndTrafficAliases(t *testing.T) {
	models := []api.ModelInfo{
		{ID: "first-chat", SupportsChat: true},
		{ID: "responses", SupportsResponses: true},
		{ID: "tamu-claude", SupportsChat: true},
	}
	for id, want := range map[string]string{"claude-code": "tamu-claude", "codex": "responses", "aider": "first-chat"} {
		var req ipc.IntegrationActionRequest
		FillModelSelection(id, &req, models)
		if req.ModelID != want {
			t.Fatalf("%s selected %q, want %q", id, req.ModelID, want)
		}
	}
	// Claude Code gets the full chat list for its modelPicker, and either
	// half of the selection can be filled without disturbing the other.
	var claudeReq ipc.IntegrationActionRequest
	FillModelSelection("claude-code", &claudeReq, models)
	if strings.Join(claudeReq.ModelIDs, ",") != "first-chat,tamu-claude" {
		t.Fatalf("claude-code model list = %v", claudeReq.ModelIDs)
	}
	explicit := ipc.IntegrationActionRequest{ModelID: "first-chat"}
	FillModelSelection("claude-code", &explicit, models)
	if explicit.ModelID != "first-chat" || strings.Join(explicit.ModelIDs, ",") != "first-chat,tamu-claude" {
		t.Fatalf("explicit claude-code selection = %+v", explicit)
	}
	listOnly := ipc.IntegrationActionRequest{ModelIDs: []string{"gpt-4.1", "claude-haiku-4-5"}}
	FillModelSelection("claude-code", &listOnly, nil)
	if listOnly.ModelID != "claude-haiku-4-5" {
		t.Fatalf("claude-code default from list = %q", listOnly.ModelID)
	}
	for id, alias := range map[string]string{"claude-code": "Claude", "roo-code": "kilo-code"} {
		status := api.IntegrationStatus{ID: id}
		now := time.Now()
		ObserveTraffic(&status, map[string]time.Time{id: now.Add(-time.Hour), alias: now})
		if !status.ClientTrafficSeen || status.LastClientTrafficAt == nil || !status.LastClientTrafficAt.Equal(now) {
			t.Fatalf("traffic missing for %s: %+v", id, status)
		}
	}
}

func TestClaudeCodeModelPickerLifecycle(t *testing.T) {
	ctx := context.Background()
	req := ipc.IntegrationActionRequest{
		ModelID:  "claude-haiku-4-5",
		ModelIDs: []string{"gpt-4.1", "claude-haiku-4-5", "gemini-2.5-flash"},
	}

	// A modelPicker and discovery flag the user wrote are never overwritten,
	// including on disconnect.
	m, _ := integrationFixture(t)
	path := filepath.Join(m.paths.RootDir, "clients", "claude-code", "settings.json")
	original := `{"env":{"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY":"0"},"modelPicker":{"options":[{"model":"mine","label":"Mine"}]},"other":true}` + "\n"
	writeFixture(t, path, original)
	res, err := m.Install(ctx, "claude-code", req)
	if err != nil || !strings.Contains(res.Message, "Preserved your existing modelPicker") ||
		!strings.Contains(res.Message, "Preserved your existing CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY") {
		t.Fatalf("install over user picker: %+v %v", res, err)
	}
	content := fixtureContents(t, path)
	for _, want := range []string{`"model":"mine"`, `"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY":"0"`, `"ANTHROPIC_BASE_URL": "http://127.0.0.1:4000"`} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q after install:\n%s", want, content)
		}
	}
	if _, err := m.Remove(ctx, "claude-code", ipc.IntegrationActionRequest{}); err != nil {
		t.Fatal(err)
	}
	content = fixtureContents(t, path)
	if !strings.Contains(content, `"model":"mine"`) || strings.Contains(content, "ANTHROPIC_BASE_URL") {
		t.Fatalf("disconnect disturbed user picker:\n%s", content)
	}

	// A TamuMux-written picker lists every discovered model (not just the
	// Claude ones gateway discovery would keep), refreshes on rerun, and is
	// removed on disconnect once the user has not customized it.
	m, _ = integrationFixture(t)
	path = filepath.Join(m.paths.RootDir, "clients", "claude-code", "settings.json")
	writeFixture(t, path, "{}\n")
	if _, err := m.Install(ctx, "claude-code", req); err != nil {
		t.Fatal(err)
	}
	content = fixtureContents(t, path)
	for _, want := range []string{`"model": "gpt-4.1"`, `"model": "gemini-2.5-flash"`, `"replaceBuiltInOptions": true`, `"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1"`} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q after install:\n%s", want, content)
		}
	}
	// An explicit --model can still set the default during an outage. It
	// should not replace a previously discovered lineup with a single row.
	type settings struct {
		Model       string
		ModelPicker json.RawMessage
	}
	var before, after settings
	if err := json.Unmarshal([]byte(content), &before); err != nil {
		t.Fatal(err)
	}
	res, err = m.Install(ctx, "claude-code", ipc.IntegrationActionRequest{ModelID: "manual"})
	content = fixtureContents(t, path)
	if err := json.Unmarshal([]byte(content), &after); err != nil {
		t.Fatal(err)
	}
	if err != nil || !strings.Contains(res.Message, "picker was left unchanged") ||
		after.Model != "manual" || string(after.ModelPicker) != string(before.ModelPicker) {
		t.Fatalf("setup without discovery: %+v %v\n%s", res, err, content)
	}
	refresh := ipc.IntegrationActionRequest{ModelID: "gpt-5", ModelIDs: []string{"gpt-5"}}
	if _, err := m.Install(ctx, "claude-code", refresh); err != nil {
		t.Fatal(err)
	}
	content = fixtureContents(t, path)
	if !strings.Contains(content, `"model":"gpt-5"`) || strings.Contains(content, "gemini-2.5-flash") {
		t.Fatalf("picker did not refresh:\n%s", content)
	}
	// Once customized, the picker is the user's again.
	writeFixture(t, path, strings.ReplaceAll(content, `"model":"gpt-5"`, `"model":"customized"`))
	res, err = m.Install(ctx, "claude-code", req)
	if err != nil || !strings.Contains(res.Message, "Preserved your existing modelPicker") {
		t.Fatalf("install over customized picker: %+v %v", res, err)
	}
	if _, err := m.Remove(ctx, "claude-code", ipc.IntegrationActionRequest{}); err != nil {
		t.Fatal(err)
	}
	content = fixtureContents(t, path)
	if !strings.Contains(content, `"model":"customized"`) || strings.Contains(content, "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY") ||
		strings.Contains(content, "ANTHROPIC_BASE_URL") {
		t.Fatalf("disconnect after customization:\n%s", content)
	}
}

func TestCrossPlatformBinaryAndZedDetection(t *testing.T) {
	notFound := func(string) (string, error) { return "", filepath.ErrBadPattern }
	home := filepath.Join("C:", "Users", "Dev")
	appData := filepath.Join(home, "AppData", "Roaming")
	localAppData := filepath.Join(home, "AppData", "Local")
	winEnv := func(k string) string {
		switch k {
		case "APPDATA":
			return appData
		case "LOCALAPPDATA":
			return localAppData
		default:
			return ""
		}
	}

	// Claude Code via npm .cmd on Windows
	claudeCmd := filepath.Join(appData, "npm", "claude.cmd")
	if !detectBinaryIn("claude", "windows", home, notFound, winEnv, func(p string) bool { return p == claudeCmd }) {
		t.Fatalf("expected Windows npm claude.cmd to be detected")
	}
	// Codex via WinGet Links on Windows
	codexExe := filepath.Join(localAppData, "Microsoft", "WinGet", "Links", "codex.exe")
	if !detectBinaryIn("codex", "windows", home, notFound, winEnv, func(p string) bool { return p == codexExe }) {
		t.Fatalf("expected Windows WinGet codex.exe to be detected")
	}
	// Aider via ~/.local/bin on Windows
	aiderExe := filepath.Join(home, ".local", "bin", "aider.exe")
	if !detectBinaryIn("aider", "windows", home, notFound, winEnv, func(p string) bool { return p == aiderExe }) {
		t.Fatalf("expected Windows .local\\bin\\aider.exe to be detected")
	}
	// Claude via ~/.bun/bin on macOS/Linux
	bunClaude := filepath.Join("/home/dev", ".bun", "bin", "claude")
	if !detectBinaryIn("claude", "linux", "/home/dev", notFound, func(string) string { return "" }, func(p string) bool { return p == bunClaude }) {
		t.Fatalf("expected Linux ~/.bun/bin/claude to be detected")
	}

	// Zed detection and config dir on Windows
	zedExe := filepath.Join(localAppData, "Programs", "Zed", "Zed.exe")
	if !detectZedIn("windows", home, notFound, winEnv, func(p string) bool { return p == zedExe }, func(string) bool { return false }) {
		t.Fatalf("expected Windows Programs\\Zed\\Zed.exe to be detected")
	}
	zedAppData := filepath.Join(appData, "Zed")
	if !detectZedIn("windows", home, notFound, winEnv, func(string) bool { return false }, func(p string) bool { return p == zedAppData }) {
		t.Fatalf("expected Windows APPDATA\\Zed config dir to be detected")
	}
	if got := zedConfigDir("windows", home, winEnv); got != zedAppData {
		t.Fatalf("zedConfigDir(windows) = %q, want %q", got, zedAppData)
	}
	if got := zedConfigDir("darwin", "/Users/dev", func(string) string { return "" }); got != filepath.Join("/Users/dev", ".config", "zed") {
		t.Fatalf("zedConfigDir(darwin) = %q, want ~/.config/zed", got)
	}
	if got := zedConfigDir("windows", home, func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return filepath.Join(home, "custom-xdg")
		}
		return winEnv(k)
	}); got != filepath.Join(home, "custom-xdg", "zed") {
		t.Fatalf("zedConfigDir with XDG_CONFIG_HOME = %q", got)
	}
}
