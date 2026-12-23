package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
)

var (
	errAnthropicRequest = errors.New("invalid anthropic request")
	safeBlockType       = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)
)

type anthropicBadRequestError struct {
	msg string
}

func (e anthropicBadRequestError) Error() string { return e.msg }
func (e anthropicBadRequestError) Unwrap() error { return errAnthropicRequest }

type anthropicRequest struct {
	Model         string
	MaxTokens     *int64          `json:"max_tokens"`
	Messages      json.RawMessage `json:"messages"`
	System        json.RawMessage `json:"system"`
	Stream        bool            `json:"stream"`
	Temperature   json.RawMessage `json:"temperature"`
	TopP          json.RawMessage `json:"top_p"`
	StopSequences json.RawMessage `json:"stop_sequences"`
	Tools         json.RawMessage `json:"tools"`
	ToolChoice    json.RawMessage `json:"tool_choice"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	Source    *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	} `json:"source"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

func anthropicToChat(body []byte) ([]byte, error) {
	return anthropicToChatMode(body, true)
}

func anthropicToChatMode(body []byte, requireMaxTokens bool) ([]byte, error) {
	var req anthropicRequest
	if json.Unmarshal(body, &req) != nil || !validID.MatchString(req.Model) || api.RedactSecrets(req.Model) != req.Model || accounting.ContainsSecret(req.Model) {
		return nil, errAnthropicRequest
	}
	if err := uniqueFields(body); err != nil {
		return nil, err
	}
	if requireMaxTokens && (req.MaxTokens == nil || *req.MaxTokens < 1) {
		return nil, errAnthropicRequest
	}
	if req.MaxTokens != nil && *req.MaxTokens < 1 {
		return nil, errAnthropicRequest
	}
	var messages []anthropicMessage
	if json.Unmarshal(req.Messages, &messages) != nil || len(messages) == 0 {
		return nil, errAnthropicRequest
	}
	out := map[string]any{"model": req.Model, "stream": req.Stream}
	if req.MaxTokens != nil {
		out["max_tokens"] = *req.MaxTokens
	}
	chat := make([]map[string]any, 0, len(messages)+1)
	if sys, err := anthropicSystem(req.System); err != nil {
		return nil, err
	} else if sys != "" {
		chat = append(chat, map[string]any{"role": "system", "content": sys})
	}
	for _, m := range messages {
		converted, err := anthropicTurn(m)
		if err != nil {
			return nil, err
		}
		chat = append(chat, converted...)
	}
	if len(chat) == 0 {
		return nil, errAnthropicRequest
	}
	out["messages"] = chat
	if len(req.Temperature) > 0 && string(req.Temperature) != "null" {
		var v float64
		if json.Unmarshal(req.Temperature, &v) != nil {
			return nil, errAnthropicRequest
		}
		out["temperature"] = v
	}
	if len(req.TopP) > 0 && string(req.TopP) != "null" {
		var v float64
		if json.Unmarshal(req.TopP, &v) != nil {
			return nil, errAnthropicRequest
		}
		out["top_p"] = v
	}
	if len(req.StopSequences) > 0 && string(req.StopSequences) != "null" {
		var stop []string
		if json.Unmarshal(req.StopSequences, &stop) != nil {
			return nil, errAnthropicRequest
		}
		out["stop"] = stop
	}
	if tools, err := anthropicTools(req.Tools); err != nil {
		return nil, err
	} else if tools != nil {
		out["tools"] = tools
	}
	if choice, err := anthropicToolChoice(req.ToolChoice); err != nil {
		return nil, err
	} else if choice != nil {
		out["tool_choice"] = choice
	}
	if req.Stream {
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	return json.Marshal(out)
}

func uniqueFields(body []byte) error {
	d := json.NewDecoder(bytes.NewReader(body))
	if _, err := d.Token(); err != nil {
		return errAnthropicRequest
	}
	seen := map[string]bool{}
	for d.More() {
		field, err := d.Token()
		name, ok := field.(string)
		if err != nil || !ok || seen[name] {
			return errAnthropicRequest
		}
		switch strings.ToLower(name) {
		case "model", "max_tokens", "messages", "system", "stream", "temperature", "top_p", "stop_sequences", "tools", "tool_choice":
			if name != strings.ToLower(name) {
				return errAnthropicRequest
			}
		}
		seen[name] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return errAnthropicRequest
		}
	}
	return nil
}

func anthropicSystem(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", errAnthropicRequest
		}
		return s, nil
	}
	var blocks []anthropicBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return "", errAnthropicRequest
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type != "" && block.Type != "text" {
			continue
		}
		if b.Len() > 0 && block.Text != "" {
			b.WriteByte('\n')
		}
		b.WriteString(block.Text)
	}
	return b.String(), nil
}

