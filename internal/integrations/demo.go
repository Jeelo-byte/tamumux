package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type DemoResult struct {
	Version            string `json:"version"`
	Streamed           bool   `json:"streamed"`
	ToolRoundTrip      bool   `json:"tool_round_trip"`
	CompletionRequests int32  `json:"completion_requests"`
	PluginLoaded       bool   `json:"plugin_loaded"`
}

// Demo runs OpenCode against a disposable loopback fixture using synthetic data.
func Demo(ctx context.Context) (DemoResult, error) {
	bin, version := detectOpenCode(ctx)
	result := DemoResult{Version: version}
	if !supportedVersion(version) {
		if version == "" {
			return result, errors.New("the mock demo requires OpenCode v2.6 or newer (could not determine installed version)")
		}
		return result, fmt.Errorf("the mock demo requires OpenCode v2.6 or newer (detected %s)", version)
	}
	dir, err := os.MkdirTemp("", "tamumux-opencode-demo-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	fixture := filepath.Join(dir, "fixture.txt")
	const marker = "synthetic tamumux tool fixture"
	if err := os.WriteFile(fixture, []byte(marker+"\n"), 0o600); err != nil {
		return result, err
	}
	addr, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return result, err
	}
	defer addr.Close()
	var completed atomic.Int32
	var toolCallSent, toolRoundTrip, streamed, pluginLoaded atomic.Bool
	const demoKey = "tamumux-demo-synthetic-key"
	const model = "demo-model"
	handler := http.NewServeMux()
	handler.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		pluginLoaded.Store(true)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"ok","service":"tamumux"}`)
	})
	handler.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+demoKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"demo-model","object":"model"}]}`)
	})
	handler.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		if r.Header.Get("Authorization") != "Bearer "+demoKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in struct {
			Model    string
			Stream   bool
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&in); err != nil || !in.Stream || in.Model != model {
			http.Error(w, "expected a streamed demo model request", http.StatusBadRequest)
			return
		}
		request := completed.Add(1)
		if request > 6 {
			http.Error(w, "unexpected extra demo request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		send := func(delta map[string]any, reason any) {
			chunk := map[string]any{"id": "demo-completion", "object": "chat.completion.chunk",
				"created": time.Now().Unix(), "model": model,
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}}
			fmt.Fprintf(w, "data: %s\n\n", canonical(chunk))
			_ = http.NewResponseController(w).Flush()
		}
		for _, message := range in.Messages {
			if message.Role != "tool" || !strings.Contains(string(message.Content), marker) {
				continue
			}
			toolRoundTrip.Store(true)
			send(map[string]any{"role": "assistant", "content": "TamuMux synthetic "}, nil)
			send(map[string]any{"content": "demo complete."}, nil)
			send(map[string]any{}, "stop")
			fmt.Fprint(w, "data: [DONE]\n\n")
			streamed.Store(true)
			return
		}
		for _, tool := range in.Tools {
			if tool.Function.Name != "read" || !toolCallSent.CompareAndSwap(false, true) {
				continue
			}
			send(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"index": 0, "id": "call_demo_read", "type": "function",
				"function": map[string]any{"name": "read", "arguments": canonical(map[string]string{"path": "fixture.txt"})},
			}}}, nil)
			send(map[string]any{}, "tool_calls")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		send(map[string]any{"role": "assistant", "content": "TamuMux synthetic fixture"}, "stop")
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(addr) }()
	defer server.Close()

	configDir := filepath.Join(dir, "config", "opencode")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return result, err
	}
	cfg := map[string]any{
		"provider": map[string]any{"tamumux": openCodeProvider(addr.Addr().(*net.TCPAddr).Port, map[string]any{
			model: map[string]any{"name": "TamuMux Demo", "tool_call": true},
		})},
		"permissions": []map[string]string{
			{"action": "*", "resource": "*", "effect": "deny"},
			{"action": "read", "resource": "*fixture.txt", "effect": "allow"},
		},
	}
	expectPlugin := false
	if plugin, err := findPlugin(); err == nil {
		cfg["plugins"] = []string{filepath.ToSlash(plugin)}
		expectPlugin = true
	}
	path := filepath.Join(configDir, "opencode.json")
	if err := os.WriteFile(path, []byte(canonical(cfg)), 0o600); err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	cmd := openCodeCommand(ctx, bin, "run", "--standalone", "--format", "json", "--model", "tamumux/"+model,
		"Read the synthetic fixture.txt and summarize it.")
	cmd.Dir = dir
	cmd.Env = append(isolatedOpenCodeEnv(dir, configDir, path, demoKey),
		"TAMUMUX_GATEWAY_ORIGIN=http://"+addr.Addr().String())
	out, err := cmd.CombinedOutput()
	result.CompletionRequests = completed.Load()
	result.Streamed = streamed.Load() && bytes.Contains(out, []byte("demo complete."))
	result.ToolRoundTrip = toolRoundTrip.Load()
	result.PluginLoaded = pluginLoaded.Load()
	if err != nil || !result.Streamed || !result.ToolRoundTrip || (expectPlugin && !result.PluginLoaded) {
		return result, fmt.Errorf("OpenCode mock demo did not complete (requests: %d, process: %v): %s",
			result.CompletionRequests, err, demoDiagnostic(out, dir, demoKey))
	}
	return result, nil
}

func isolatedOpenCodeEnv(dir, configDir, path, key string) []string {
	env := []string{}
	for _, name := range []string{"PATH", "SystemRoot", "ComSpec", "PATHEXT", "WINDIR", "LANG", "TERM"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return append(env,
		"HOME="+dir, "USERPROFILE="+dir, "APPDATA="+dir, "LOCALAPPDATA="+dir,
		"XDG_CONFIG_HOME="+filepath.Dir(configDir), "XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_CACHE_HOME="+filepath.Join(dir, "cache"), "XDG_STATE_HOME="+filepath.Join(dir, "state"),
		"OPENCODE_CONFIG="+path, "OPENCODE_CONFIG_DIR="+configDir,
		"OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1",
		"OPENCODE_DISABLE_LSP=1", "OPENCODE_DISABLE_EXTERNAL_SKILLS=1",
		LocalKeyEnv+"="+key,
	)
}

func demoDiagnostic(out []byte, dir, key string) string {
	s := strings.ReplaceAll(string(out), key, "[redacted]")
	s = strings.ReplaceAll(s, dir, "<demo>")
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, `"type":"tool_use"`) {
			return strings.TrimSpace(line)
		}
	}
	if len(s) > 1800 {
		s = s[len(s)-1800:]
	}
	return strings.TrimSpace(s)
}
