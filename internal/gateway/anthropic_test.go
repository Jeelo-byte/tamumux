package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/mocktamu"
)

const (
	anthPath   = "/v1/messages"
	anthPrompt = `{"model":"mock-commercial","max_tokens":64,"messages":[{"role":"user","content":"private-prompt-canary"}]}`
	anthStream = `{"model":"mock-commercial","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
	anthTools  = `{"model":"mock-commercial","max_tokens":64,"messages":[{"role":"user","content":"weather?"}],"tools":[{"name":"get_weather","description":"forecast","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}],"tool_choice":{"type":"auto"}}`
)

type anthropicError struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeAnthropicError(t *testing.T, w *httptest.ResponseRecorder) anthropicError {
	t.Helper()
	var e anthropicError
	if json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Type != "error" || e.Error.Type == "" || e.Error.Message == "" {
		t.Fatalf("anthropic error: %s", w.Body.String())
	}
	return e
}

func anthEvents(body string) []struct{ Event, Data string } {
	var out []struct{ Event, Data string }
	var event, data string
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		case line == "":
			if event != "" || data != "" {
				out = append(out, struct{ Event, Data string }{event, data})
			}
			event, data = "", ""
		}
	}
	return out
}

func TestAnthropicAuthAndErrorShape(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	ok := f.do("POST", anthPath, anthPrompt)
	if ok.Code != 200 {
		t.Fatal(ok.Code, ok.Body.String())
	}
	keyOnly := f.do("POST", anthPath, anthPrompt, func(r *http.Request) {
		r.Header.Del("Authorization")
		r.Header.Set("x-api-key", local)
	})
	if keyOnly.Code != 200 {
		t.Fatal(keyOnly.Code, keyOnly.Body.String())
	}
	both := f.do("POST", anthPath, anthPrompt, func(r *http.Request) {
		r.Header.Set("x-api-key", local)
	})
	if both.Code != 200 {
		t.Fatal(both.Code, both.Body.String())
	}
	for _, cfg := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer incorrect") },
		func(r *http.Request) {
			r.Header.Del("Authorization")
			r.Header.Set("x-api-key", "incorrect")
		},
		func(r *http.Request) { r.Header.Set("x-api-key", "other-key") },
		func(r *http.Request) {
			r.Header.Del("Authorization")
			r.Header.Add("x-api-key", local)
			r.Header.Add("x-api-key", local)
		},
	} {
		w := f.do("POST", anthPath, anthPrompt, cfg)
		if w.Code != 401 {
			t.Fatal(w.Code, w.Body.String())
		}
		e := decodeAnthropicError(t, w)
		if e.Error.Type != "authentication_error" {
			t.Fatal(e)
		}
	}
	if f.mock.Count() != 3 {
		t.Fatal("unauthorized request reached upstream", f.mock.Count())
	}
}