func anthropicTurn(m anthropicMessage) ([]map[string]any, error) {
	if m.Role != "user" && m.Role != "assistant" {
		return nil, errAnthropicRequest
	}
	if len(m.Content) == 0 || string(m.Content) == "null" {
		return nil, errAnthropicRequest
	}
	if m.Content[0] == '"' {
		var s string
		if json.Unmarshal(m.Content, &s) != nil {
			return nil, errAnthropicRequest
		}
		return []map[string]any{{"role": m.Role, "content": s}}, nil
	}
	var blocks []anthropicBlock
	if json.Unmarshal(m.Content, &blocks) != nil {
		return nil, errAnthropicRequest
	}
	var out []map[string]any
	var parts []map[string]any
	var text strings.Builder
	plain := true
	flush := func() {
		if len(parts) == 0 && text.Len() == 0 {
			return
		}
		msg := map[string]any{"role": m.Role}
		if plain && len(parts) <= 1 {
			msg["content"] = text.String()
		} else {
			msg["content"] = parts
		}
		out = append(out, msg)
		parts, text, plain = nil, strings.Builder{}, true
	}
	var calls []map[string]any
	for _, block := range blocks {
		switch block.Type {
		case "", "text":
			if block.Text == "" && block.Type == "" {
				continue
			}
			text.WriteString(block.Text)
			parts = append(parts, map[string]any{"type": "text", "text": block.Text})
		case "image":
			part, err := anthropicImage(block)
			if err != nil {
				return nil, err
			}
			plain = false
			parts = append(parts, part)
		case "tool_use":
			if m.Role != "assistant" || block.ID == "" || block.Name == "" || !validID.MatchString(block.Name) {
				return nil, errAnthropicRequest
			}
			flush()
			args := "{}"
			if len(block.Input) > 0 && string(block.Input) != "null" {
				if !json.Valid(block.Input) {
					return nil, errAnthropicRequest
				}
				args = string(block.Input)
			}
			calls = append(calls, map[string]any{"id": block.ID, "type": "function", "function": map[string]any{"name": block.Name, "arguments": args}})
		case "tool_result":
			if m.Role != "user" || block.ToolUseID == "" {
				return nil, errAnthropicRequest
			}
			flush()
			content, err := anthropicToolResult(block.Content)
			if err != nil {
				return nil, err
			}
			out = append(out, map[string]any{"role": "tool", "tool_call_id": block.ToolUseID, "content": content})
		case "thinking", "redacted_thinking":
			if m.Role == "assistant" {
				continue
			}
			return nil, anthropicBadRequestError{msg: "Unsupported content block type for this message role."}
		default:
			msg := "Unsupported content block type."
			if safeBlockType.MatchString(block.Type) {
				msg = fmt.Sprintf("Unsupported content block type %q.", block.Type)
			}
			return nil, anthropicBadRequestError{msg: msg}
		}
	}
	if len(calls) > 0 {
		msg := map[string]any{"role": "assistant", "tool_calls": calls}
		if text.Len() > 0 || (!plain && len(parts) > 0) {
			if plain {
				msg["content"] = text.String()
			} else {
				msg["content"] = parts
			}
		} else {
			msg["content"] = nil
		}
		out = append(out, msg)
		return out, nil
	}
	flush()
	if len(out) == 0 {
		return []map[string]any{{"role": m.Role, "content": ""}}, nil
	}
	return out, nil
}

