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

const openCodeProbeTTL = 60 * time.Second

type openCodeProbeCache struct {
	mu      sync.Mutex
	valid   bool
	at      time.Time
	bin     string
	version string
	modTime time.Time
	size    int64
}

type Manager struct {
	paths         config.Paths
	mu            sync.Mutex
	findOpenCode  func(context.Context) (string, string)
	openCodeProbe func(context.Context) (string, string)
	openCodeRun   func(context.Context, string, string, string, ...string) ([]byte, error)
	userEnv       func(string, func(*string) (*string, error)) (bool, error)
	probeCache    openCodeProbeCache
	probeTTL      time.Duration
}

func NewManager(paths config.Paths) *Manager {
	m := &Manager{
		paths:         paths,
		openCodeProbe: detectOpenCode,
		openCodeRun:   runOpenCodeAccountCommand,
		probeTTL:      openCodeProbeTTL,
	}
	if runtime.GOOS == "windows" {
		m.userEnv = updateUserEnv
	}
	return m
}

func (m *Manager) invalidateOpenCodeCache() {
	m.probeCache.mu.Lock()
	m.probeCache.valid = false
	m.probeCache.mu.Unlock()
}

func (m *Manager) probeOpenCode(ctx context.Context) (string, string) {
	// Tests may override findOpenCode directly; bypass the cache when set.
	if m.findOpenCode != nil {
		return m.findOpenCode(ctx)
	}
	probe := m.openCodeProbe
	if probe == nil {
		probe = detectOpenCode
	}
	ttl := m.probeTTL
	if ttl <= 0 {
		ttl = openCodeProbeTTL
	}
	now := time.Now()
	m.probeCache.mu.Lock()
	if m.probeCache.valid && now.Sub(m.probeCache.at) < ttl {
		bin, ver, mod, sz := m.probeCache.bin, m.probeCache.version, m.probeCache.modTime, m.probeCache.size
		m.probeCache.mu.Unlock()
		if bin == "" {
			return "", ""
		}
		if info, err := os.Stat(bin); err == nil && !info.IsDir() && info.ModTime().Equal(mod) && info.Size() == sz {
			return bin, ver
		}
	} else {
		m.probeCache.mu.Unlock()
	}

	bin, ver := probe(ctx)
	var mod time.Time
	var sz int64
	if bin != "" {
		if info, err := os.Stat(bin); err == nil && !info.IsDir() {
			mod = info.ModTime()
			sz = info.Size()
		}
	}
	m.probeCache.mu.Lock()
	m.probeCache.valid = true
	m.probeCache.at = time.Now()
	m.probeCache.bin = bin
	m.probeCache.version = ver
	m.probeCache.modTime = mod
	m.probeCache.size = sz
	m.probeCache.mu.Unlock()
	return bin, ver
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
		bin, v := m.probeOpenCode(ctx)
		s.Detected, s.Version = bin != "", v
		s.Supported = supportedVersion(v)
		switch {
		case !s.Detected:
			s.Notes = "OpenCode is optional. After installing it, run tamumux opencode install."
		case !s.Supported && s.Version == "":
			s.Limitation = "OpenCode was found, but its version could not be read. Automatic configuration requires OpenCode v2.6 or newer."
		case !s.Supported:
			s.Limitation = fmt.Sprintf("Detected OpenCode %s; automatic configuration requires OpenCode v2.6 or newer.", s.Version)
		}
	case "continue":
		s.Name, s.Supported = "Continue", true
		s.SupportsStreaming, s.SupportsTools = true, true
		s.Notes = "Setup syncs the local bearer key to Continue's private .env file."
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
	if s.ID == "zed" && m.isolatedProfile() {
		s.Notes = "Set TAMUMUX_API_KEY in the Zed environment or enter the local bearer key in Zed's AI settings."
	}
	if s.ID == "continue" {
		_, err := os.Stat(path)
		s.Detected = err == nil
		if !continueYAML(path) {
			s.Notes += " Reload the selected configuration if you're using Continue's legacy JSON format."
		}
	}
	return s, nil
}

func (m *Manager) isolatedProfile() bool {
	return (m.paths.Profile != "" && m.paths.Profile != config.DefaultProfile) || os.Getenv("TAMUMUX_HOME") != ""
}

