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

	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

const statusCommand = "---\ndescription: Summarize local TamuMux gateway status and budgets\n---\nSummarize this redacted local gateway status:\n\n!`tamumux status --json`\n"

type fileContents struct {
	data   string
	mode   os.FileMode
	exists bool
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
}

func (p editPlan) changed() bool {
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
	if current.exists {
		backup = p.path + ".tamumux-" + backupSuffix + ".bak"
		if err := backupFile(backup, current.data); err != nil {
			return "", err
		}
	}
	if !p.after.exists {
		return backup, os.Remove(p.path)
	}
	return backup, atomicWrite(p.path, p.after.data, p.after.mode)
}

func backupFile(path, data string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(f, data)
	return errors.Join(writeErr, f.Sync(), f.Close())
}

func atomicWrite(path, data string, mode os.FileMode) error {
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
	PluginContainer      bool
	Command              bool
	Continue             []string
	ContinueEnv          bool
	ContinueEnvContainer bool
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
	return m.change(ctx, id, req, false)
}

func (m *Manager) Remove(ctx context.Context, id string, req ipc.IntegrationActionRequest) (ipc.IntegrationActionResult, error) {
	return m.change(ctx, id, req, true)
}

func (m *Manager) change(ctx context.Context, id string, req ipc.IntegrationActionRequest, remove bool) (ipc.IntegrationActionResult, error) {
	status, err := m.describe(ctx, id, req.ConfigPath)
	result := ipc.IntegrationActionResult{Status: status}
	if err != nil {
		return result, err
	}
	settings, err := config.LoadSettings(m.paths)
	if err != nil {
		return result, err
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
	src, err := readConfigFile(path)
	if err != nil {
		return result, err
	}
	configEdit := editPlan{path: path, before: src, after: src, format: previewJSON}
	var commandEdit editPlan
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
		configEdit.after.data, warnings, err = editOpenCode(src, path, &owned, pluginPath, settings.InferencePort, req.ModelID, remove)
		if err != nil {
			return result, err
		}
		if src.exists || !remove || owned.Command {
			commandEdit, err = planCommand(path, &owned, remove)
		}
	case "continue":
		if continueYAML(path) {
			configEdit.format = previewYAML
		}
		if !remove && req.ModelID == "" && len(owned.Continue) == 0 {
			return result, errors.New("Continue requires --model with an exact model ID from tamumux models list")
		}
		configEdit.after.data, warnings, err = editContinue(src, path, &owned, settings.InferencePort, req.ModelID, remove)
	}
	if err != nil {
		return result, err
	}
	configEdit.after.exists = src.exists || (!remove && configEdit.after.data != "")
	edits := []editPlan{commandEdit, configEdit}
	for _, edit := range edits {
		if edit.changed() {
			result.Changed = true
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
	if !req.DryRun && result.Changed {
		// Persist the ownership intent first so an interrupted install can be resumed.
		if !remove {
			if err := atomicWrite(statePath, canonical(owned)+"\n", 0o600); err != nil {
				return result, err
			}
		}
		stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
		for _, edit := range edits {
			if !edit.changed() {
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
		if remove {
			if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return result, err
			}
		}
	}
	if configEdit.after.exists {
		result.Status.Configured, result.Status.PluginInstalled, result.Status.PluginPath, err =
			inspectConfig(status.ID, configEdit.after.data, path)
	}
	return result, err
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
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "plugins", "opencode-tamumux"))
		contents := filepath.Dir(dir)
		if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" && filepath.Base(contents) == "Contents" {
			candidates = append(candidates, filepath.Join(contents, "PlugIns", "opencode-tamumux"))
		}
	}
	if runtime.GOOS == "linux" {
		candidates = append(candidates, "/usr/share/tamumux/plugins/opencode-tamumux")
	}
	for _, path := range candidates {
		if info, err := os.Stat(filepath.Join(path, "dist", "index.js")); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", errors.New("OpenCode plugin build is missing; install the packaged plugin or set TAMUMUX_PLUGIN_DIR")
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
			value, _ := item.value.(string)
			if strings.EqualFold(filepath.Base(filepath.FromSlash(value)), "opencode-tamumux") {
				return configured, true, value, nil
			}
		}
	}
	return configured, false, "", nil
}