func anthropicImage(block anthropicBlock) (map[string]any, error) {
	if block.Source == nil {
		return nil, errAnthropicRequest
	}
	url := block.Source.URL
	switch block.Source.Type {
	case "base64", "":
		if block.Source.Data == "" {
			return nil, errAnthropicRequest
		}
		media := block.Source.MediaType
		if media == "" {
			media = "image/png"
		}
		url = "data:" + media + ";base64," + block.Source.Data
	case "url":
		if url == "" {
			return nil, errAnthropicRequest
		}
	default:
		return nil, errAnthropicRequest
	}
	return map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}, nil
}

func anthropicToolResult(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", errAnthropicRequest
		}
		return s, nil
	}
	var blocks []anthropicBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return string(raw), nil
	}
	var b strings.Builder
	for _, block := range blocks {
		switch block.Type {
		case "", "text":
			b.WriteString(block.Text)
		case "image":
			part, err := anthropicImage(block)
			if err != nil {
				return "", err
			}
			encoded, _ := json.Marshal(part)
			b.Write(encoded)
		}
	}
	if b.Len() == 0 {
		return string(raw), nil
	}
	return b.String(), nil
}

func anthropicTools(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var tools []anthropicTool
	if json.Unmarshal(raw, &tools) != nil {
		return nil, errAnthropicRequest
	}
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		if !validID.MatchString(tool.Name) || api.RedactSecrets(tool.Name) != tool.Name {
			return nil, errAnthropicRequest
		}
		params := json.RawMessage(`{"type":"object","properties":{}}`)
		if len(tool.InputSchema) > 0 && string(tool.InputSchema) != "null" {
			if !json.Valid(tool.InputSchema) {
				return nil, errAnthropicRequest
			}
			params = tool.InputSchema
		}
		fn := map[string]any{"name": tool.Name, "parameters": json.RawMessage(params)}
		if tool.Description != "" {
			fn["description"] = tool.Description
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out, nil
}

func anthropicToolChoice(raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, errAnthropicRequest
		}
		switch s {
		case "auto", "none":
			return s, nil
		case "any", "required":
			return "required", nil
		default:
			return nil, errAnthropicRequest
		}
	}
	var obj struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return nil, errAnthropicRequest
	}
	switch obj.Type {
	case "auto":
		return "auto", nil
	case "none":
		return "none", nil
	case "any":
		return "required", nil
	case "tool":
		if !validID.MatchString(obj.Name) {
			return nil, errAnthropicRequest
		}
		return map[string]any{"type": "function", "function": map[string]any{"name": obj.Name}}, nil
	default:
		return nil, errAnthropicRequest
	}
}

func chatToAnthropic(body []byte, model string, out *AttemptOutcome) ([]byte, error) {
	var resp struct {
		ID      string `json:"id"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   json.RawMessage `json:"content"`
				Refusal   string          `json:"refusal"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &resp) != nil || len(resp.Choices) == 0 {
		return nil, errAnthropicRequest
	}
	choice := resp.Choices[0]
	content := []map[string]any{}
	if text := chatText(choice.Message.Content, choice.Message.Refusal); text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	for _, call := range choice.Message.ToolCalls {
		input := map[string]any{}
		if args := rawArguments(call.Function.Arguments); args != "" {
			if json.Unmarshal([]byte(args), &input) != nil {
				input = map[string]any{}
			}
		}
		id := call.ID
		if id == "" {
			id = "toolu_" + call.Function.Name
		}
		content = append(content, map[string]any{"type": "tool_use", "id": id, "name": call.Function.Name, "input": input})
	}
	id := resp.ID
	if id == "" || accounting.ContainsSecret(id) {
		id = "tamumux"
	}
	if !strings.HasPrefix(id, "msg_") {
		id = "msg_" + id
	}
	usage := map[string]any{"input_tokens": int64(0), "output_tokens": int64(0), "cache_read_input_tokens": int64(0)}
	if out != nil {
		usage["input_tokens"] = out.InputTokens
		usage["output_tokens"] = out.OutputTokens
		usage["cache_read_input_tokens"] = out.CachedTokens
	}
	return json.Marshal(map[string]any{
		"id": id, "type": "message", "role": "assistant", "model": model,
		"content": content, "stop_reason": anthropicStop(choice.FinishReason),
		"stop_sequence": nil, "usage": usage,
	})
}

