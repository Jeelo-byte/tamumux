package integrations

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func describeNewClient(s *api.IntegrationStatus) {
	s.Supported, s.SupportsStreaming, s.SupportsTools = true, true, true
	switch s.ID {
	case "claude-code":
		s.Name, s.Detected = "Claude Code", detectBinary("claude")
		s.Notes = "Set ANTHROPIC_AUTH_TOKEN to the local bearer key before launching Claude Code. Check for conflicting auth settings."
	case "codex":
		s.Name, s.Detected = "Codex CLI", detectBinary("codex")
		s.Notes = "Set TAMUMUX_LOCAL_API_KEY in the Codex environment. Choose a gateway model that supports the Responses API."
	case "zed":
		s.Name, s.Detected = "Zed", detectZed()
		s.Notes = "Set TAMUMUX_API_KEY in the Zed environment or store the local bearer key in Zed's AI settings for the tamumux provider."
	case "aider":
		s.Name, s.Detected = "Aider", detectBinary("aider")
		s.Notes = "Set OPENAI_API_KEY to the local bearer key before launching Aider."
	case "roo-code":
		s.Name = "Roo Code / Kilo Code"
		s.Notes = "Configure the OpenAI Compatible provider with the local base URL and bearer key."
	}
}

func detectBinary(name string) bool {
	home, _ := os.UserHomeDir()
	return detectBinaryIn(name, runtime.GOOS, home, exec.LookPath, os.Getenv, func(path string) bool {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return false
		}
		if runtime.GOOS == "windows" {
			return true
		}
		return info.Mode()&0o111 != 0
	})
}

func binaryCandidates(name, goos, home string, getenv func(string) string) []string {
	var raw []string
	switch goos {
	case "darwin":
		raw = append(raw, filepath.Join("/opt/homebrew/bin", name), filepath.Join("/usr/local/bin", name))
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin", name),
				filepath.Join(home, ".bun", "bin", name),
				filepath.Join(home, ".npm-global", "bin", name),
				filepath.Join(home, ".volta", "bin", name),
				filepath.Join(home, ".cargo", "bin", name),
			)
		}
	case "linux":
		if home != "" {
			raw = append(raw,
				filepath.Join(home, ".local", "bin", name),
				filepath.Join("/usr/local/bin", name),
				filepath.Join(home, ".bun", "bin", name),
				filepath.Join(home, ".npm-global", "bin", name),
				filepath.Join(home, ".volta", "bin", name),
				filepath.Join(home, ".cargo", "bin", name),
			)
		} else {
			raw = append(raw, filepath.Join("/usr/local/bin", name))
		}
	case "windows":
		addWindows := func(dir string) {
			if dir == "" {
				return
			}
			for _, ext := range []string{".exe", ".cmd", ".bat"} {
				raw = append(raw, filepath.Join(dir, name+ext))
			}
		}
		if home != "" {
			addWindows(filepath.Join(home, ".local", "bin"))
			addWindows(filepath.Join(home, ".bun", "bin"))
			addWindows(filepath.Join(home, "scoop", "shims"))
			addWindows(filepath.Join(home, ".cargo", "bin"))
		}
		if appData := getenv("APPDATA"); appData != "" {
			addWindows(filepath.Join(appData, "npm"))
			if name == "aider" {
				if matches, err := filepath.Glob(filepath.Join(appData, "Python", "Python*", "Scripts", "aider.exe")); err == nil {
					raw = append(raw, matches...)
				}
			}
		}
		if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
			addWindows(filepath.Join(localAppData, "Microsoft", "WinGet", "Links"))
			addWindows(filepath.Join(localAppData, "pnpm"))
			addWindows(filepath.Join(localAppData, "Volta", "bin"))
			if name == "aider" {
				if matches, err := filepath.Glob(filepath.Join(localAppData, "Programs", "Python", "Python*", "Scripts", "aider.exe")); err == nil {
					raw = append(raw, matches...)
				}
			}
		}
		if programData := getenv("ProgramData"); programData != "" {
			addWindows(filepath.Join(programData, "chocolatey", "bin"))
		}
	}
	return raw
}

func detectBinaryIn(name, goos, home string, lookPath func(string) (string, error), getenv func(string) string, exists func(string) bool) bool {
	if bin, err := lookPath(name); err == nil && bin != "" {
		return true
	}
	for _, path := range binaryCandidates(name, goos, home, getenv) {
		if exists(path) {
			return true
		}
	}
	return false
}

func zedConfigDir(goos, home string, getenv func(string) string) string {
	if dir := getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "zed")
	}
	if goos == "windows" {
		if appData := getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "Zed")
		}
	}
	return filepath.Join(home, ".config", "zed")
}

func detectZed() bool {
	home, _ := os.UserHomeDir()
	return detectZedIn(runtime.GOOS, home, exec.LookPath, os.Getenv, func(path string) bool {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return false
		}
		if runtime.GOOS == "windows" {
			return true
		}
		return info.Mode()&0o111 != 0
	}, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.IsDir()
	})
}

