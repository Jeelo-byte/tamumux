package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
)

func TestByteTransparentSSE(t *testing.T) {
	for _, tt := range []struct{ name, path, body, marker string }{
		{"chat", chatPath, streaming, "🌎"},
		{"tools", chatPath, `{"model":"mock-commercial","stream":true,"messages":[],"tools":[{"type":"function","function":{"name":"get_weather"}}]}`, `"arguments"`},
		{"responses", responsePath, `{"model":"mock-commercial","stream":true,"input":"hello"}`, `response.completed`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opts := mocktamu.Options{Faults: "fragment,split-utf8,multiline"}
			f := setup(t, opts)
			baseline := mocktamu.NewServer(opts)
			defer baseline.Close()
			if tt.path == responsePath {
				if _, err := f.RefreshModels(t.Context()); err != nil {
					t.Fatal(err)
				}
				// Keep the deterministic IDs in sync with model discovery.
				for range f.mock.Count() {
					r, _ := http.NewRequest("GET", baseline.URL()+"/openai/models", nil)
					r.Header.Set("Authorization", "Bearer mock")
					resp, err := http.DefaultClient.Do(r)
					if err != nil {
						t.Fatal(err)
					}
					resp.Body.Close()
				}
			}
			r, _ := http.NewRequest("POST", baseline.URL()+strings.Replace(tt.path, "/v1", "/openai", 1), strings.NewReader(tt.body))
			r.Header.Set("Authorization", "Bearer mock")
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			expected, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			w := f.do("POST", tt.path, tt.body)
			if !w.Flushed || w.Code != 200 || !bytes.Equal(w.Body.Bytes(), expected) || !strings.Contains(w.Body.String(), tt.marker) {
				t.Fatal(w.Code, w.Body.String())
			}
			if len(f.outcomes) != 1 {
				t.Fatal(f.outcomes)
			}
			got := f.outcomes[0]
			if got.Status != api.AttemptCompleted || got.TokenProvenance != api.TokenMeasured || got.InputTokens != 17 || got.OutputTokens != 6 || got.CachedTokens != 3 || got.ReasoningTokens != 2 || got.CostMicroUSD == nil || *got.CostMicroUSD != 29 {
				t.Fatal(got)
			}
			if tt.path == responsePath && len(f.pins) != 1 {
				t.Fatal("streamed response not pinned")
			}
		})
	}
}
func TestObserverEveryByteAndCumulativeUsage(t *testing.T) {
	stream := ": comment\r\n\r\n" + `data: {"choices":[{"delta":{"content":"🌎"}}]}` + "\r\n\r\n" + `data: {"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"1234"}}]}}]}` + "\r\r" + `data: {"usage":{"prompt_tokens":15,"completion_tokens":3}}` + "\n\n" + `data: {"usage":` + "\r\n" + `data: {"prompt_tokens":15,"completion_tokens":7}}` + "\r\n\r\ndata: [DONE]\r\n\r\n"
	var obs sseObserver
	for _, b := range []byte(stream) {
		obs.feed([]byte{b})
	}
	var out AttemptOutcome
	obs.tokens(&out, 0, false)
	if !obs.done || obs.failed || obs.partial || obs.runes != 5 || out.InputTokens != 15 || out.OutputTokens != 7 {
		t.Fatal(obs, out)
	}
	obs.feed([]byte("data: " + strings.Repeat("x", eventLimit+200) + "\n\ndata: [DONE]\n\n"))
	if !obs.partial || !obs.done || len(obs.data) > eventLimit {
		t.Fatal("event size guard")
	}
}
func TestMissingUsage(t *testing.T) {
	for _, raw := range []string{prompt, streaming, `{"model":"mock-commercial","stream":true,"messages":[],"tools":[{"type":"function","function":{"name":"get_weather"}}]}`} {
		f := setup(t, mocktamu.Options{Faults: "no-usage"})
		if w := f.do("POST", chatPath, raw); w.Code != 200 {
			t.Fatal(w.Code)
		}
		o := f.outcomes[0]
		if o.Status != api.AttemptCompleted || o.TokenProvenance != api.TokenEstimated || o.InputTokens < 1 || o.OutputTokens < 1 {
			t.Fatal(o)
		}
		if strings.Contains(raw, "tools") && o.OutputTokens < 6 {
			t.Fatal("arguments omitted")
		}
	}
}