func chatText(raw json.RawMessage, refusal string) string {
	if text := rawContentText(raw); text != "" {
		return text
	}
	return refusal
}

func anthropicStop(reason string) string {
	switch reason {
	case "length":
		return "max_tokens"
	case "tool_calls":
		return "tool_use"
	case "stop_sequence":
		return "stop_sequence"
	default:
		return "end_turn"
	}
}

type sseScan struct {
	line, data       []byte
	event            string
	skipLF, overflow bool
}

func (p *sseScan) feed(chunk []byte, emit func(event string, data []byte) error) error {
	for _, b := range chunk {
		if p.skipLF {
			p.skipLF = false
			if b == '\n' {
				continue
			}
		}
		if b == '\r' || b == '\n' {
			p.skipLF = b == '\r'
			if err := p.endLine(emit); err != nil {
				return err
			}
			p.line = p.line[:0]
			continue
		}
		if len(p.line)+len(p.data) >= eventLimit {
			p.overflow = true
		}
		if !p.overflow || len(p.line) == 0 {
			p.line = append(p.line, b)
		}
	}
	return nil
}

func (p *sseScan) endLine(emit func(event string, data []byte) error) error {
	if len(p.line) == 0 {
		if !p.overflow && len(p.data) > 0 {
			if err := emit(p.event, p.data); err != nil {
				return err
			}
		}
		p.data = p.data[:0]
		p.event = ""
		p.overflow = false
		return nil
	}
	if p.overflow {
		return nil
	}
	field, value, _ := bytes.Cut(p.line, []byte(":"))
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(field) {
	case "event":
		p.event = string(value)
	case "data":
		if len(p.data) > 0 {
			p.data = append(p.data, '\n')
		}
		p.data = append(p.data, value...)
	}
	return nil
}

type pendingToolCall struct {
	id   string
	name string
	args strings.Builder
}

type anthropicRelay struct {
	s             *Server
	w             http.ResponseWriter
	rc            *http.ResponseController
	obs           *sseObserver
	model         string
	estimateIn    int64
	started       bool
	id            string
	index         int
	open          string
	activeTool    int
	hasActiveTool bool
	closedTools   map[int]bool
	pendingTools  map[int]*pendingToolCall
	pendingOrder  []int
	stop          string
	failed        bool
	closed        bool
}

func (a *anthropicRelay) writeEvent(name string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("event: ")
	buf.WriteString(name)
	buf.WriteString("\ndata: ")
	buf.Write(body)
	buf.WriteString("\n\n")
	_ = a.rc.SetWriteDeadline(time.Now().Add(a.s.idle))
	_, err = a.w.Write(buf.Bytes())
	if err == nil {
		err = a.rc.Flush()
	}
	_ = a.rc.SetWriteDeadline(time.Time{})
	return err
}

func (a *anthropicRelay) start(id string) error {
	if a.started {
		return nil
	}
	if id == "" || accounting.ContainsSecret(id) {
		id = "tamumux"
	}
	if !strings.HasPrefix(id, "msg_") {
		id = "msg_" + id
	}
	a.id = id
	a.started = true
	in := a.estimateIn
	if in < 0 {
		in = 0
	}
	return a.writeEvent("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": a.id, "type": "message", "role": "assistant", "content": []any{},
			"model": a.model, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": in, "output_tokens": 0},
		},
	})
}

