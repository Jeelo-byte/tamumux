package accounting

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"
)

const (
	messageOverhead  = 4 // role and delimiter tokens around each message
	replyPriming     = 3 // tokens that prime the assistant reply
	toolCallOverhead = 4
)

// EstimateTokens approximates BPE token counts for text. No provider tokenizer
// is published for TAMU models, so this is a documented heuristic: short words
// cost one token, long words one per 7 letters, digits one per 3, symbols one
// each, and scripts without word spacing one per character. Callers must label
// the result "estimated".
func EstimateTokens(text string) int64 {
	var total, letters, digits, spaces int64
	flush := func() {
		switch {
		case letters > 24: // hashes, base64 and identifiers compress poorly
			total += (letters + 3) / 4
		case letters > 0:
			total += (letters + 6) / 7
		}
		total += (digits + 2) / 3
		if spaces > 1 { // a single space merges into the following word
			total += (spaces + 2) / 4
		}
		letters, digits, spaces = 0, 0, 0
	}
	for _, r := range text {
		switch {
		case r < unicode.MaxASCII && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			if digits > 0 || spaces > 0 {
				flush()
			}
			letters++
		case r >= '0' && r <= '9':
			if letters > 0 || spaces > 0 {
				flush()
			}
			digits++
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if letters > 0 || digits > 0 {
				flush()
			}
			spaces++
			if r == '\n' {
				spaces++
			}
		case r < unicode.MaxASCII:
			flush()
			total++
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai):
			flush()
			total++
		case unicode.IsLetter(r):
			if digits > 0 || spaces > 0 {
				flush()
			}
			letters += 2
		default: // emoji and rare symbols usually split into several byte tokens
			flush()
			total += 2
		}
	}
	flush()
	return total
}

// counter accumulates an estimate and remembers whether anything uncountable
// was present. It never retains the content it walks.
type counter struct {
	tokens  int64
	partial bool
}

func (c *counter) text(s string) { c.tokens += EstimateTokens(s) }

func (c *counter) textField(m map[string]any, key string) {
	switch v := m[key].(type) {
	case nil:
	case string:
		c.text(v)
	default:
		c.json(v)
	}
}

func (c *counter) json(v any) {
	if v == nil {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		c.partial = true
		return
	}
	c.text(string(raw))
}

func decodeObject(raw []byte) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, false
	}
	return obj, true
}

// EstimateChatPayloadTokens estimates input tokens for a /v1/chat/completions
// body: full message history, tool definitions, tool-call arguments and response
// schemas. partial is true when the body holds media or other content that cannot
// be counted locally, making the estimate a lower bound.
func EstimateChatPayloadTokens(rawBody []byte) (tokens int64, partial bool) {
	body, ok := decodeObject(rawBody)
	if !ok {
		return EstimateTokens(string(rawBody)), true
	}
	c := &counter{tokens: replyPriming}
	messages, ok := body["messages"].([]any)
	if !ok {
		c.partial = true
	}
	for _, m := range messages {
		if msg, ok := m.(map[string]any); ok {
			c.message(msg)
		} else {
			c.partial = true
		}
	}
	c.tools(body["tools"])
	c.json(body["functions"])
	c.schema(body["response_format"])
	if p, ok := body["prediction"].(map[string]any); ok {
		c.content(p["content"])
	}
	c.outputModalities(body)
	for _, k := range []string{"audio", "web_search_options", "files"} {
		if body[k] != nil {
			c.partial = true
		}
	}
	return c.tokens, c.partial
}

// EstimateResponsesPayloadTokens is the /v1/responses counterpart. Stored
// upstream context (previous_response_id, conversation, prompt templates, item
// references) is invisible locally and therefore always partial.
func EstimateResponsesPayloadTokens(rawBody []byte) (tokens int64, partial bool) {
	body, ok := decodeObject(rawBody)
	if !ok {
		return EstimateTokens(string(rawBody)), true
	}
	c := &counter{tokens: replyPriming}
	c.textField(body, "instructions")
	switch in := body["input"].(type) {
	case nil:
	case string:
		c.tokens += messageOverhead
		c.text(in)
	case []any:
		for _, it := range in {
			switch item := it.(type) {
			case string:
				c.text(item)
			case map[string]any:
				c.responseItem(item)
			default:
				c.partial = true
			}
		}
	default:
		c.partial = true
	}
	c.tools(body["tools"])
	if t, ok := body["text"].(map[string]any); ok {
		c.schema(t["format"])
	}
	c.outputModalities(body)
	for _, k := range []string{"previous_response_id", "conversation", "prompt"} {
		if v := body[k]; v != nil && v != "" {
			c.partial = true
		}
	}
	return c.tokens, c.partial
}