func TestAnthropicNonStreamTextToolsAndRoundTrip(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	var posts []string
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			posts = append(posts, string(b))
			r.Body = io.NopCloser(strings.NewReader(string(b)))
		}
		f.mock.ServeHTTP(w, r)
	}))
	defer u.Close()
	f.accounts[0].BaseURL = u.URL

	w := f.do("POST", anthPath, `{"model":"mock-commercial","max_tokens":32,"system":[{"type":"text","text":"brief","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hello","cache_control":{"type":"ephemeral"}}]}],"thinking":{"type":"enabled"}}`)
	var msg struct {
		ID           string `json:"id"`
		Type         string `json:"type"`
		Role         string `json:"role"`
		Model        string `json:"model"`
		StopReason   string `json:"stop_reason"`
		StopSequence any    `json:"stop_sequence"`
		Content      []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			ID    string         `json:"id"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens          int64 `json:"input_tokens"`
			OutputTokens         int64 `json:"output_tokens"`
			CacheReadInputTokens int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &msg) != nil || msg.Type != "message" || msg.Role != "assistant" || msg.Model != "mock-commercial" || !strings.HasPrefix(msg.ID, "msg_") || msg.StopReason != "end_turn" || len(msg.Content) != 1 || msg.Content[0].Type != "text" || !strings.Contains(msg.Content[0].Text, "Howdy") || msg.Usage.InputTokens != 17 || msg.Usage.OutputTokens != 6 || msg.Usage.CacheReadInputTokens != 3 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(posts) != 1 || !strings.Contains(posts[0], `"role":"system"`) || !strings.Contains(posts[0], `"max_tokens":32`) {
		t.Fatal(posts)
	}

	w = f.do("POST", anthPath, anthTools)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &msg) != nil || msg.StopReason != "tool_use" || len(msg.Content) != 1 || msg.Content[0].Type != "tool_use" || msg.Content[0].Name != "get_weather" || msg.Content[0].Input["city"] != "College Station" {
		t.Fatal(w.Body.String())
	}
	if !strings.Contains(posts[1], `"type":"function"`) || !strings.Contains(posts[1], `"parameters"`) {
		t.Fatal(posts[1])
	}

	follow := fmt.Sprintf(`{"model":"mock-commercial","max_tokens":32,"messages":[{"role":"user","content":"weather?"},{"role":"assistant","content":[{"type":"thinking","thinking":"plan"},{"type":"tool_use","id":%q,"name":"get_weather","input":{"city":"College Station"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"sunny"}]}]}`, msg.Content[0].ID, msg.Content[0].ID)
	w = f.do("POST", anthPath, follow)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &msg) != nil || msg.StopReason != "end_turn" || len(msg.Content) != 1 || msg.Content[0].Type != "text" {
		t.Fatal(w.Body.String())
	}
	if !strings.Contains(posts[2], `"role":"tool"`) || !strings.Contains(posts[2], `"tool_call_id"`) {
		t.Fatal(posts[2])
	}
	if len(f.outcomes) != 3 || f.outcomes[2].Status != api.AttemptCompleted || f.outcomes[2].TokenProvenance != api.TokenMeasured {
		t.Fatal(f.outcomes)
	}
}

func TestAnthropicStreamingTextToolsAndLedger(t *testing.T) {
	f := setup(t, mocktamu.Options{})
	w := f.do("POST", anthPath, anthStream)
	if w.Code != 200 || !w.Flushed || !strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	events := anthEvents(w.Body.String())
	want := []string{"message_start", "content_block_start", "content_block_delta", "content_block_delta", "content_block_stop", "message_delta", "message_stop"}
	if len(events) < len(want) {
		t.Fatal(w.Body.String())
	}
	got := make([]string, len(events))
	var text strings.Builder
	for i, ev := range events {
		got[i] = ev.Event
		if ev.Event == "content_block_delta" {
			var d struct {
				Delta struct{ Type, Text string } `json:"delta"`
			}
			if json.Unmarshal([]byte(ev.Data), &d) != nil || d.Delta.Type != "text_delta" {
				t.Fatal(ev)
			}
			text.WriteString(d.Delta.Text)
		}
	}
	for i, name := range want {
		if got[i] != name {
			t.Fatal(got, w.Body.String())
		}
	}
	if !strings.Contains(text.String(), "Howdy") {
		t.Fatal(text.String())
	}
	if len(f.outcomes) != 1 || f.outcomes[0].Status != api.AttemptCompleted || f.outcomes[0].TokenProvenance != api.TokenMeasured || f.outcomes[0].InputTokens != 17 || f.outcomes[0].OutputTokens != 6 || f.outcomes[0].CachedTokens != 3 {
		t.Fatal(f.outcomes)
	}

	f = setup(t, mocktamu.Options{})
	w = f.do("POST", anthPath, `{"model":"mock-commercial","max_tokens":32,"stream":true,"messages":[{"role":"user","content":"weather?"}],"tools":[{"name":"get_weather","input_schema":{"type":"object"}}]}`)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var jsonDelta bool
	var startedTool bool
	for _, ev := range anthEvents(w.Body.String()) {
		if ev.Event == "content_block_start" && strings.Contains(ev.Data, `"tool_use"`) {
			startedTool = true
		}
		if ev.Event == "content_block_delta" && strings.Contains(ev.Data, `"input_json_delta"`) {
			jsonDelta = true
		}
	}
	if !startedTool || !jsonDelta || f.outcomes[0].TokenProvenance != api.TokenMeasured || f.outcomes[0].OutputTokens != 6 {
		t.Fatal(w.Body.String(), f.outcomes)
	}
	hist := f.mock.History()
	if len(hist) == 0 || !hist[len(hist)-1].Stream || !hist[len(hist)-1].Tools {
		t.Fatal(hist)
	}
}

func TestAnthropicUpstreamErrorsAndPrivacy(t *testing.T) {
	f := setup(t, mocktamu.Options{KeyFaults: map[string]string{keyA: "invalid"}})
	w := f.do("POST", anthPath, anthPrompt)
	if w.Code != 200 || !f.invalid["a"] || f.mock.Count() != 2 {
		t.Fatal(w.Code, f.invalid, f.mock.Count(), w.Body.String())
	}

	f = setup(t, mocktamu.Options{KeyFaults: map[string]string{keyA: "rate"}})
	w = f.do("POST", anthPath, anthPrompt)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := decodeAnthropicError(t, w); e.Error.Type != "rate_limit_error" {
		t.Fatal(e)
	}

	f = setup(t, mocktamu.Options{Faults: "policy400"})
	w = f.do("POST", anthPath, anthPrompt)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := decodeAnthropicError(t, w); e.Error.Type != "invalid_request_error" {
		t.Fatal(e)
	}

	f = setup(t, mocktamu.Options{})
	w = f.do("POST", anthPath, `{"model":"mock-commercial"}`)
	if w.Code != 400 || f.mock.Count() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	decodeAnthropicError(t, w)

	f = setup(t, mocktamu.Options{Faults: "validation"})
	w = f.do("POST", anthPath, anthPrompt, func(r *http.Request) {
		r.Header.Set("User-Agent", "claude-code/1.0 "+keyA)
		r.Header.Set("X-Title", local)
	})
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	decodeAnthropicError(t, w)
	if f.ConfirmedClients()["claude-code"].IsZero() {
		t.Fatal(f.ConfirmedClients())
	}
	all := fmt.Sprint(w.Body.String(), w.Header(), f.audit, f.records, f.outcomes, f.ConfirmedClients())
	for _, secret := range []string{local, keyA, "private-prompt-canary", mocktamu.Canary, `"detail":`, `"input":`} {
		if strings.Contains(all, secret) {
			t.Error("sensitive content escaped", secret)
		}
	}

	w = f.do("GET", anthPath, "")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	decodeAnthropicError(t, w)
}