func (a *anthropicRelay) closeBlock() error {
	if a.open == "" {
		return nil
	}
	if a.open == "tool" && a.hasActiveTool {
		if a.closedTools == nil {
			a.closedTools = map[int]bool{}
		}
		a.closedTools[a.activeTool] = true
		a.hasActiveTool = false
	}
	err := a.writeEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": a.index})
	a.open = ""
	a.index++
	return err
}

func (a *anthropicRelay) ensureText() error {
	if a.open == "text" {
		return nil
	}
	if err := a.closeBlock(); err != nil {
		return err
	}
	a.open = "text"
	return a.writeEvent("content_block_start", map[string]any{
		"type": "content_block_start", "index": a.index,
		"content_block": map[string]any{"type": "text", "text": ""},
	})
}

func (a *anthropicRelay) bufferToolDelta(index int, id, name, args string) {
	if a.pendingTools == nil {
		a.pendingTools = map[int]*pendingToolCall{}
	}
	pt := a.pendingTools[index]
	if pt == nil {
		pt = &pendingToolCall{id: id, name: name}
		a.pendingTools[index] = pt
		a.pendingOrder = append(a.pendingOrder, index)
	} else {
		if pt.id == "" && id != "" {
			pt.id = id
		}
		if pt.name == "" && name != "" {
			pt.name = name
		}
	}
	if args != "" {
		pt.args.WriteString(args)
	}
}

func (a *anthropicRelay) handleToolDelta(index int, id, name, args string) error {
	// If another tool block is already streaming, or this upstream index was
	// previously closed, buffer so we never emit deltas for a closed block.
	if (a.hasActiveTool && a.activeTool != index) || (a.closedTools != nil && a.closedTools[index]) {
		a.bufferToolDelta(index, id, name, args)
		return nil
	}
	if !a.hasActiveTool {
		if err := a.closeBlock(); err != nil {
			return err
		}
		if id == "" {
			id = "toolu_" + name
		}
		a.open = "tool"
		a.activeTool = index
		a.hasActiveTool = true
		if err := a.writeEvent("content_block_start", map[string]any{
			"type": "content_block_start", "index": a.index,
			"content_block": map[string]any{"type": "tool_use", "id": id, "name": name, "input": map[string]any{}},
		}); err != nil {
			return err
		}
	}
	if args != "" {
		return a.writeEvent("content_block_delta", map[string]any{
			"type": "content_block_delta", "index": a.index,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": args},
		})
	}
	return nil
}

func (a *anthropicRelay) flushPendingTools() error {
	if len(a.pendingOrder) == 0 {
		return nil
	}
	for _, idx := range a.pendingOrder {
		pt := a.pendingTools[idx]
		if pt == nil {
			continue
		}
		id := pt.id
		if id == "" {
			id = "toolu_" + pt.name
		}
		if err := a.writeEvent("content_block_start", map[string]any{
			"type": "content_block_start", "index": a.index,
			"content_block": map[string]any{"type": "tool_use", "id": id, "name": pt.name, "input": map[string]any{}},
		}); err != nil {
			return err
		}
		if pt.args.Len() > 0 {
			if err := a.writeEvent("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": a.index,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": pt.args.String()},
			}); err != nil {
				return err
			}
		}
		if err := a.writeEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": a.index}); err != nil {
			return err
		}
		a.index++
	}
	a.pendingTools = nil
	a.pendingOrder = nil
	return nil
}