func (c *counter) message(msg map[string]any) {
	c.tokens += messageOverhead
	c.textField(msg, "name")
	c.textField(msg, "tool_call_id")
	c.textField(msg, "refusal")
	c.textField(msg, "reasoning_content")
	c.content(msg["content"])
	if msg["audio"] != nil {
		c.partial = true
	}
	if fc, ok := msg["function_call"].(map[string]any); ok {
		c.call(fc, "arguments")
	}
	calls, _ := msg["tool_calls"].([]any)
	for _, raw := range calls {
		call, ok := raw.(map[string]any)
		if !ok {
			c.partial = true
			continue
		}
		c.textField(call, "id")
		if fn, ok := call["function"].(map[string]any); ok {
			c.call(fn, "arguments")
		} else if custom, ok := call["custom"].(map[string]any); ok {
			c.call(custom, "input")
		} else {
			c.partial = true
		}
	}
}

func (c *counter) call(fn map[string]any, argKey string) {
	c.tokens += toolCallOverhead
	c.textField(fn, "name")
	c.textField(fn, argKey)
}

// content walks a string or an array of typed parts. Media bytes are never
// tokenised as text; they only mark the estimate partial.
func (c *counter) content(v any) {
	switch t := v.(type) {
	case nil:
	case string:
		c.text(t)
	case []any:
		for _, raw := range t {
			switch part := raw.(type) {
			case string:
				c.text(part)
			case map[string]any:
				c.part(part)
			default:
				c.partial = true
			}
		}
	case map[string]any:
		c.part(t)
	default:
		c.partial = true
	}
}

func (c *counter) part(p map[string]any) {
	kind, _ := p["type"].(string)
	switch kind {
	case "text", "input_text", "output_text", "summary_text", "reasoning_text":
		c.textField(p, "text")
	case "refusal":
		c.textField(p, "refusal")
	default: // image_url, input_image, input_audio, file, video_url, unknown kinds
		c.partial = true
	}
}

func (c *counter) responseItem(item map[string]any) {
	kind, _ := item["type"].(string)
	switch kind {
	case "", "message":
		c.message(item)
	case "function_call":
		c.textField(item, "call_id")
		c.call(item, "arguments")
	case "custom_tool_call":
		c.textField(item, "call_id")
		c.call(item, "input")
	case "function_call_output", "custom_tool_call_output":
		c.tokens += toolCallOverhead
		c.textField(item, "call_id")
		c.content(item["output"])
	case "reasoning":
		c.content(item["summary"])
		c.content(item["content"])
		if item["encrypted_content"] != nil {
			c.partial = true
		}
	case "input_text", "output_text":
		c.part(item)
	default: // item_reference, computer/file/web/code calls, inline media
		c.partial = true
	}
}

// tools counts function and custom definitions. Hosted tools inject content on
// the upstream side that is not visible here.
func (c *counter) tools(v any) {
	list, ok := v.([]any)
	if !ok {
		if v != nil {
			c.partial = true
		}
		return
	}
	for _, raw := range list {
		tool, ok := raw.(map[string]any)
		if !ok {
			c.partial = true
			continue
		}
		c.json(tool)
		if kind, _ := tool["type"].(string); kind != "" && kind != "function" && kind != "custom" {
			c.partial = true
		}
	}
}

func (c *counter) schema(v any) {
	if m, ok := v.(map[string]any); ok && m["type"] != "text" {
		c.json(m)
	}
}

func (c *counter) outputModalities(body map[string]any) {
	list, _ := body["modalities"].([]any)
	for _, m := range list {
		if s, ok := m.(string); !ok || !strings.EqualFold(s, "text") {
			c.partial = true
		}
	}
}
