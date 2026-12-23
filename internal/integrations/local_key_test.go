package integrations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

const (
	firstLocalKey   = "local-credential-canary-1"
	rotatedLocalKey = "local-credential-canary-2"
	previousKey     = "previous-client-credential"
)

func TestLocalKeyInstallRotatePreviewAndDisconnect(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		id, filename, original string
		extraFiles             map[string]string
		keyFiles               []string
		wantInstalled          []string
	}{
		{
			id: "codex", filename: "config.toml",
			original:      "[model_providers.tamumux]\nexperimental_bearer_token = '" + previousKey + "'\n",
			keyFiles:      []string{"config.toml"},
			wantInstalled: []string{`experimental_bearer_token = "` + firstLocalKey + `"`, `wire_api = "responses"`},
		},
		{
			id: "claude-code", filename: "settings.json",
			original:      `{"env":{"ANTHROPIC_API_KEY":"conflicting-credential","ANTHROPIC_AUTH_TOKEN":"` + previousKey + `","OTHER":"keep"}}`,
			keyFiles:      []string{"settings.json"},
			wantInstalled: []string{`"ANTHROPIC_AUTH_TOKEN":"` + firstLocalKey + `"`, `"ANTHROPIC_API_KEY":"conflicting-credential"`},
		},
		{
			id: "aider", filename: ".aider.conf.yml",
			original:      "openai-api-key: " + previousKey + " # user credential\n",
			keyFiles:      []string{".aider.conf.yml"},
			wantInstalled: []string{"openai-api-key: " + firstLocalKey + " # user credential"},
		},
		{
			id: "continue", filename: "config.yaml",
			original: "name: Existing\nversion: 1.0.0\nschema: v1\nmodels: []\n",
			extraFiles: map[string]string{
				".env": "# keep this comment\r\nexport TAMUMUX_LOCAL_API_KEY = '" + previousKey + "' # user setting\r\nOTHER=keep\r\n",
			},
			keyFiles:      []string{".env"},
			wantInstalled: []string{continueSecret},
		},
		{
			id: "continue", filename: "config.json",
			original:      "{}\n",
			extraFiles:    map[string]string{".env": "# user notes\nOTHER=keep\n"},
			keyFiles:      []string{".env"},
			wantInstalled: []string{`"env": [`, `"TAMUMUX_LOCAL_API_KEY"`},
		},
		{
			id: "opencode", filename: "opencode.jsonc",
			original: "{}\n",
			extraFiles: map[string]string{
				"service.json": `{"env":{"OTHER":"keep","TAMUMUX_GATEWAY_ORIGIN":"http://127.0.0.1:4030"},"other":true}`,
				"auth.json":    `{"work":{"type":"api","key":"unrelated-auth-credential"},"tamumux":{"type":"api","key":"` + previousKey + `"}}`,
			},
			keyFiles:      []string{"service.json", "auth.json"},
			wantInstalled: []string{`"apiKey":`, "{env:" + LocalKeyEnv + "}"},
		},
		{
			id: "zed", filename: "settings.json", original: "{}\n",
			wantInstalled: []string{`"max_tokens": 128000`, `"capabilities":`, `"tools": true`, `"chat_completions": true`},
		},
	} {
		t.Run(test.id+"/"+test.filename, func(t *testing.T) {
			m, root := integrationFixture(t)
			t.Setenv("XDG_DATA_HOME", filepath.Join(root, "outside-profile"))
			dir := filepath.Join(m.paths.RootDir, "clients", test.id)
			cfg := filepath.Join(dir, test.filename)
			originals := map[string]string{test.filename: test.original}
			for name, content := range test.extraFiles {
				originals[name] = content
			}
			for name, content := range originals {
				path := filepath.Join(dir, name)
				writeFixture(t, path, content)
				if err := os.Chmod(path, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			req := ipc.IntegrationActionRequest{ModelID: "fixture-model", SyncServiceEnv: true, DryRun: true}
			preview, err := m.InstallWithLocalKey(ctx, test.id, req, firstLocalKey)
			if err != nil || !preview.Changed || preview.BackupPath != "" {
				t.Fatalf("install preview failed: %v", err)
			}
			assertCredentialRedacted(t, preview)
			for name, original := range originals {
				if fixtureContents(t, filepath.Join(dir, name)) != original {
					t.Fatalf("install preview changed %s", name)
				}
			}

			req.DryRun = false
			installed, err := m.InstallWithLocalKey(ctx, test.id, req, firstLocalKey, 45127)
			if err != nil || !installed.Changed || !installed.Status.Configured || installed.Status.ConfigPath != cfg {
				t.Fatalf("install failed: %v", err)
			}
			assertCredentialRedacted(t, installed)
			if test.id == "claude-code" && !strings.Contains(installed.Message, "clear ANTHROPIC_API_KEY") {
				t.Fatal("missing Claude Code conflict warning")
			}
			if test.id == "zed" && !strings.Contains(installed.Message, "Zed's AI settings") {
				t.Fatal("missing Zed fallback for isolated profiles")
			}
			for _, want := range test.wantInstalled {
				if !strings.Contains(fixtureContents(t, cfg), want) {
					t.Fatal("missing expected installed setting")
				}
			}
			if test.id == "codex" && strings.Contains(fixtureContents(t, cfg), "env_key") {
				t.Fatal("Codex configured both auth methods")
			}
			if (test.id == "opencode" || test.id == "continue" || test.id == "zed") &&
				strings.Contains(fixtureContents(t, cfg), firstLocalKey) {
				t.Fatal("raw key written to primary config")
			}
			for _, name := range test.keyFiles {
				assertKeyFile(t, filepath.Join(dir, name), firstLocalKey)
			}
			if test.id == "opencode" {
				if !strings.Contains(fixtureContents(t, filepath.Join(dir, "service.json")), `"TAMUMUX_GATEWAY_ORIGIN": "http://127.0.0.1:45127"`) {
					t.Fatal("OpenCode service did not use the live gateway origin")
				}
				content := fixtureContents(t, cfg)
				if !strings.Contains(content, "http://127.0.0.1:45127/v1") ||
					!strings.Contains(content, `"gatewayOrigin": "http://127.0.0.1:45127"`) {
					t.Fatal("OpenCode provider and standalone plugin did not use the live gateway port")
				}
			}
			again, err := m.InstallWithLocalKey(ctx, test.id, req, firstLocalKey, 45127)
			if err != nil || again.Changed || again.Diff != "" {
				t.Fatalf("repeat install changed configuration: %v", err)
			}
			rotated, err := m.InstallWithLocalKey(ctx, test.id, req, rotatedLocalKey, 45127)
			if err != nil || rotated.Changed != (len(test.keyFiles) != 0) {
				t.Fatalf("rotate failed: %v", err)
			}
			assertCredentialRedacted(t, rotated)
			for _, name := range test.keyFiles {
				path := filepath.Join(dir, name)
				assertKeyFile(t, path, rotatedLocalKey)
				if strings.Contains(fixtureContents(t, path), firstLocalKey) {
					t.Fatalf("old credential left in %s", name)
				}
			}
			files, err := filepath.Glob(filepath.Join(m.paths.RootDir, "integrations", "*.json"))
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range files {
				if data := fixtureContents(t, path); strings.Contains(data, firstLocalKey) || strings.Contains(data, rotatedLocalKey) {
					t.Fatal("ownership metadata contains a local bearer key")
				}
			}

			req.DryRun = true
			preview, err = m.Remove(ctx, test.id, req)
			if err != nil || !preview.Changed || preview.BackupPath != "" {
				t.Fatalf("disconnect preview failed: %v", err)
			}
			assertCredentialRedacted(t, preview)
			for _, name := range test.keyFiles {
				assertKeyFile(t, filepath.Join(dir, name), rotatedLocalKey)
			}
			req.DryRun = false
			removed, err := m.Remove(ctx, test.id, req)
			if err != nil || !removed.Changed || removed.Status.Configured {
				t.Fatalf("disconnect failed: %v", err)
			}
			assertCredentialRedacted(t, removed)
			for _, name := range test.keyFiles {
				content := fixtureContents(t, filepath.Join(dir, name))
				if strings.Contains(content, firstLocalKey) || strings.Contains(content, rotatedLocalKey) {
					t.Fatalf("disconnect left generated credentials in %s", name)
				}
				if strings.Contains(originals[name], previousKey) && !strings.Contains(content, previousKey) {
					t.Fatalf("disconnect did not restore the previous credential in %s", name)
				}
			}
			if test.id == "continue" && fixtureContents(t, filepath.Join(dir, ".env")) != originals[".env"] {
				t.Fatal("Continue lost existing dotenv formatting")
			}
			if test.id == "opencode" {
				if !strings.Contains(fixtureContents(t, filepath.Join(dir, "auth.json")), "unrelated-auth-credential") ||
					!strings.Contains(fixtureContents(t, filepath.Join(dir, "service.json")), `"OTHER": "keep"`) ||
					!strings.Contains(fixtureContents(t, filepath.Join(dir, "service.json")), "http://127.0.0.1:4030") {
					t.Fatal("OpenCode lost an unrelated auth or service entry")
				}
				if _, err := os.Stat(filepath.Join(root, "outside-profile", "opencode", "auth.json")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("isolated OpenCode touched the global auth store")
				}
			}
			for _, pattern := range []string{"*.bak", "commands/*.bak"} {
				backups, err := filepath.Glob(filepath.Join(dir, pattern))
				if err != nil {
					t.Fatal(err)
				}
				for _, backup := range backups {
					if data := fixtureContents(t, backup); strings.Contains(data, firstLocalKey) || strings.Contains(data, rotatedLocalKey) {
						t.Fatal("backup contains a local bearer key")
					}
				}
			}
		})
	}
}

func assertCredentialRedacted(t *testing.T, result ipc.IntegrationActionResult) {
	t.Helper()
	for _, key := range []string{firstLocalKey, rotatedLocalKey, previousKey, "unrelated-auth-credential", "conflicting-credential"} {
		if strings.Contains(canonical(result), key) {
			t.Fatal("integration result exposed a credential")
		}
	}
}

func assertKeyFile(t *testing.T, path, key string) {
	t.Helper()
	if !strings.Contains(fixtureContents(t, path), key) {
		t.Fatalf("%s is missing its local key", filepath.Base(path))
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("%s mode = %o, want 600", filepath.Base(path), info.Mode().Perm())
	}
}

func TestCodexMigratesOwnedEnvKeyAndPreservesPriorValue(t *testing.T) {
	ctx := context.Background()
	for _, env := range []string{"", "PREVIOUS_ENV_KEY"} {
		t.Run(env, func(t *testing.T) {
			m, root := integrationFixture(t)
			path := filepath.Join(root, "config.toml")
			if env != "" {
				writeFixture(t, path, "[model_providers.tamumux]\nenv_key = '"+env+"'\n")
			}
			req := ipc.IntegrationActionRequest{ConfigPath: path, ModelID: "responses-model"}
			if _, err := m.Install(ctx, "codex", req); err != nil {
				t.Fatal(err)
			}
			if _, err := m.InstallWithLocalKey(ctx, "codex", req, firstLocalKey); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(fixtureContents(t, path), "env_key") {
				t.Fatal("Codex env_key still present after migration")
			}
			if _, err := m.Remove(ctx, "codex", req); err != nil {
				t.Fatal(err)
			}
			content := fixtureContents(t, path)
			if strings.Contains(content, "experimental_bearer_token") ||
				(env == "" && strings.Contains(content, "[model_providers.tamumux]")) ||
				(env != "" && !strings.Contains(content, "env_key = '"+env+"'")) {
				t.Fatal("disconnect did not restore the provider's initial auth configuration")
			}
		})
	}
}

func TestWindowsUserEnvOwnershipWithoutRegistryWrites(t *testing.T) {
	m, root := integrationFixture(t)
	env := map[string]string{zedKeyEnv: "custom-zed-key"}
	m.openCodeRun = func(_ context.Context, _, _, _ string, args ...string) ([]byte, error) {
		if args[0] == "debug" {
			return []byte(filepath.Join(root, "xdg", "opencode", "opencode.db")), nil
		}
		if args[1] == "list" {
			return []byte("[]"), nil
		}
		return nil, nil
	}
	writes := 0
	m.userEnv = func(name string, update func(*string) (*string, error)) (bool, error) {
		var current *string
		if value, exists := env[name]; exists {
			current = &value
		}
		next, err := update(current)
		if err != nil || sameValue(current, next) {
			return false, err
		}
		writes++
		if next == nil {
			delete(env, name)
		} else {
			env[name] = *next
		}
		return true, nil
	}
	ctx := context.Background()
	req := ipc.IntegrationActionRequest{ModelID: "fixture"}
	for _, id := range []string{"zed", "codex", "opencode"} {
		req.ConfigPath = filepath.Join(root, id, chooseConfig("", id))
		if _, err := m.InstallWithLocalKey(ctx, id, req, firstLocalKey); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 0 {
		t.Fatal("named profile and TAMUMUX_HOME must leave the user environment alone")
	}
	m.paths.Profile = config.DefaultProfile
	req.ConfigPath = filepath.Join(root, "zed", "settings.json")
	if _, err := m.InstallWithLocalKey(ctx, "zed", req, firstLocalKey); err != nil || writes != 0 {
		t.Fatalf("default profile with TAMUMUX_HOME used user environment: %v", err)
	}
	t.Setenv("TAMUMUX_HOME", "")
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg"))
	m.paths.Profile = "named"
	if _, err := m.InstallWithLocalKey(ctx, "zed", req, firstLocalKey); err != nil || writes != 0 {
		t.Fatalf("named profile without TAMUMUX_HOME used user environment: %v", err)
	}
	m.paths.Profile = config.DefaultProfile
	req.DryRun = true
	if _, err := m.InstallWithLocalKey(ctx, "zed", req, firstLocalKey); err != nil || writes != 0 {
		t.Fatalf("dry run used user environment: %v", err)
	}
	req.DryRun = false
	zed, err := m.InstallWithLocalKey(ctx, "zed", req, firstLocalKey)
	if err != nil || env[zedKeyEnv] != firstLocalKey || !strings.Contains(zed.Message, "Reopen the client") {
		t.Fatalf("Zed didn't sync its environment: %v", err)
	}
	assertCredentialRedacted(t, zed)
	if _, err := m.Remove(ctx, "zed", req); err != nil || env[zedKeyEnv] != "custom-zed-key" {
		t.Fatalf("Zed didn't restore the existing environment: %v", err)
	}
	codex := ipc.IntegrationActionRequest{ModelID: "fixture", ConfigPath: filepath.Join(root, "codex-config.toml")}
	openCode := ipc.IntegrationActionRequest{ModelID: "fixture", ConfigPath: filepath.Join(root, "oc", "opencode.jsonc")}
	if _, err := m.InstallWithLocalKey(ctx, "codex", codex, firstLocalKey); err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallWithLocalKey(ctx, "opencode", openCode, firstLocalKey, 45127); err != nil {
		t.Fatal(err)
	}
	if env[openCodeOriginEnv] != "http://127.0.0.1:45127" {
		t.Fatal("OpenCode did not sync the live gateway origin to the Windows environment")
	}
	auth := filepath.Join(root, "xdg", "opencode", "auth.json")
	assertKeyFile(t, auth, firstLocalKey)
	if _, err := m.Remove(ctx, "codex", codex); err != nil || env[LocalKeyEnv] != firstLocalKey {
		t.Fatalf("Codex removed the shared OpenCode variable: %v", err)
	}
	if _, err := m.Remove(ctx, "opencode", openCode); err != nil {
		t.Fatal(err)
	}
	if _, exists := env[LocalKeyEnv]; exists || strings.Contains(fixtureContents(t, auth), "tamumux") {
		t.Fatal("OpenCode left a managed credential after disconnect")
	}
	if _, exists := env[openCodeOriginEnv]; exists {
		t.Fatal("OpenCode left its managed gateway origin after disconnect")
	}
}
