package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

const statusCommand = "---\ndescription: Summarize local TamuMux gateway status and budgets\n---\nSummarize this redacted local gateway status:\n\n!`tamumux status --json`\n"

type fileContents struct {
	data   string
	mode   os.FileMode
	exists bool
}

func sameConfigPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func readConfigFile(path string) (fileContents, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileContents{mode: 0o600}, nil
	}
	if err != nil {
		return fileContents{}, err
	}
	if !info.Mode().IsRegular() {
		return fileContents{}, fmt.Errorf("expected a regular file at %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fileContents{}, err
	}
	defer f.Close()
	const maxConfigBytes = 4 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if len(data) > maxConfigBytes {
		return fileContents{}, fmt.Errorf("configuration is larger than 4 MiB: %s", path)
	}
	return fileContents{data: string(data), mode: info.Mode().Perm(), exists: true}, err
}

type editPlan struct {
	path          string
	before, after fileContents
	format        previewFormat
	private       bool
}

func (p editPlan) changed() bool {
	return p.contentChanged() || (runtime.GOOS != "windows" && p.after.exists && p.before.mode != p.after.mode)
}

func (p editPlan) contentChanged() bool {
	return p.before.exists != p.after.exists || p.before.data != p.after.data
}

func (p editPlan) apply(backupSuffix string) (string, error) {
	current, err := readConfigFile(p.path)
	if err != nil {
		return "", err
	}
	if p.before != current {
		return "", fmt.Errorf("configuration changed during the operation: %s", p.path)
	}
	var backup string
	if current.exists && !p.private {
		backup = p.path + ".tamumux-" + backupSuffix + ".bak"
		if err := backupFile(backup, current.data); err != nil {
			return "", err
		}
	}
	if !p.after.exists {
		return backup, os.Remove(p.path)
	}
	return backup, atomicWrite(p.path, p.after.data, p.after.mode, p.private)
}

func backupFile(path, data string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(f, data)
	return errors.Join(writeErr, f.Sync(), f.Close())
}