func (m *Manager) configPath(id, explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	if m.isolatedProfile() {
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
		if dir := os.Getenv("CODEX_HOME"); dir != "" {
			return filepath.Abs(chooseConfig(dir, id))
		}
		return chooseConfig(filepath.Join(root, ".codex"), id), nil
	case "zed":
		return filepath.Abs(chooseConfig(zedConfigDir(runtime.GOOS, root, os.Getenv), id))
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
	if strings.EqualFold(id, "opencode") {
		m.invalidateOpenCodeCache()
	}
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
			"\nexport CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY=1" +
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

var (
	ansiEscape      = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)
	versionTokenRe  = regexp.MustCompile(`v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?(?:[-+][0-9A-Za-z.-]+)?`)
	pureVersionLine = regexp.MustCompile(`^v?[0-9]+\.[0-9]+(?:\.[0-9]+)?(?:[-+][0-9A-Za-z.-]+)?$`)
)

func cleanVersionOutput(raw string) string {
	cleaned := strings.ReplaceAll(raw, "\x00", "")
	cleaned = strings.ReplaceAll(cleaned, "\ufeff", "")
	cleaned = ansiEscape.ReplaceAllString(cleaned, "")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	return cleaned
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func firstVersionTokenInLine(line string) (display string, major, minor, patch int, ok bool) {
	for _, idx := range versionTokenRe.FindAllStringSubmatchIndex(line, -1) {
		start, end := idx[0], idx[1]
		if start > 0 {
			prev := line[start-1]
			if isASCIIAlphaNum(prev) || prev == '.' {
				continue
			}
		}
		if end < len(line) {
			next := line[end]
			if isASCIIAlphaNum(next) {
				continue
			}
			// Reject 4-part dotted numbers such as IPv4 addresses (127.0.0.1).
			if next == '.' && end+1 < len(line) && line[end+1] >= '0' && line[end+1] <= '9' {
				continue
			}
		}
		maj, err1 := strconv.Atoi(line[idx[2]:idx[3]])
		min, err2 := strconv.Atoi(line[idx[4]:idx[5]])
		if err1 != nil || err2 != nil {
			continue
		}
		pat := 0
		if idx[6] >= 0 && idx[7] >= 0 {
			var err3 error
			pat, err3 = strconv.Atoi(line[idx[6]:idx[7]])
			if err3 != nil {
				continue
			}
		}
		return line[start:end], maj, min, pat, true
	}
	return "", 0, 0, 0, false
}

func looksLikeVersionNoise(lowerLine string) bool {
	for _, marker := range []string{"warn", "deprecation", "node ", "node.js", "nodejs", "bun ", "npm "} {
		if strings.Contains(lowerLine, marker) {
			return true
		}
	}
	return false
}

// parseOpenCodeVersion extracts the OpenCode semantic version from raw CLI output,
// handling Windows CRLF, UTF-8 BOM, UTF-16 NUL bytes, ANSI escape codes, prefixes
// (e.g. "opencode v2.6.7", "opencode/2.6.7"), and multi-line wrapper warnings.
func parseOpenCodeVersion(raw string) (display string, major, minor, patch int, ok bool) {
	cleaned := cleanVersionOutput(raw)
	type candidate struct {
		priority            int
		display             string
		major, minor, patch int
	}
	best := candidate{priority: 99}
	for _, line := range strings.Split(cleaned, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		disp, maj, min, pat, found := firstVersionTokenInLine(line)
		if !found {
			continue
		}
		lower := strings.ToLower(line)
		priority := 3
		switch {
		case strings.Contains(lower, "opencode"):
			priority = 1
		case pureVersionLine.MatchString(line):
			priority = 2
		case looksLikeVersionNoise(lower):
			priority = 4
		}
		if priority < best.priority {
			best = candidate{priority: priority, display: disp, major: maj, minor: min, patch: pat}
			if priority == 1 {
				break
			}
		}
	}
	if best.priority == 99 {
		return "", 0, 0, 0, false
	}
	return best.display, best.major, best.minor, best.patch, true
}

func normalizeOpenCodeVersion(raw string) string {
	if display, _, _, _, ok := parseOpenCodeVersion(raw); ok {
		return display
	}
	cleaned := strings.TrimSpace(cleanVersionOutput(raw))
	return strings.TrimSpace(strings.TrimPrefix(cleaned, "opencode "))
}

func supportedVersion(version string) bool {
	_, major, minor, _, ok := parseOpenCodeVersion(version)
	if !ok {
		return false
	}
	return major > 2 || (major == 2 && minor >= 6)
}

func windowsNpmOpenCodeExes(npmDir string) []string {
	return []string{
		filepath.Join(npmDir, "node_modules", "@opencode", "cli", "bin", "opencode.exe"),
		filepath.Join(npmDir, "node_modules", "opencode-ai", "bin", "opencode.exe"),
		filepath.Join(npmDir, "node_modules", "opencode-windows-x64", "bin", "opencode.exe"),
		filepath.Join(npmDir, "node_modules", "opencode-windows-x64-baseline", "bin", "opencode.exe"),
	}
}

func openCodeCandidates(goos, home string, lookPath func(string) (string, error), getenv func(string) string) []string {
	var raw []string
	addLookPath := func(name string) {
		if bin, err := lookPath(name); err == nil && bin != "" {
			if goos == "windows" {
				switch strings.ToLower(filepath.Ext(bin)) {
				case "":
					// Prefer runnable Windows executables/wrappers over extensionless POSIX shims.
					raw = append(raw, bin+".exe", bin+".cmd", bin+".bat")
				case ".cmd", ".bat":
					raw = append(raw, windowsNpmOpenCodeExes(filepath.Dir(bin))...)
				}
			}
			raw = append(raw, bin)
		}
	}
	addLookPath("opencode")
	addLookPath("opencode-cli")

	switch goos {
	case "darwin":
		raw = append(raw, "/opt/homebrew/bin/opencode", "/usr/local/bin/opencode")
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin", "opencode"),
				filepath.Join(home, ".bun", "bin", "opencode"),
				filepath.Join(home, ".opencode", "bin", "opencode"),
				filepath.Join(home, ".npm-global", "bin", "opencode"),
				filepath.Join(home, ".volta", "bin", "opencode"),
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
				filepath.Join(home, ".npm-global", "bin", "opencode"),
				filepath.Join(home, ".volta", "bin", "opencode"),
			)
		} else {
			raw = append(raw, "/usr/local/bin/opencode")
		}
	case "windows":
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".opencode", "bin", "opencode.exe"),
				filepath.Join(home, ".opencode", "bin", "opencode.cmd"),
				filepath.Join(home, ".bun", "bin", "opencode.exe"),
				filepath.Join(home, ".bun", "bin", "opencode.cmd"),
				filepath.Join(home, ".local", "bin", "opencode.exe"),
				filepath.Join(home, ".local", "bin", "opencode.cmd"),
				filepath.Join(home, "scoop", "shims", "opencode.exe"),
				filepath.Join(home, "scoop", "shims", "opencode.cmd"),
				filepath.Join(home, ".cargo", "bin", "opencode.exe"),
			)
		}
		if appData := getenv("APPDATA"); appData != "" {
			npmDir := filepath.Join(appData, "npm")
			raw = append(raw, windowsNpmOpenCodeExes(npmDir)...)
			raw = append(raw,
				filepath.Join(npmDir, "opencode.exe"),
				filepath.Join(npmDir, "opencode.cmd"),
			)
			if matches, err := filepath.Glob(filepath.Join(appData, "rune-opencode.stable", "cli", "*", "opencode-cli.exe")); err == nil {
				raw = append(raw, matches...)
			}
		}
		if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
			raw = append(raw,
				filepath.Join(localAppData, "Microsoft", "WinGet", "Links", "opencode.exe"),
				filepath.Join(localAppData, "pnpm", "opencode.exe"),
				filepath.Join(localAppData, "pnpm", "opencode.cmd"),
				filepath.Join(localAppData, "Volta", "bin", "opencode.exe"),
				filepath.Join(localAppData, "Volta", "bin", "opencode.cmd"),
			)
			if matches, err := filepath.Glob(filepath.Join(localAppData, "rune-opencode.stable", "cli", "*", "opencode-cli.exe")); err == nil {
				raw = append(raw, matches...)
			}
		}
		if programData := getenv("ProgramData"); programData != "" {
			raw = append(raw, filepath.Join(programData, "chocolatey", "bin", "opencode.exe"))
		}
		// Keep Programs\OpenCode last because on Windows it may be the desktop GUI app.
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
		raw, err := probe(bin)
		ver := normalizeOpenCodeVersion(raw)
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
		return err == nil && !info.IsDir()
	}, func(bin string) (string, error) {
		pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		out, err := openCodeCommand(pctx, bin, "--version").CombinedOutput()
		if err != nil {
			return "", err
		}
		return string(out), nil
	})
}

// formatWindowsCmdLine builds a cmd.exe /d /s /c command line with outer quotes
// so both batch script paths and arguments containing spaces are preserved verbatim.
func formatWindowsCmdLine(bin string, args ...string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteWindowsCmdArg(bin, true))
	for _, arg := range args {
		parts = append(parts, quoteWindowsCmdArg(arg, false))
	}
	return `cmd.exe /d /s /c "` + strings.Join(parts, " ") + `"`
}

func quoteWindowsCmdArg(s string, alwaysQuote bool) string {
	needsQuote := alwaysQuote || s == ""
	if !needsQuote {
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case ' ', '\t', '"', '&', '|', '<', '>', '(', ')', '^', '%', '!':
				needsQuote = true
			}
			if needsQuote {
				break
			}
		}
	}
	if !needsQuote {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			slashes++
		case '"':
			for j := 0; j < slashes*2+1; j++ {
				b.WriteByte('\\')
			}
			slashes = 0
			b.WriteByte('"')
		default:
			for j := 0; j < slashes; j++ {
				b.WriteByte('\\')
			}
			slashes = 0
			b.WriteByte(s[i])
		}
	}
	for j := 0; j < slashes*2; j++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}