func startStream(t *testing.T, f *fixture) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", f.listen(t)+chatPath, strings.NewReader(streaming))
	req.Header.Set("Authorization", "Bearer "+local)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatal(resp.Status)
	}
	return resp
}
func settled(t *testing.T, f *fixture) AttemptOutcome {
	t.Helper()
	select {
	case o := <-f.finished:
		return o
	case <-time.After(3 * time.Second):
		t.Fatal("no settlement")
		return AttemptOutcome{}
	}
}

func TestFirstChunkBeforeCompletion(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	gate := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"hi"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-gate:
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	f.accounts[0].BaseURL = upstream.URL
	resp := startStream(t, f)
	defer resp.Body.Close()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(resp.Body, buf); err != nil || string(buf) != "data:" {
		t.Fatal(err, string(buf))
	}
	close(gate)
	rest, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Contains(rest, []byte("[DONE]")) || settled(t, f).Status != api.AttemptCompleted {
		t.Fatal(err)
	}
}
func TestClientDisconnectCancelsUpstream(t *testing.T) {
	f := setup(t, mocktamu.Options{ChunkDelay: 10 * time.Second})
	resp := startStream(t, f)
	resp.Body.Close()
	out := settled(t, f)
	if out.Status != api.AttemptCancelled || out.CostMicroUSD != nil || f.mock.Count() != 1 {
		t.Fatal(out)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline) && f.mock.Cancelled() == 0; {
		time.Sleep(time.Millisecond)
	}
	if f.mock.Cancelled() != 1 {
		t.Fatal("upstream context still live")
	}
}
func TestMidStreamDropNeverReplays(t *testing.T) {
	f := setup(t, mocktamu.Options{Faults: "drop", ChunkDelay: 10 * time.Millisecond})
	f.policy.ExperimentalMultiAccountPool = true
	resp := startStream(t, f)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err == nil || bytes.Contains(b, []byte("[DONE]")) || !bytes.Contains(b, []byte("Howdy")) {
		t.Fatal(err, string(b))
	}
	out := settled(t, f)
	if out.Status != api.AttemptUncertain || out.CostMicroUSD != nil || out.TokenProvenance != api.TokenPartial || f.mock.Count() != 1 {
		t.Fatal(out)
	}
}
func TestStreamIdleTimeout(t *testing.T) {
	f := setup(t, mocktamu.Options{ChunkDelay: 5 * time.Second})
	f.idle = 100 * time.Millisecond
	resp := startStream(t, f)
	defer resp.Body.Close()
	_, err := io.ReadAll(resp.Body)
	if err == nil || settled(t, f).Status != api.AttemptUncertain || f.mock.Count() != 1 {
		t.Fatal(err)
	}
}