func atomicWrite(path, data string, mode os.FileMode, private bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tamumux-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if private {
		if err := protectLocalKeyFile(f.Name()); err != nil {
			_ = f.Close()
			return err
		}
	}
	_, writeErr := io.WriteString(f, data)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// ownership records only generated values. Existing or subsequently customized entries
// remain under the user's control.
type ownership struct {
	Provider             []string
	ProviderContainer    bool
	Plugin               string
	PluginValue          string `json:",omitempty"`
	PluginContainer      bool
	Command              bool
	Continue             []string
	ContinueEnv          bool
	ContinueEnvContainer bool
	Settings             map[string]managedValue
	JSONContainers       map[string]bool
	CodexTable           bool
	OpenCodeAuthPath     string
	OpenCodeCredentials  []string `json:",omitempty"`
}

func loadOwnership(path string) (ownership, error) {
	var owned ownership
	file, err := readConfigFile(path)
	if err != nil || !file.exists {
		return owned, err
	}
	err = json.Unmarshal([]byte(file.data), &owned)
	return owned, err
}

func (m *Manager) Install(ctx context.Context, id string, req ipc.IntegrationActionRequest) (ipc.IntegrationActionResult, error) {
	return m.change(ctx, id, req, "", 0, false)
}

// InstallWithLocalKey accepts only the loopback key retrieved by the daemon.
// The IPC request contains configuration options only.
func (m *Manager) InstallWithLocalKey(ctx context.Context, id string, req ipc.IntegrationActionRequest, localKey string, livePort ...int) (res ipc.IntegrationActionResult, err error) {
	if req.DryRun {
		localKey = ""
	}
	var port int
	if len(livePort) > 0 {
		port = livePort[0]
	}
	res, err = m.change(ctx, id, req, localKey, port, false)
	if localKey != "" {
		res.Diff = api.RedactSecrets(res.Diff, localKey)
		res.Message = api.RedactSecrets(res.Message, localKey)
		if err != nil {
			err = errors.New(api.RedactSecrets(err.Error(), localKey))
		}
	}
	return res, err
}

func (m *Manager) Remove(ctx context.Context, id string, req ipc.IntegrationActionRequest) (ipc.IntegrationActionResult, error) {
	return m.change(ctx, id, req, "", 0, true)
}

func (m *Manager) change(ctx context.Context, id string, req ipc.IntegrationActionRequest, localKey string, livePort int, remove bool) (ipc.IntegrationActionResult, error) {
	if strings.EqualFold(id, "opencode") {
		m.invalidateOpenCodeCache()
	}
	status, err := m.describe(ctx, id, req.ConfigPath)
	result := ipc.IntegrationActionResult{Status: status}
	if err != nil {
		return result, err
	}
	settings, err := config.LoadSettings(m.paths)
	if err != nil {
		return result, err
	}
	if livePort > 0 && livePort <= 65535 {
		settings.InferencePort = livePort
	}
	if status.ConfigPath == "" {
		if remove {
			result.Message = "Remove the local connection in " + status.Name + " settings."
		} else {
			result.Message = Snippet(status.ID, settings.InferencePort, req.ModelID)
		}
		return result, nil
	}
	if !remove && status.ID == "opencode" && !status.Supported {
		result.Message = strings.TrimSpace(status.Notes + " " + status.Limitation)
		return result, nil
	}
	if !remove && status.ID == "zed" {
		m.zedModels(ctx, &req)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	path, err := filepath.Abs(status.ConfigPath)
	if err != nil {
		return result, err
	}
	key := path
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	statePath := filepath.Join(m.paths.RootDir, "integrations", fmt.Sprintf("%s-%x.json", status.ID, sha256.Sum256([]byte(key))))
	if !req.DryRun {
		if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
			return result, err
		}
		lock, err := ipc.AcquireInstanceLock(statePath + ".lock")
		if err != nil {
			return result, fmt.Errorf("lock integration config: %w", err)
		}
		defer lock.Release()
	}
	owned, err := loadOwnership(statePath)
	if err != nil {
		return result, fmt.Errorf("load integration ownership: %w", err)
	}
	if owned.Settings == nil {
		owned.Settings = make(map[string]managedValue)
	}
	if owned.JSONContainers == nil {
		owned.JSONContainers = make(map[string]bool)
	}
	initialOwnership := canonical(owned)
	src, err := readConfigFile(path)
	if err != nil {
		return result, err
	}
	configEdit := editPlan{path: path, before: src, after: src, format: previewJSON}
	var edits, openCodeAuthEdits []editPlan
	var warnings []string
	switch status.ID {
	case "opencode":
		pluginPath := owned.Plugin
		if !remove {
			pluginPath, err = findPlugin()
			if err != nil {
				return result, err
			}
		}
		var modelsToAdd []string
		if req.ModelID != "" {
			modelsToAdd = append(modelsToAdd, req.ModelID)
		}
		modelsToAdd = append(modelsToAdd, req.ModelIDs...)
		configEdit.after.data, warnings, err = editOpenCode(src, path, &owned, pluginPath, settings.InferencePort, modelsToAdd, req.Adopt, remove)
		if err != nil {
			return result, err
		}
		if src.exists || !remove || owned.Command {
			commandEdit, planErr := planCommand(path, &owned, remove)
			if planErr != nil {
				return result, planErr
			}
			edits = append(edits, commandEdit)
		}
	case "continue":
		if continueYAML(path) {
			configEdit.format = previewYAML
		}
		if !remove && req.ModelID == "" && len(owned.Continue) == 0 {
			return result, errors.New("Continue requires --model with an exact model ID from tamumux models list")
		}
		configEdit.after.data, warnings, err = editContinue(src, path, &owned, settings.InferencePort, req.ModelID, remove)
	case "claude-code", "zed":
		configEdit.after.data, warnings, err = editClientJSON(status.ID, src, &owned, settings.InferencePort, req, localKey, remove)
	case "codex":
		configEdit.format = previewTOML
		configEdit.after.data, warnings, err = editCodex(src.data, &owned, settings.InferencePort, req.ModelID, localKey, remove)
	case "aider":
		configEdit.format = previewYAML
		configEdit.after.data, warnings, err = editAider(src.data, &owned, settings.InferencePort, req.ModelID, localKey, remove)
	}
	if err != nil {
		return result, err
	}
	switch status.ID {
	case "claude-code", "codex", "aider":
		for key := range owned.Settings {
			if secretSetting(key) {
				configEdit.private, configEdit.after.mode = true, 0o600
				break
			}
		}
		if localKey != "" {
			configEdit.private, configEdit.after.mode = true, 0o600
		}
		if strings.Contains(src.data, "tmx_local_") {
			configEdit.private, configEdit.after.mode = true, 0o600
		}
	case "opencode":
		authEdits, authWarnings, err := m.planOpenCodeAuth(path, &owned, localKey, loopbackURL(settings.InferencePort), remove)
		if err != nil {
			return result, err
		}
		openCodeAuthEdits = authEdits
		warnings = append(warnings, authWarnings...)
	case "continue":
		_, managed := owned.Settings[LocalKeyEnv]
		if localKey != "" || (remove && managed) {
			envEdit, warning, err := planContinueKey(path, &owned, localKey, remove)
			if err != nil {
				return result, err
			}
			edits = append(edits, envEdit)
			if warning != "" {
				warnings = append(warnings, warning)
			}
		}
	}
	configEdit.after.exists = src.exists || (!remove && configEdit.after.data != "")
	if configEdit.after.exists {
		result.Status.Configured, result.Status.PluginInstalled, result.Status.PluginPath, err =
			inspectConfig(status.ID, configEdit.after.data, path)
		if err != nil {
			return result, err
		}
	}
	edits = append(edits, configEdit)
	edits = append(edits, openCodeAuthEdits...)
	var openCodeCredential string
	if status.ID == "opencode" && !m.isolatedProfile() && localKey != "" {
		openCodeCredential = "cred_tamumux_" + valueHash(statePath + "\x00" + localKey)[:32]
		owned.OpenCodeCredentials = addOwned(owned.OpenCodeCredentials, openCodeCredential)
	}
	for _, edit := range edits {
		if edit.changed() {
			result.Changed = true
		}
		if edit.contentChanged() {
			result.Diff += fileDiff(edit)
		}
	}
	result.Message = "Configuration already matches the requested state."
	if result.Changed {
		result.Message = "Configuration updated."
		if req.DryRun {
			result.Message = "Preview of configuration changes."
		}
	}
	if len(warnings) > 0 {
		result.Message += " " + strings.Join(warnings, " ")
	}
	// Persist the ownership intent first so an interrupted install can be resumed.
	if !req.DryRun && !remove {
		if updated := canonical(owned); updated != initialOwnership {
			if err := atomicWrite(statePath, updated+"\n", 0o600, true); err != nil {
				return result, err
			}
		}
	}
	if !req.DryRun {
		if remove && status.ID == "opencode" && !m.isolatedProfile() && src.exists && len(owned.OpenCodeCredentials) > 0 {
			bin, _ := m.probeOpenCode(ctx)
			if bin != "" {
				if err := m.removeOpenCodeAccounts(ctx, bin, path, owned.OpenCodeCredentials, ""); err != nil {
					return result, err
				}
			}
		}
		stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
		for _, edit := range edits {
			if openCodeCredential != "" && edit.path == owned.OpenCodeAuthPath {
				// Initialize or update the native account before writing the legacy
				// store so a fresh database cannot import an unmanaged duplicate.
				if err := m.syncOpenCodeAccount(ctx, path, localKey, openCodeCredential, owned.OpenCodeCredentials); err != nil {
					return result, err
				}
			}
			if !edit.changed() {
				if runtime.GOOS == "windows" && localKey != "" && edit.private && edit.after.exists {
					if err := protectLocalKeyFile(edit.path); err != nil {
						return result, err
					}
				}
				continue
			}
			backup, err := edit.apply(stamp)
			if backup != "" && (result.BackupPath == "" || edit.path == path) {
				result.BackupPath = backup
			}
			if err != nil {
				return result, fmt.Errorf("edit %s: %w", edit.path, err)
			}
		}
	}
	if !req.DryRun {
		envSynced, envChanged, err := m.syncClientEnv(status.ID, statePath, localKey, loopbackURL(settings.InferencePort), remove)
		if err != nil {
			return result, err
		}
		if envChanged && !result.Changed {
			result.Changed = true
			result.Message = strings.Replace(result.Message, "Configuration already matches the requested state.", "Configuration updated.", 1)
		}
		if !remove {
			synced := localKey != "" && status.ID != "zed" || envSynced
			if synced {
				result.Message += " Synced the local bearer key."
				if envSynced {
					result.Message += " Reopen the client to pick up the Windows user environment."
				}
			}
			defaultPath, _ := m.configPath(status.ID, "")
			customPath := req.ConfigPath != "" && !sameConfigPath(path, defaultPath)
			if setup := newClientSetup(status.ID, path, m.paths.Profile, customPath, synced, settings.InferencePort, req.ModelID); setup != "" {
				result.Message += "\n" + setup
			}
		}
	}
	if remove && !req.DryRun {
		if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
	}
	return result, nil
}

func planCommand(configPath string, owned *ownership, remove bool) (editPlan, error) {
	path := filepath.Join(filepath.Dir(configPath), "commands", "tamumux-status.md")
	src, err := readConfigFile(path)
	if err != nil {
		return editPlan{}, err
	}
	p := editPlan{path: path, before: src, after: src, format: previewText}
	if remove {
		if owned.Command && src.data == statusCommand {
			p.after = fileContents{}
		}
	} else if !src.exists {
		p.after = fileContents{data: statusCommand, exists: true, mode: 0o600}
		owned.Command = true
	} else if src.data != statusCommand {
		return editPlan{}, fmt.Errorf("existing command at %s was customized; select a different configuration directory", path)
	}
	return p, nil
}

func findPluginCandidates(exePath, resolvedExePath, goos string) []string {
	var candidates []string
	seenExe := map[string]bool{}
	for _, p := range []string{exePath, resolvedExePath} {
		if p == "" || seenExe[p] {
			continue
		}
		seenExe[p] = true
		dir := filepath.Dir(p)
		candidates = append(candidates, filepath.Join(dir, "plugins", "opencode-tamumux"))
		if goos == "linux" {
			candidates = append(candidates, filepath.Join(dir, "..", "share", "tamumux", "plugins", "opencode-tamumux"))
		}
		if goos == "darwin" {
			contents := filepath.Dir(dir)
			base := filepath.Base(dir)
			if filepath.Base(contents) == "Contents" && (base == "MacOS" || base == "Helpers") {
				candidates = append(candidates, filepath.Join(contents, "PlugIns", "opencode-tamumux"))
			}
		}
	}
	if goos == "darwin" {
		candidates = append(candidates, "/Applications/TamuMux.app/Contents/PlugIns/opencode-tamumux")
	}
	if goos == "linux" {
		if appDir := os.Getenv("APPDIR"); appDir != "" {
			candidates = append(candidates, filepath.Join(appDir, "usr", "share", "tamumux", "plugins", "opencode-tamumux"))
		}
		candidates = append(candidates, "/usr/share/tamumux/plugins/opencode-tamumux")
	}
	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func findPlugin() (string, error) {
	if explicit := os.Getenv("TAMUMUX_PLUGIN_DIR"); explicit != "" {
		path, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path, nil
		}
		return "", fmt.Errorf("plugin directory is unavailable: %s", path)
	}
	var exe, resolved string
	if e, err := os.Executable(); err == nil {
		exe = e
		if r, rerr := filepath.EvalSymlinks(e); rerr == nil {
			resolved = r
		}
	}
	for _, path := range findPluginCandidates(exe, resolved, runtime.GOOS) {
		if info, err := os.Stat(filepath.Join(path, "dist", "index.js")); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", errors.New("OpenCode plugin build is missing; install the packaged plugin or set TAMUMUX_PLUGIN_DIR")
}

func syncOpenCodeServiceEnv(servicePath, localKey string) error {
	if strings.TrimSpace(localKey) == "" {
		return errors.New("local bearer key is empty")
	}
	owned := ownership{Settings: make(map[string]managedValue), JSONContainers: make(map[string]bool)}
	edit, _, err := planOpenCodeKey(servicePath, openCodeServiceKey, localKey, "", &owned, false)
	if err == nil && edit.changed() {
		_, err = edit.apply("")
	}
	return err
}

// ReloadOpenCode refreshes OpenCode after configuration or credential changes.
func (m *Manager) ReloadOpenCode(ctx context.Context, restartService bool) string {
	if m.isolatedProfile() {
		return ""
	}
	bin, _ := m.probeOpenCode(ctx)
	if bin == "" {
		return ""
	}
	run := func(args ...string) error {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return openCodeCommand(rctx, bin, args...).Run()
	}
	if restartService && run("service", "restart") == nil {
		return "Restarted OpenCode service."
	}
	if run("reload") == nil {
		return "Reloaded OpenCode configuration."
	}
	return "Restart OpenCode to pick up the updated config."
}

func fileDiff(p editPlan) string {
	before := previewLines(p.format, p.before.data)
	after := previewLines(p.format, p.after.data)
	from, to := p.path, p.path
	if !p.before.exists {
		from = "/dev/null"
	}
	if !p.after.exists {
		to = "/dev/null"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", redactPreviewTokens(from), redactPreviewTokens(to))
	// Unique unchanged lines delimit separate hunks and keep unrelated settings
	// between edits out of a preview.
	newLines := uniqueLineIndices(after)
	oldLines := uniqueLineIndices(before)
	oldAt, newAt := 0, 0
	for oldIndex, line := range before {
		newIndex, exists := newLines[line.original]
		if !exists || oldLines[line.original] != oldIndex || newIndex < newAt {
			continue
		}
		diffHunk(&b, oldAt, newAt, before[oldAt:oldIndex], after[newAt:newIndex])
		oldAt, newAt = oldIndex+1, newIndex+1
	}
	diffHunk(&b, oldAt, newAt, before[oldAt:], after[newAt:])
	return b.String()
}

func uniqueLineIndices(lines []previewLine) map[string]int {
	indices := make(map[string]int, len(lines))
	for i, line := range lines {
		if _, exists := indices[line.original]; exists {
			indices[line.original] = -1
		} else {
			indices[line.original] = i
		}
	}
	return indices
}

func diffHunk(b *strings.Builder, oldAt, newAt int, before, after []previewLine) {
	for len(before) > 0 && len(after) > 0 && before[0].original == after[0].original {
		oldAt, newAt = oldAt+1, newAt+1
		before, after = before[1:], after[1:]
	}
	for len(before) > 0 && len(after) > 0 && before[len(before)-1].original == after[len(after)-1].original {
		before, after = before[:len(before)-1], after[:len(after)-1]
	}
	if len(before) == 0 && len(after) == 0 {
		return
	}
	fmt.Fprintf(b, "@@ -%d,%d +%d,%d @@\n",
		hunkStart(oldAt, len(before)), len(before), hunkStart(newAt, len(after)), len(after))
	for _, line := range before {
		writeDiffLine(b, "-", line.display)
	}
	for _, line := range after {
		writeDiffLine(b, "+", line.display)
	}
}

func hunkStart(prefix, count int) int {
	if count == 0 {
		return prefix
	}
	return prefix + 1
}

func diffLines(s string) []string {
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func writeDiffLine(b *strings.Builder, prefix, line string) {
	b.WriteString(prefix)
	b.WriteString(redactPreviewLine(line))
	if !strings.HasSuffix(line, "\n") {
		b.WriteString("\n\\ No newline at end of file\n")
	}
}

func addOwned(list []string, value string) []string {
	if !slices.Contains(list, value) {
		return append(list, value)
	}
	return list
}

func inspectConfig(id, source, path string) (bool, bool, string, error) {
	switch id {
	case "claude-code", "zed":
		configured, err := clientJSONConfigured(id, source)
		return configured, false, "", err
	case "codex":
		configured, err := codexConfigured(source)
		return configured, false, "", err
	case "aider":
		configured, err := aiderConfigured(source)
		return configured, false, "", err
	}
	if id == "continue" {
		models, err := continueModels(source, path)
		if err != nil {
			return false, false, "", err
		}
		for _, model := range models {
			if continueName(model, path) == "TamuMux" {
				return true, false, "", nil
			}
		}
		return false, false, "", nil
	}
	root, err := parseObject(source, strings.EqualFold(filepath.Ext(path), ".jsonc"))
	if err != nil {
		return false, false, "", err
	}
	configured := false
	for _, name := range []string{"provider", "providers"} {
		if providers := root.field(name); providers != nil && providers.field("tamumux") != nil {
			configured = true
		}
	}
	if plugins := root.field("plugins"); plugins != nil {
		for _, item := range plugins.children {
			value := openCodePluginPath(item)
			if strings.EqualFold(filepath.Base(filepath.FromSlash(value)), "opencode-tamumux") {
				return configured, true, value, nil
			}
		}
	}
	return configured, false, "", nil
}
