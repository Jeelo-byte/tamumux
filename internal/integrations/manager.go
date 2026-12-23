// Package integrations manages local IDE configuration and loopback connection tests.
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

const LocalKeyEnv = "TAMUMUX_LOCAL_API_KEY"

var clientIDs = []string{"opencode", "continue", "cline", "generic", "cursor", "claude-code", "codex", "zed", "aider", "roo-code"}

func ClientIDs() []string { return slices.Clone(clientIDs) }

func FileBacked(id string) bool {
	switch id {
	case "opencode", "continue", "claude-code", "codex", "zed", "aider":
		return true
	}
	return false
}

type Manager struct {
	paths        config.Paths
	mu           sync.Mutex
	findOpenCode func(context.Context) (string, string)
}

func NewManager(paths config.Paths) *Manager {
	return &Manager{paths: paths, findOpenCode: detectOpenCode}
}

func (m *Manager) List(ctx context.Context) []api.IntegrationStatus {
	result := make([]api.IntegrationStatus, 0, len(clientIDs))
	for _, id := range clientIDs {
		status, err := m.Status(ctx, id, "")
		if err != nil {
			status.Notes = err.Error()
		}
		result = append(result, status)
	}
	return result
}

func (m *Manager) Status(ctx context.Context, id, configPath string) (api.IntegrationStatus, error) {
	s, err := m.describe(ctx, id, configPath)
	if err != nil || s.ConfigPath == "" {
		return s, err
	}
	src, err := readConfigFile(s.ConfigPath)
	if err != nil || !src.exists {
		return s, err
	}
	s.Configured, s.PluginInstalled, s.PluginPath, err = inspectConfig(s.ID, src.data, s.ConfigPath)
	return s, err
}

func (m *Manager) describe(ctx context.Context, id, configPath string) (api.IntegrationStatus, error) {
	s := api.IntegrationStatus{ID: strings.ToLower(id)}
	switch s.ID {
	case "opencode":
		s.Name = "OpenCode"
		s.SupportsStreaming, s.SupportsTools = true, true
		bin, v := m.findOpenCode(ctx)
		s.Detected, s.Version = bin != "", v
		s.Supported = supportedVersion(v)
		switch {
		case !s.Detected:
			s.Notes = "OpenCode is optional. After installing it, run tamumux opencode install."
		case !s.Supported:
			s.Limitation = "Automatic configuration requires OpenCode v2.6 or newer in the v2 series."
		}
	case "continue":
		s.Name, s.Supported = "Continue", true
		s.SupportsStreaming, s.SupportsTools = true, true
		s.Notes = "Continue YAML resolves the local key from its .env secret sources. Use a private, untracked .env file for IDE setup."
	case "cline":
		s.Name, s.Supported = "Cline", true
		s.SupportsStreaming, s.SupportsTools = true, true
		s.Notes = "Configure the OpenAI Compatible API provider in Cline."
	case "generic":
		s.Name, s.Supported = "OpenAI-compatible client", true
		s.SupportsStreaming, s.SupportsTools = true, true
	case "cursor":
		s.Name = "Cursor"
		s.Limitation = "Cursor's custom-provider requests can go through Cursor's remote proxy. A remote proxy cannot reach this machine's localhost. TamuMux only listens on local loopback."
	case "claude-code", "codex", "zed", "aider", "roo-code":
		describeNewClient(&s)
	default:
		return s, fmt.Errorf("unknown integration %q (choose %s)", id, strings.Join(clientIDs, ", "))
	}
	if !FileBacked(s.ID) {
		return s, nil
	}
	path, err := m.configPath(s.ID, configPath)
	if err != nil {
		return s, err
	}
	s.ConfigPath = path
	if s.ID == "continue" {
		_, err := os.Stat(path)
		s.Detected = err == nil
		if !continueYAML(path) {
			s.Notes = "Continue's legacy JSON loader resolves the local key from its env array and private .env. Reload the selected Continue configuration after changing it."
		}
	}
	return s, nil
}

func (m *Manager) configPath(id, explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	if (m.paths.Profile != "" && m.paths.Profile != config.DefaultProfile) || os.Getenv("TAMUMUX_HOME") != "" {
		if m.paths.RootDir == "" {
			return "", errors.New("an isolated profile requires a root directory")
		}
		return chooseConfig(filepath.Join(m.paths.RootDir, "clients", id), id), nil
	}
	root, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch id {
	case "opencode":
		if path := os.Getenv("OPENCODE_CONFIG"); path != "" {
			return filepath.Abs(path)
		}
		if dir := os.Getenv("OPENCODE_CONFIG_DIR"); dir != "" {
			return filepath.Abs(chooseConfig(dir, id))
		}
		if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
			return filepath.Abs(chooseConfig(filepath.Join(dir, "opencode"), id))
		}
		return chooseConfig(filepath.Join(root, ".config", "opencode"), id), nil
	case "continue":
		return chooseConfig(filepath.Join(root, ".continue"), id), nil
	case "claude-code":
		return chooseConfig(filepath.Join(root, ".claude"), id), nil
	case "codex":
		return chooseConfig(filepath.Join(root, ".codex"), id), nil
	case "zed":
		dir := os.Getenv("XDG_CONFIG_HOME")
		if dir == "" {
			dir = filepath.Join(root, ".config")
		}
		return filepath.Abs(chooseConfig(filepath.Join(dir, "zed"), id))
	default: // aider
		return chooseConfig(root, id), nil
	}
}

