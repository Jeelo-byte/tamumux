package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jeelo-byte/tamumux/internal/api"
)

type tokenDetails struct {
	Cached    int64 `json:"cached_tokens"`
	Reasoning int64 `json:"reasoning_tokens"`
}
type usage struct {
	Prompt            *int64       `json:"prompt_tokens"`
	Completion        *int64       `json:"completion_tokens"`
	PromptDetails     tokenDetails `json:"prompt_tokens_details"`
	CompletionDetails tokenDetails `json:"completion_tokens_details"`
	Input             *int64       `json:"input_tokens"`
	Output            *int64       `json:"output_tokens"`
	InputDetails      tokenDetails `json:"input_tokens_details"`
	OutputDetails     tokenDetails `json:"output_tokens_details"`
	CacheReadInput    int64        `json:"cache_read_input_tokens"`
}
type message struct {
	Content   json.RawMessage
	Refusal   string
	Reasoning string `json:"reasoning_content"`
	Calls     []struct {
		Function struct {
			Name      string
			Arguments json.RawMessage
		}
	} `json:"tool_calls"`
}
type payload struct {
	ID, Type, Status string
	Usage            *usage
	Error            json.RawMessage
	Choices          []struct {
		Message      message
		Delta        message
		FinishReason *string `json:"finish_reason"`
	}
	Output []struct {
		Arguments json.RawMessage
		Name      string
		Content   []struct{ Text, Refusal string }
	}
	Response *payload
	Delta    string
}

// sseObserver is read-only with respect to the forwarded wire bytes. Only
// incomplete event data and numeric counters are retained between reads.
type sseObserver struct {
	responses, done, sawFinish, failed, partial bool
	line, data                                  []byte
	event                                       string
	skipLF, overflow                            bool
	id                                          string
	measured                                    *usage
	runes                                       int64
}

const eventLimit = 2 << 20

func (o *sseObserver) feed(chunk []byte) {
	for _, b := range chunk {
		if o.skipLF {
			o.skipLF = false
			if b == '\n' {
				continue
			}
		}
		if b == '\r' || b == '\n' {
			o.skipLF = b == '\r'
			o.endLine()
			o.line = o.line[:0]
			continue
		}
		if len(o.line)+len(o.data) >= eventLimit {
			o.partial = true
			o.overflow = true
		}
		if !o.overflow || len(o.line) == 0 {
			o.line = append(o.line, b)
		}
	}
}
func (o *sseObserver) endLine() {
	if len(o.line) == 0 {
		if !o.overflow && len(o.data) > 0 {
			o.observe(o.data, o.event)
		}
		o.data = o.data[:0]
		o.event = ""
		o.overflow = false
		return
	}
	if o.overflow {
		return
	}
	field, value, _ := bytes.Cut(o.line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(field) {
	case "event":
		o.event = string(value)
	case "data":
		if len(o.data) > 0 {
			o.data = append(o.data, '\n')
		}
		o.data = append(o.data, value...)
	}
}

func (o *sseObserver) count(ss ...string) {
	for _, s := range ss {
		o.runes += int64(utf8.RuneCountInString(s))
	}
}
func rawContentText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	case '[':
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var b strings.Builder
			for _, p := range parts {
				b.WriteString(p.Text)
			}
			return b.String()
		}
	default:
		return string(trimmed)
	}
	return ""
}

func rawArguments(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
		return ""
	}
	return string(trimmed)
}