func TestResponsesFormAndSessionIsolation(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	raw := `{"model":"mock-commercial","input":[{"role":"user","content":"hello"}],"instructions":"brief","stream":false,"temperature":0.25,"max_output_tokens":128,"top_p":0.5,"tools":[],"tool_choice":"auto","text":{"format":{"type":"text"}},"truncation":"auto","metadata":{"tag":"a"},"store":true,"reasoning":{"effort":"low"}}`
	var posts []string
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			b, _ := io.ReadAll(r.Body)
			posts = append(posts, string(b))
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		f.mock.ServeHTTP(w, r)
	}))
	defer u.Close()
	f.accounts[0].BaseURL = u.URL
	w := f.do("POST", responsePath, raw)
	var p payload
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.ID == "" || len(posts) != 1 || posts[0] != raw {
		t.Fatal(w.Body.String())
	}
	if pin := f.pins[p.ID]; pin != [3]string{"commercial", "a", "mock-commercial"} {
		t.Fatal(pin)
	}
	cont := `{"model":"mock-commercial","input":null,"previous_response_id":"` + p.ID + `"}`
	if w := f.do("POST", responsePath, cont); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	n := f.mock.Count()
	if w := f.do("POST", responsePath, strings.Replace(cont, "mock-commercial", "protected.gpt-4.1", 1)); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if w := f.do("POST", responsePath, strings.Replace(cont, p.ID, "unknown", 1)); w.Code != 400 {
		t.Fatal(w.Code)
	}
	f.invalid["a"] = true
	if w := f.do("POST", responsePath, cont); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if w := f.do("POST", responsePath, `{"model":"mock-chat-only","input":"hello"}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if f.mock.Count() != n {
		t.Fatal("sent mismatched continuation or unsupported model")
	}
}

func TestTerminalEventDoesNotRequireUpstreamClose(t *testing.T) {
	for _, tc := range []struct {
		responses bool
		data      string
	}{
		{false, "data: [DONE]\r\n\r\n"},
		{true, "event: response.completed\ndata: {\"response\":{\"id\":\"resp_1\",\"status\":\"completed\"}}\n\n"},
	} {
		f := setup(t, mocktamu.Options{})
		rd, wr := io.Pipe()
		finished := make(chan api.AttemptStatus, 1)
		w := httptest.NewRecorder()
		go func() {
			defer rd.Close()
			status, _ := f.relay(t.Context(), w, rd, &sseObserver{responses: tc.responses})
			finished <- status
		}()
		for _, b := range []byte(tc.data) {
			if _, err := wr.Write([]byte{b}); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case status := <-finished:
			if status != api.AttemptCompleted || w.Body.String() != tc.data {
				t.Fatal(status, w.Body.String())
			}
		case <-time.After(time.Second):
			wr.Close()
			t.Fatal("waited for EOF after terminal event")
		}
		wr.Close()
	}
}

func TestNonStreamAcceptsArrayContentAndObjectArguments(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	body := `{"id":"chatcmpl_obj","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":[{"type":"text","text":"Checking "}],"tool_calls":[{"id":"c1","type":"function","function":{"name":"get_weather","arguments":{"city":"College Station"}}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer up.Close()
	f.accounts[0].BaseURL = up.URL

	w := f.do("POST", chatPath, prompt)
	if w.Code != 200 {
		t.Fatalf("chat expected 200, got %d %s", w.Code, w.Body.String())
	}
	if len(f.outcomes) != 1 || f.outcomes[0].Status != api.AttemptCompleted {
		t.Fatalf("unexpected outcomes: %+v", f.outcomes)
	}

	w = f.do("POST", anthPath, anthPrompt)
	if w.Code != 200 {
		t.Fatalf("anthropic expected 200, got %d %s", w.Code, w.Body.String())
	}
	var msg struct {
		Content []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			Input map[string]any `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil || len(msg.Content) != 2 || msg.Content[0].Text != "Checking " || msg.Content[1].Input["city"] != "College Station" {
		t.Fatalf("unexpected anthropic translation: %s err=%v", w.Body.String(), err)
	}
}

func TestOpenAIStreamCleanEOFWithFinishReasonCompletes(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	stream := strings.Join([]string{
		`data: {"id":"chatcmpl_eof","choices":[{"index":0,"delta":{"content":"Howdy"}}]}`,
		`data: {"id":"chatcmpl_eof","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`,
		``,
	}, "\n\n")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, stream)
	}))
	defer up.Close()
	f.accounts[0].BaseURL = up.URL

	resp := startStream(t, f)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(data), "Howdy") {
		t.Fatalf("err=%v data=%s", err, string(data))
	}
	out := settled(t, f)
	if out.Status != api.AttemptCompleted || out.TokenProvenance != api.TokenMeasured {
		t.Fatalf("unexpected outcome: %+v", out)
	}
}

func TestUsageParsesCacheReadInputTokensFallback(t *testing.T) {
	var obs sseObserver
	obs.feed([]byte("data: {\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":50,\"cache_read_input_tokens\":800}}\n\ndata: [DONE]\n\n"))
	var out AttemptOutcome
	obs.tokens(&out, 0, false)
	if out.TokenProvenance != api.TokenMeasured || out.InputTokens != 1000 || out.CachedTokens != 800 || out.OutputTokens != 50 {
		t.Fatalf("unexpected parsed usage: %+v", out)
	}
}

func TestChatStreamInjectsIncludeUsageWhenAbsent(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	var seenBodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			seenBodies = append(seenBodies, string(b))
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		f.mock.ServeHTTP(w, r)
	}))
	defer up.Close()
	f.accounts[0].BaseURL = up.URL

	// Stream without stream_options -> gateway injects include_usage:true.
	if w := f.do("POST", chatPath, streaming); w.Code != 200 {
		t.Fatalf("chat stream status=%d body=%s", w.Code, w.Body.String())
	}
	if len(seenBodies) != 1 || !strings.Contains(seenBodies[0], `"stream_options":{"include_usage":true}`) {
		t.Fatalf("expected injected stream_options, got %v", seenBodies)
	}

	// Explicit stream_options:{"include_usage":false} is preserved untouched.
	explicit := `{"model":"mock-commercial","stream":true,"stream_options":{"include_usage":false},"messages":[{"role":"user","content":"hi"}]}`
	if w := f.do("POST", chatPath, explicit); w.Code != 200 {
		t.Fatalf("explicit stream status=%d", w.Code)
	}
	if len(seenBodies) != 2 || seenBodies[1] != explicit {
		t.Fatalf("explicit stream_options modified: %s", seenBodies[1])
	}
}