func detectZedIn(goos, home string, lookPath func(string) (string, error), getenv func(string) string, fileExists, dirExists func(string) bool) bool {
	if detectBinaryIn("zed", goos, home, lookPath, getenv, fileExists) {
		return true
	}
	var dirs []string
	if goos == "darwin" {
		dirs = append(dirs, "/Applications/Zed.app")
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "Applications", "Zed.app"))
		}
	}
	if goos == "windows" {
		if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
			if fileExists(filepath.Join(localAppData, "Programs", "Zed", "Zed.exe")) {
				return true
			}
			dirs = append(dirs,
				filepath.Join(localAppData, "Programs", "Zed"),
				filepath.Join(localAppData, "Zed"),
			)
		}
		if appData := getenv("APPDATA"); appData != "" {
			dirs = append(dirs, filepath.Join(appData, "Zed"))
		}
	}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".config", "zed"))
	}
	if dir := getenv("XDG_CONFIG_HOME"); dir != "" {
		dirs = append(dirs, filepath.Join(dir, "zed"))
	}
	for _, path := range dirs {
		if dirExists(path) {
			return true
		}
	}
	return false
}

// FillModelSelection gives one-click setup and preview the same gateway defaults.
func FillModelSelection(id string, req *ipc.IntegrationActionRequest, models []api.ModelInfo) {
	if req.ModelID != "" || len(req.ModelIDs) != 0 {
		return
	}
	for _, model := range models {
		if model.ID == "" {
			continue
		}
		if id == "codex" {
			if model.SupportsResponses {
				req.ModelID = model.ID
				return
			}
			continue
		}
		if !model.SupportsChat {
			continue
		}
		switch id {
		case "continue", "aider":
			req.ModelID = model.ID
			return
		case "claude-code":
			if strings.Contains(strings.ToLower(model.ID), "claude") {
				req.ModelID = model.ID
				return
			}
			if req.ModelID == "" {
				req.ModelID = model.ID
			}
		case "opencode", "zed":
			req.ModelIDs = addOwned(req.ModelIDs, model.ID)
		}
	}
}

func (m *Manager) zedModels(ctx context.Context, req *ipc.IntegrationActionRequest) {
	if req.ModelID == "" && len(req.ModelIDs) == 0 {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if models, err := ipc.NewClient(m.paths).ListModels(ctx, false); err == nil {
			FillModelSelection("zed", req, models)
		}
	}
}

func keyExport(env string) string {
	return fmt.Sprintf("export %s=\"$(tamumux keys local-copy)\"", env)
}

func newClientSetup(id, path, profile string, customPath bool, port int, model string) string {
	switch id {
	case "claude-code", "codex", "zed", "aider":
	default:
		return ""
	}
	snippet := Snippet(id, port, model)
	if profile != "" && profile != config.DefaultProfile {
		snippet = "export TAMUMUX_PROFILE=" + shellQuote(profile) + "\n" + snippet
	}
	if !customPath && (profile == "" || profile == config.DefaultProfile) && os.Getenv("TAMUMUX_HOME") == "" {
		return snippet
	}
	switch id {
	case "claude-code":
		return snippet + "\nActivate this file with: claude --settings " + shellQuote(path)
	case "codex":
		if filepath.Base(path) == "config.toml" {
			return snippet + "\nActivate this config directory with:\nexport CODEX_HOME=" + shellQuote(filepath.Dir(path))
		}
		return snippet + "\nCodex loads the file named config.toml in CODEX_HOME."
	case "zed":
		if runtime.GOOS == "linux" && filepath.Base(filepath.Dir(path)) == "zed" && filepath.Base(path) == "settings.json" {
			return snippet + "\nActivate this settings directory with:\nXDG_CONFIG_HOME=" + shellQuote(filepath.Dir(filepath.Dir(path))) + " zed"
		}
		return snippet + "\nMerge this provider into the settings Zed loads."
	case "aider":
		return snippet + "\nActivate this file with: aider --config " + shellQuote(path)
	}
	return snippet
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

// Store values only for settings we explicitly manage. Keep prior generated
// values so an install interrupted after writing ownership can be retried.
type managedValue struct {
	Original *string
	Written  []string
}

func planValue(owned map[string]managedValue, key string, current, desired *string, remove bool) (next *string, changed, preserved bool) {
	entry, recorded := owned[key]
	matches := current != nil && slices.Contains(entry.Written, *current)
	if remove {
		if matches {
			return entry.Original, !sameValue(current, entry.Original), false
		}
		return current, false, recorded && !sameValue(current, entry.Original)
	}
	if sameValue(current, desired) {
		return current, false, false
	}
	if !recorded || (!matches && !sameValue(current, entry.Original)) {
		entry = managedValue{Original: current}
	}
	entry.Written = addOwned(entry.Written, *desired)
	owned[key] = entry
	return desired, true, false
}

func sameValue(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func preservedSetting(key string) string {
	return "Preserved customized setting " + key + "."
}

func localBase(value, suffix string) bool {
	port, ok := strings.CutPrefix(value, "http://127.0.0.1:")
	port, validSuffix := strings.CutSuffix(port, suffix)
	number, err := strconv.ParseUint(port, 10, 16)
	return ok && validSuffix && err == nil && number > 0
}