func (o *sseObserver) countMessage(m message) {
	o.count(rawContentText(m.Content), m.Refusal, m.Reasoning)
	for _, tool := range m.Calls {
		o.count(tool.Function.Name, rawArguments(tool.Function.Arguments))
	}
}
func (o *sseObserver) observe(b []byte, event string) {
	if bytes.Equal(bytes.TrimSpace(b), []byte("[DONE]")) {
		if !o.responses {
			o.done = true
		}
		return
	}
	var p payload
	if json.Unmarshal(b, &p) != nil {
		o.partial = true
		return
	}
	if p.Type == "" {
		p.Type = event
	}
	if p.Type == "error" || p.Type == "response.failed" || p.Type == "response.incomplete" || hasError(p) {
		o.failed = true
		return
	}
	if o.responses {
		switch p.Type {
		case "response.output_text.delta", "response.function_call_arguments.delta", "response.refusal.delta", "response.reasoning_text.delta":
			o.count(p.Delta)
		case "response.completed":
			if p.Response == nil || hasError(*p.Response) || (p.Response.Status != "" && p.Response.Status != "completed") {
				o.failed = true
				return
			}
			o.done = true
			o.id = p.Response.ID
			o.measured = p.Response.Usage
			// A completed response is cumulative. Do not add it to earlier deltas.
			if o.runes == 0 {
				o.countResponse(*p.Response)
			}
		}
	} else {
		if p.Usage != nil {
			o.measured = p.Usage
		}
		for _, choice := range p.Choices {
			o.countMessage(choice.Delta)
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				o.sawFinish = true
			}
		}
	}
}
func hasError(p payload) bool { return len(p.Error) > 0 && string(p.Error) != "null" }
func (o *sseObserver) countResponse(p payload) {
	for _, item := range p.Output {
		o.count(item.Name, rawArguments(item.Arguments))
		for _, part := range item.Content {
			o.count(part.Text, part.Refusal)
		}
	}
}
func (o *sseObserver) nonStream(body []byte) bool {
	var p payload
	if json.Unmarshal(body, &p) != nil || hasError(p) {
		return false
	}
	if o.responses {
		if p.ID == "" || p.Status == "failed" {
			return false
		}
		o.id = p.ID
		o.countResponse(p)
		if p.Status != "" && p.Status != "completed" {
			o.partial = true
		}
	} else {
		if len(p.Choices) == 0 {
			return false
		}
		for _, choice := range p.Choices {
			o.countMessage(choice.Message)
		}
	}
	o.measured = p.Usage
	o.done = true
	return true
}

func (o *sseObserver) tokens(out *AttemptOutcome, input int64, partial bool) {
	if u := o.measured; u != nil {
		i, j, c, r := u.Prompt, u.Completion, u.PromptDetails.Cached, u.CompletionDetails.Reasoning
		if o.responses {
			i, j, c, r = u.Input, u.Output, u.InputDetails.Cached, u.OutputDetails.Reasoning
		}
		if c == 0 && u.CacheReadInput > 0 {
			c = u.CacheReadInput
		}
		if i != nil && j != nil && *i >= 0 && *j >= 0 && c >= 0 && r >= 0 && c <= *i && r <= *j {
			out.InputTokens, out.OutputTokens, out.CachedTokens, out.ReasoningTokens = *i, *j, c, r
			out.TokenProvenance = api.TokenMeasured
			return
		}
	}
	// In the absence of usage, approximate text (including tool arguments) at
	// four Unicode code points per token. Never persist content for later counting.
	out.InputTokens = input
	out.OutputTokens = (o.runes + 3) / 4
	out.TokenProvenance = api.TokenEstimated
	if partial || o.partial || !o.done || o.failed || o.runes == 0 {
		out.TokenProvenance = api.TokenPartial
	}
}

// relay does synchronous, bounded reads and writes. A stalled client applies
// backpressure directly to the provider. No replay is possible once called.
func (s *Server) relay(ctx context.Context, w http.ResponseWriter, body io.Reader, o *sseObserver) (api.AttemptStatus, bool) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(s.idle))
			_, e := w.Write(buf[:n])
			if e != nil || rc.Flush() != nil {
				return api.AttemptCancelled, true
			}
			_ = rc.SetWriteDeadline(time.Time{})
			o.feed(buf[:n])
		}
		// Both protocols carry an explicit terminator. A provider may
		// leave the connection open for keepalives after generation.
		if o.done && !o.failed && (!o.skipLF || err == io.EOF) {
			return api.AttemptCompleted, false
		}
		if ctx.Err() != nil {
			return api.AttemptCancelled, true
		}
		if err != nil {
			if err == io.EOF && !o.failed && !o.responses && o.sawFinish {
				o.done = true
				return api.AttemptCompleted, false
			}
			if o.failed && err == io.EOF {
				return api.AttemptUncertain, false
			}
			return api.AttemptUncertain, true
		}
	}
}