func chooseConfig(dir, id string) string {
	names := []string{"opencode.jsonc", "opencode.json"}
	switch id {
	case "continue":
		names = []string{"config.yaml", "config.yml", "config.json"}
	case "claude-code", "zed":
		names = []string{"settings.json"}
	case "codex":
		names = []string{"config.toml"}
	case "aider":
		names = []string{".aider.conf.yml"}
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return path
		}
	}
	return filepath.Join(dir, names[0])
}

type VerifyOptions struct {
	LocalKey      string
	InferencePort int
	ClientTraffic map[string]time.Time
}

func (m *Manager) Verify(ctx context.Context, id string, options ...VerifyOptions) (api.IntegrationStatus, error) {
	return m.verify(ctx, id, "", options...)
}

func (m *Manager) VerifyConfig(ctx context.Context, id, configPath string) (api.IntegrationStatus, error) {
	return m.verify(ctx, id, configPath)
}

func (m *Manager) verify(ctx context.Context, id, configPath string, options ...VerifyOptions) (api.IntegrationStatus, error) {
	status, err := m.Status(ctx, id, configPath)
	if err != nil {
		return status, err
	}
	var opts VerifyOptions
	if len(options) > 0 {
		opts = options[0]
	} else {
		c := ipc.NewClient(m.paths)
		current, err := c.Status(ctx)
		if err != nil {
			return status, err
		}
		opts.LocalKey, err = c.LocalKey(ctx)
		if err != nil {
			return status, err
		}
		opts.InferencePort, opts.ClientTraffic = current.InferencePort, current.ConfirmedClientSeen
	}
	ObserveTraffic(&status, opts.ClientTraffic)
	err = verifyModels(ctx, opts.InferencePort, opts.LocalKey)
	status.SelfTestPassed = err == nil
	return status, err
}

func ObserveTraffic(status *api.IntegrationStatus, traffic map[string]time.Time) {
	for name, observed := range traffic {
		label := strings.ToLower(strings.TrimSpace(name))
		clientMatches := label == status.ID || label == status.ID+"-tamumux"
		switch status.ID {
		case "claude-code":
			clientMatches = clientMatches || label == "claude" || label == "anthropic"
		case "roo-code":
			clientMatches = clientMatches || label == "roo" || label == "kilo-code" || label == "kilo"
		case "generic":
			clientMatches = clientMatches || label == "openai-python" || label == "openai-node" || label == "curl"
		}
		if clientMatches && (status.LastClientTrafficAt == nil || observed.After(*status.LastClientTrafficAt)) {
			status.ClientTrafficSeen = true
			status.LastClientTrafficAt = &observed
		}
	}
}