func (a *anthropicRelay) onEvent(event string, data []byte) error {
	trim := bytes.TrimSpace(data)
	if bytes.Equal(trim, []byte("[DONE]")) {
		return a.finish()
	}
	var chunk struct {
		ID      string `json:"id"`
		Error   json.RawMessage
		Usage   *usage `json:"usage"`
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
			Delta        struct {
				Content   json.RawMessage `json:"content"`
				Refusal   string          `json:"refusal"`
				ToolCalls []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(trim, &chunk) != nil {
		return nil
	}
	if chunk.Error != nil && string(chunk.Error) != "null" && len(chunk.Error) > 0 {
		a.failed = true
		return nil
	}
	if err := a.start(chunk.ID); err != nil {
		return err
	}
	for _, choice := range chunk.Choices {
		if text := chatText(choice.Delta.Content, choice.Delta.Refusal); text != "" {
			if err := a.ensureText(); err != nil {
				return err
			}
			if err := a.writeEvent("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": a.index,
				"delta": map[string]any{"type": "text_delta", "text": text},
			}); err != nil {
				return err
			}
		}
		for _, call := range choice.Delta.ToolCalls {
			if err := a.handleToolDelta(call.Index, call.ID, call.Function.Name, rawArguments(call.Function.Arguments)); err != nil {
				return err
			}
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			a.stop = anthropicStop(*choice.FinishReason)
		}
	}
	return nil
}

func (a *anthropicRelay) finish() error {
	if a.closed {
		return nil
	}
	a.closed = true
	if err := a.start(""); err != nil {
		return err
	}
	if a.open == "" && a.index == 0 && len(a.pendingOrder) == 0 {
		if err := a.ensureText(); err != nil {
			return err
		}
	}
	if err := a.closeBlock(); err != nil {
		return err
	}
	if err := a.flushPendingTools(); err != nil {
		return err
	}
	var measured AttemptOutcome
	a.obs.tokens(&measured, a.estimateIn, false)
	stop := a.stop
	if stop == "" {
		stop = "end_turn"
	}
	if err := a.writeEvent("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": measured.OutputTokens},
	}); err != nil {
		return err
	}
	return a.writeEvent("message_stop", map[string]any{"type": "message_stop"})
}

func (s *Server) relayMessages(ctx context.Context, w http.ResponseWriter, body io.Reader, o *sseObserver, model string, in int64) (api.AttemptStatus, bool) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	relay := &anthropicRelay{s: s, w: w, rc: rc, obs: o, model: model, estimateIn: in}
	scan := &sseScan{}
	buf := make([]byte, 32<<10)
	wrote := false
	for {
		n, err := body.Read(buf)
		if n > 0 {
			o.feed(buf[:n])
			ferr := scan.feed(buf[:n], func(event string, data []byte) error {
				before := relay.started
				e := relay.onEvent(event, data)
				if relay.started || before {
					wrote = true
				}
				return e
			})
			if ferr != nil {
				return api.AttemptCancelled, true
			}
		}
		if o.done && !o.failed && (!o.skipLF || err == io.EOF) {
			if e := relay.finish(); e != nil {
				return api.AttemptCancelled, true
			}
			if relay.failed {
				return api.AttemptUncertain, wrote
			}
			return api.AttemptCompleted, false
		}
		if ctx.Err() != nil {
			return api.AttemptCancelled, true
		}
		if err != nil {
			if err == io.EOF && !o.failed && !relay.failed && !o.responses && o.sawFinish {
				o.done = true
				if e := relay.finish(); e != nil {
					return api.AttemptCancelled, true
				}
				return api.AttemptCompleted, false
			}
			if o.failed && err == io.EOF {
				return api.AttemptUncertain, false
			}
			return api.AttemptUncertain, true
		}
	}
}

func (s *Server) countTokens(w http.ResponseWriter, r *http.Request) {
	raw, err := readLimited(r.Body, maxBody)
	if err != nil {
		anthropicProblem(w, 413, "Request exceeds the input limit or could not be read.")
		return
	}
	chat, err := anthropicToChatMode(raw, false)
	if err != nil {
		msg := "Supply a JSON object with a valid model and request fields."
		var bad anthropicBadRequestError
		if errors.As(err, &bad) {
			msg = bad.msg
		}
		anthropicProblem(w, 400, msg)
		return
	}
	in, _ := s.opts.Accounting.Estimate(chat, false)
	if in < 0 {
		in = 0
	}
	respond(w, 200, map[string]int64{"input_tokens": in})
}
