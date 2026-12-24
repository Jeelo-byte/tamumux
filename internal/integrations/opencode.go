package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var (
	openCodeServiceKey = []string{"env", LocalKeyEnv}
	openCodeOriginPath = []string{"env", openCodeOriginEnv}
	openCodeAuthKey    = []string{"tamumux"}
)

const openCodeOriginEnv = "TAMUMUX_GATEWAY_ORIGIN"

func (m *Manager) planOpenCodeAuth(configPath string, owned *ownership, localKey, origin string, remove bool) ([]editPlan, []string, error) {
	if localKey == "" && !remove {
		return nil, nil, nil
	}
	authPath := owned.OpenCodeAuthPath
	if authPath == "" && !remove {
		var err error
		authPath, err = m.openCodeAuthPath()
		if err != nil {
			return nil, nil, err
		}
		owned.OpenCodeAuthPath = authPath
	}
	var edits []editPlan
	var warnings []string
	for _, target := range []struct {
		path  string
		field []string
		value any
	}{
		{filepath.Join(filepath.Dir(configPath), "service.json"), openCodeServiceKey, localKey},
		{authPath, openCodeAuthKey, map[string]string{"type": "api", "key": localKey}},
	} {
		if _, managed := owned.Settings[strings.Join(target.field, ".")]; remove && !managed {
			continue
		}
		if sameConfigPath(target.path, configPath) || target.path == "" {
			return nil, nil, fmt.Errorf("OpenCode configuration and credential paths must be distinct")
		}
		edit, warning, err := planOpenCodeKey(target.path, target.field, target.value, origin, owned, remove)
		if err != nil {
			return nil, nil, err
		}
		edits = append(edits, edit)
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return edits, warnings, nil
}

func (m *Manager) openCodeAuthPath() (string, error) {
	if m.isolatedProfile() {
		return filepath.Join(m.paths.RootDir, "clients", "opencode", "auth.json"), nil
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Abs(filepath.Join(data, "opencode", "auth.json"))
}

func planOpenCodeKey(path string, field []string, value any, origin string, owned *ownership, remove bool) (editPlan, string, error) {
	src, err := readConfigFile(path)
	if err != nil {
		return editPlan{}, "", err
	}
	p := editPlan{path: path, before: src, after: src, format: previewJSON, private: true}
	if !remove {
		p.after.mode, p.after.exists = 0o600, true
		if strings.TrimSpace(p.after.data) == "" {
			p.after.data = "{}\n"
		}
	}
	key := strings.Join(field, ".")
	if key == "tamumux" {
		p.format = previewAuthJSON
	}
	data, warning, err := editJSONField(p.after.data, false, field, value, owned, remove)
	if err != nil {
		return editPlan{}, "", fmt.Errorf("edit OpenCode %s: %w", filepath.Base(path), err)
	}
	if key == "env."+LocalKeyEnv {
		if origin != "" {
			var originWarning string
			data, originWarning, err = editJSONField(data, false, openCodeOriginPath, origin, owned, remove)
			if err != nil {
				return editPlan{}, "", fmt.Errorf("edit OpenCode service.json: %w", err)
			}
			warning = strings.TrimSpace(warning + " " + originWarning)
		}
		if _, managed := owned.Settings[key]; !remove && !managed {
			// Earlier versions synced this dedicated service variable without
			// ownership metadata. Adopt it when it matches the current local key.
			desired := canonical(value)
			planValue(owned.Settings, key, nil, &desired, false)
		}
		if !remove && data != src.data {
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, []byte(data), "", "  "); err != nil {
				return editPlan{}, "", fmt.Errorf("invalid OpenCode service.json")
			}
			data = pretty.String()
		}
	}
	p.after.data = data
	return p, warning, nil
}

func runOpenCodeAccountCommand(ctx context.Context, bin, configPath, stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := openCodeCommand(ctx, bin, args...)
	cmd.Dir = filepath.Dir(configPath)
	cmd.Env = append(os.Environ(), "OPENCODE_CONFIG="+configPath, "OPENCODE_DISABLE_AUTOUPDATE=1")
	cmd.Stdin = strings.NewReader(stdin)
	return cmd.Output()
}

func (m *Manager) syncOpenCodeAccount(ctx context.Context, configPath, localKey, credentialID string, ownedIDs []string) error {
	bin, _ := m.probeOpenCode(ctx)
	if bin == "" {
		return errors.New("OpenCode is unavailable for standalone key sync")
	}
	dbOutput, err := m.openCodeRun(ctx, bin, configPath, "", "debug", "paths", "db")
	if err != nil {
		return errors.New("could not locate the OpenCode credential database")
	}
	if err := privateOpenCodeDB(strings.TrimSpace(string(dbOutput))); err != nil {
		return fmt.Errorf("secure OpenCode credential database: %w", err)
	}
	// OpenCode v2 imports auth.json only when migrating the database. Use
	// the supported import command for existing databases and key rotation.
	credential := canonical([]any{map[string]any{
		"id": credentialID, "integrationID": "tamumux", "label": "TamuMux managed local key", "active": true,
		"value": map[string]string{"type": "key", "key": localKey},
	}})
	if _, err := m.openCodeRun(ctx, bin, configPath, credential, "auth", "import", "--standalone", "--log-level", "none"); err != nil {
		return errors.New("OpenCode could not import the standalone credential")
	}
	if _, err := m.openCodeRun(ctx, bin, configPath, "", "auth", "switch", "tamumux", credentialID, "--standalone", "--log-level", "none"); err != nil {
		return errors.New("OpenCode could not activate the standalone credential")
	}
	if err := m.removeOpenCodeAccounts(ctx, bin, configPath, ownedIDs, credentialID); err != nil {
		return err
	}
	return privateOpenCodeDB(strings.TrimSpace(string(dbOutput)))
}

func privateOpenCodeDB(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n") {
		return errors.New("expected a persistent, absolute database path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		if err := f.Close(); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		file := path + suffix
		info, err := os.Lstat(file)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("OpenCode database and its sidecar files must be regular files")
		}
		if err := os.Chmod(file, 0o600); err != nil {
			return err
		}
		if err := protectLocalKeyFile(file); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) removeOpenCodeAccounts(ctx context.Context, bin, configPath string, ownedIDs []string, keepID string) error {
	if !slices.ContainsFunc(ownedIDs, func(id string) bool { return id != keepID }) {
		return nil
	}
	data, err := m.openCodeRun(ctx, bin, configPath, "", "auth", "list", "--format", "json", "--standalone", "--log-level", "none")
	var integrations []struct {
		ID          string
		Connections []struct{ ID string }
	}
	if err != nil || json.Unmarshal(data, &integrations) != nil {
		return errors.New("OpenCode could not list saved accounts")
	}
	for _, integration := range integrations {
		if integration.ID != "tamumux" {
			continue
		}
		for _, connection := range integration.Connections {
			if id := connection.ID; id != keepID && slices.Contains(ownedIDs, id) {
				if _, err := m.openCodeRun(ctx, bin, configPath, "", "auth", "logout", "tamumux", id, "--standalone", "--log-level", "none"); err != nil {
					return errors.New("OpenCode could not remove the managed standalone credential")
				}
			}
		}
	}
	return nil
}

func editOpenCode(src fileContents, path string, owned *ownership, plugin string, port int, modelsToAdd []string, adopt, remove bool) (string, []string, error) {
	if !src.exists && remove {
		return "", nil, nil
	}
	out := src.data
	if !src.exists {
		out = "{}\n"
	}
	jsonc := strings.EqualFold(filepath.Ext(path), ".jsonc")
	root, err := parseObject(out, jsonc)
	if err != nil {
		return "", nil, err
	}
	providers := root.field("provider")
	if providers != nil && providers.kind != '{' {
		return "", nil, fmt.Errorf("OpenCode provider field must be an object")
	}
	var warnings []string
	var current *node
	if providers != nil {
		current = providers.field("tamumux")
	}
	if remove {
		if current != nil {
			if slices.Contains(owned.Provider, canonical(current.value)) {
				if owned.ProviderContainer && len(providers.children) == 1 {
					out = removeJSON(out, root, providers)
				} else {
					out = removeJSON(out, providers, current)
				}
			} else {
				warnings = append(warnings, "Preserved the existing or customized tamumux provider.")
			}
		}
	} else {
		if native := root.field("providers"); native != nil && native.field("tamumux") != nil {
			return "", nil, fmt.Errorf("OpenCode already has a native V2 tamumux provider; it remains under your control")
		}
		if current != nil && !slices.Contains(owned.Provider, canonical(current.value)) {
			if adopt || isTamuMuxGeneratedOpenCodeProvider(current.value) {
				owned.Provider = addOwned(owned.Provider, canonical(current.value))
				warnings = append(warnings, "Adopted existing TamuMux provider block and refreshed configuration.")
			} else {
				return "", nil, fmt.Errorf("OpenCode already has an existing or customized tamumux provider (rerun with --adopt to replace)")
			}
		}
		models := map[string]any{}
		if current != nil {
			if fields, ok := current.value.(map[string]any); ok {
				if existing, ok := fields["models"].(map[string]any); ok {
					maps.Copy(models, existing)
				}
			}
		}
		for _, model := range modelsToAdd {
			if model = strings.TrimSpace(model); model != "" {
				models[model] = map[string]any{"name": model, "tool_call": true}
			}
		}
		desired := openCodeProvider(port, models)
		expected := canonical(desired)
		switch {
		case providers == nil:
			out = appendJSON(out, root, "provider", map[string]any{"tamumux": desired})
			owned.ProviderContainer = true
		case current == nil:
			out = appendJSON(out, providers, "tamumux", desired)
		case canonical(current.value) != expected:
			// Keep all comments even when replacing an owned value.
			comments := jsonComments(out[current.start:current.end])
			out = out[:current.start] + comments + expected + out[current.end:]
		}
		owned.Provider = addOwned(owned.Provider, expected)
	}
	root, err = parseObject(out, jsonc)
	if err != nil {
		return "", nil, err
	}
	plugins := root.field("plugins")
	if plugins != nil && plugins.kind != '[' {
		return "", nil, fmt.Errorf("OpenCode plugins field must be an array")
	}
	if !remove {
		plugin = filepath.ToSlash(plugin)
		if owned.Plugin != "" && owned.Plugin != plugin {
			out = removePlugin(out, root, plugins, owned, false)
			root, err = parseObject(out, jsonc)
			if err != nil {
				return "", nil, err
			}
			plugins = root.field("plugins")
		}
	}
	if remove {
		out = removePlugin(out, root, plugins, owned, owned.PluginContainer)
	} else {
		out = installOpenCodePlugin(out, root, plugins, owned, plugin, port)
	}
	_, err = parseObject(out, jsonc)
	return out, warnings, err
}

func isTamuMuxGeneratedOpenCodeProvider(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for k := range m {
		switch k {
		case "name", "npm", "options", "models", "headers":
		default:
			return false
		}
	}
	name, _ := m["name"].(string)
	npm, _ := m["npm"].(string)
	if name != "TamuMux" || npm != "@ai-sdk/openai-compatible" {
		return false
	}
	opts, ok := m["options"].(map[string]any)
	if !ok {
		return false
	}
	for k, val := range opts {
		switch k {
		case "baseURL", "apiKey":
		case "includeUsage":
			if b, ok := val.(bool); !ok || !b {
				return false
			}
		default:
			return false
		}
	}
	baseURL, _ := opts["baseURL"].(string)
	apiKey, _ := opts["apiKey"].(string)
	if apiKey != "{env:"+LocalKeyEnv+"}" {
		return false
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") || u.Path != "/v1" {
		return false
	}
	headers, ok := m["headers"].(map[string]any)
	if !ok || len(headers) != 1 {
		return false
	}
	clientHeader, _ := headers["X-TamuMux-Client"].(string)
	return clientHeader == "opencode"
}

func openCodeProvider(port int, models map[string]any) map[string]any {
	return map[string]any{
		"name": "TamuMux",
		"npm":  "@ai-sdk/openai-compatible",
		"options": map[string]any{
			"baseURL":      inferenceURL(port),
			"apiKey":       "{env:" + LocalKeyEnv + "}",
			"includeUsage": true,
		},
		"models":  models,
		"headers": map[string]string{"X-TamuMux-Client": "opencode"},
	}
}

func installOpenCodePlugin(source string, root, plugins *node, owned *ownership, path string, port int) string {
	entry := map[string]any{"package": path, "options": map[string]string{"gatewayOrigin": loopbackURL(port)}}
	desired := canonical(entry)
	if plugins == nil {
		owned.Plugin, owned.PluginValue, owned.PluginContainer = path, desired, true
		return appendJSON(source, root, "plugins", []any{entry})
	}
	for _, item := range plugins.children {
		if openCodePluginPath(item) != path {
			continue
		}
		if canonical(item.value) == desired || !managedOpenCodePlugin(owned, item) {
			return source
		}
		owned.PluginValue = desired
		return source[:item.start] + jsonComments(source[item.start:item.end]) + desired + source[item.end:]
	}
	owned.Plugin, owned.PluginValue = path, desired
	return appendJSON(source, plugins, "", entry)
}

func openCodePluginPath(item *node) string {
	if item.kind == '{' {
		item = item.field("package")
	}
	if item != nil {
		value, _ := item.value.(string)
		return value
	}
	return ""
}

func managedOpenCodePlugin(owned *ownership, item *node) bool {
	if owned.PluginValue == "" {
		return item.kind == '"' && item.value == owned.Plugin
	}
	return canonical(item.value) == owned.PluginValue
}

func removePlugin(source string, root, plugins *node, owned *ownership, ownContainer bool) string {
	if plugins == nil || owned.Plugin == "" {
		return source
	}
	for _, item := range plugins.children {
		if managedOpenCodePlugin(owned, item) {
			if ownContainer && len(plugins.children) == 1 {
				return removeJSON(source, root, plugins)
			}
			return removeJSON(source, plugins, item)
		}
	}
	return source
}