func verifyModels(ctx context.Context, port int, localKey string) error {
	if port < 1 || port > 65535 || localKey == "" {
		return errors.New("local gateway port or bearer key unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inferenceURL(port)+"/models", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+localKey)
	req.Header.Set("User-Agent", "tamumux-gateway-self-test")
	client := &http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		Timeout:       6 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("gateway self-test: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("gateway self-test returned HTTP %d", res.StatusCode)
	}
	var list struct{ Data []struct{ ID string } }
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&list); err != nil || list.Data == nil {
		return errors.New("gateway self-test expected an OpenAI-compatible model list")
	}
	return nil
}

func inferenceURL(port int) string {
	return loopbackURL(port) + "/v1"
}

func loopbackURL(port int) string {
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func Snippet(id string, port int, model string) string {
	url := inferenceURL(port)
	modelHint := "Select the exact model ID returned by tamumux models list."
	if model != "" {
		modelHint = "Model ID: " + model
	}
	switch id {
	case "cursor":
		return "Cursor sends custom-provider requests through a remote proxy in some modes. That proxy cannot reach 127.0.0.1 on your machine. Use a client that sends requests directly from your machine."
	case "cline":
		return "API Provider: OpenAI Compatible\nBase URL: " + url + "\nAPI Key: local bearer key from tamumux keys local-copy\n" + modelHint
	case "continue":
		return "Provider: openai\nAPI Base: " + url + "\nAPI Key: ${{ secrets." + LocalKeyEnv + " }}\nSet " + LocalKeyEnv + " in Continue's private .env for the IDE.\n" + modelHint
	case "opencode":
		return "Base URL: " + url + "\nSet " + LocalKeyEnv + " for the process that runs the OpenCode server.\nSelect a model under the tamumux provider."
	case "claude-code":
		return "Anthropic base URL: " + loopbackURL(port) + "\n" + keyExport("ANTHROPIC_AUTH_TOKEN") +
			"\nLaunch Claude Code from that shell.\nClear conflicting auth values in Claude Code settings.\n" + modelHint
	case "codex":
		return "Responses API base URL: " + url + "\n" + keyExport(LocalKeyEnv) + "\nLaunch with: codex -c 'model_provider=\"tamumux\"' -m MODEL_ID\n" + modelHint
	case "zed":
		return "OpenAI Compatible API URL: " + url + "\n" + keyExport("TAMUMUX_API_KEY") +
			"\nLaunch Zed from that shell or set the local API key for the tamumux\nprovider in Zed's AI settings.\n" + modelHint
	case "aider":
		return "OpenAI API base: " + url + "\n" + keyExport("OPENAI_API_KEY") + "\nLaunch with: aider --model openai/MODEL_ID\n" + modelHint
	case "roo-code":
		return "API Provider: OpenAI Compatible\nBase URL: " + url + "\nAPI Key: local bearer key from tamumux keys local-copy\nStreaming and tools are supported when the selected model supports them.\n" + modelHint
	default:
		return "OpenAI base URL: " + url + "\nAuthorization: Bearer <local key from tamumux keys local-copy>\nGET " + url + "/models\n" + modelHint
	}
}

var opencodeVersion = regexp.MustCompile(`(?:^|\s)v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][^\s]+)?(?:\s|$)`)

func supportedVersion(version string) bool {
	parts := opencodeVersion.FindStringSubmatch(version)
	if len(parts) == 0 || parts[1] != "2" {
		return false
	}
	minor, err := strconv.Atoi(parts[2])
	return err == nil && minor >= 6
}

func openCodeCandidates(goos, home string, lookPath func(string) (string, error), getenv func(string) string) []string {
	var raw []string
	if bin, err := lookPath("opencode"); err == nil && bin != "" {
		if goos == "windows" && strings.EqualFold(filepath.Ext(bin), ".cmd") {
			npmBinary := filepath.Join(filepath.Dir(bin), "node_modules", "@opencode", "cli", "bin", "opencode.exe")
			raw = append(raw, npmBinary)
		}
		raw = append(raw, bin)
	}
	switch goos {
	case "darwin":
		raw = append(raw, "/opt/homebrew/bin/opencode", "/usr/local/bin/opencode")
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin", "opencode"),
				filepath.Join(home, ".bun", "bin", "opencode"),
				filepath.Join(home, ".opencode", "bin", "opencode"),
			)
			if matches, err := filepath.Glob(filepath.Join(home, "Library", "Application Support", "rune-opencode.stable", "cli", "*", "opencode-cli")); err == nil {
				raw = append(raw, matches...)
			}
		}
	case "linux":
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin", "opencode"),
				"/usr/local/bin/opencode",
				filepath.Join(home, ".bun", "bin", "opencode"),
				filepath.Join(home, ".opencode", "bin", "opencode"),
			)
		} else {
			raw = append(raw, "/usr/local/bin/opencode")
		}
	case "windows":
		if appData := getenv("APPDATA"); appData != "" {
			raw = append(raw,
				filepath.Join(appData, "npm", "node_modules", "@opencode", "cli", "bin", "opencode.exe"),
				filepath.Join(appData, "npm", "opencode.cmd"),
			)
		}
		if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
			raw = append(raw, filepath.Join(localAppData, "Programs", "OpenCode", "opencode.exe"))
		}
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, c := range raw {
		if c == "" {
			continue
		}
		key := c
		if goos == "windows" {
			key = strings.ToLower(c)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

func selectOpenCode(candidates []string, exists func(string) bool, probe func(string) (string, error)) (string, string) {
	firstBin, firstVer := "", ""
	for _, bin := range candidates {
		if !exists(bin) {
			continue
		}
		ver, err := probe(bin)
		ver = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ver), "opencode "))
		if firstBin == "" {
			firstBin, firstVer = bin, ver
		}
		if err == nil && supportedVersion(ver) {
			return bin, ver
		}
	}
	return firstBin, firstVer
}

func detectOpenCode(ctx context.Context) (string, string) {
	home, _ := os.UserHomeDir()
	candidates := openCodeCandidates(runtime.GOOS, home, exec.LookPath, os.Getenv)
	return selectOpenCode(candidates, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular()
	}, func(bin string) (string, error) {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		out, err := openCodeCommand(pctx, bin, "--version").Output()
		if err != nil {
			return "", err
		}
		return string(out), nil
	})
}

func openCodeCommand(ctx context.Context, bin string, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Ext(bin), ".cmd") {
		return exec.CommandContext(ctx, "cmd.exe", append([]string{"/d", "/c", bin}, args...)...)
	}
	return exec.CommandContext(ctx, bin, args...)
}
