package mocktamu

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const greeting = "Howdy 🌎"

func (s *Server) stream(w http.ResponseWriter, r *http.Request, events []obj, m modes, chat bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flush := http.NewResponseController(w)
	write := func(b string) bool { _, err := w.Write([]byte(b)); return err == nil && flush.Flush() == nil }
	for i, event := range events {
		if i > 0 && s.opts.ChunkDelay > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(s.opts.ChunkDelay):
			}
		}
		data, _ := json.Marshal(event)
		val := string(data)
		if m["multiline"] {
			val = "{\ndata: " + val[1:]
		}
		line := "data: " + val + "\n\n"
		if !chat {
			line = "event: " + event["type"].(string) + "\n" + line
		}
		if m["fragment"] {
			// Split inside the first JSON key, even with an SSE event prefix.
			split := strings.IndexByte(line, '"') + 3
			if !write(line[:split]) {
				return
			}
			line = line[split:]
		}
		if j := strings.Index(line, "🌎"); j >= 0 && m["split-utf8"] {
			if !write(line[:j+1]) {
				return
			}
			line = line[j+1:]
		}
		if !write(line) {
			return
		}
		if m["drop"] && i == 1 {
			panic(http.ErrAbortHandler)
		}
	}
	if chat {
		write("data: [DONE]\n\n")
	}
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request, f form, id string, m modes) {
	usage := obj{"prompt_tokens": 17, "completion_tokens": 6, "total_tokens": 23, "prompt_tokens_details": obj{"cached_tokens": 3}, "completion_tokens_details": obj{"reasoning_tokens": 2}}
	name := ""
	if len(f.Tools) > 0 && f.ToolChoice != "none" {
		for _, tool := range f.Tools {
			switch tool.Function.Name {
			case "get_weather", "weather", "echo", "get_time", "mock_echo", "tamumux_echo", "test_tool", "tamumux_status", "tamumux_usage":
				name = tool.Function.Name
			}
			if name != "" {
				break
			}
		}
	}
	if m["tools"] && name == "" {
		name = "get_weather"
	}
	for _, msg := range f.Messages {
		if msg.Role == "tool" {
			name = ""
		}
	}
	args := `{"city":"College Station"}`
	switch name {
	case "mock_echo", "tamumux_echo", "echo":
		args = `{"text":"Howdy"}`
	case "tamumux_status", "tamumux_usage":
		args = `{}`
	}
	split := len(args) / 2
	call := func(part int) obj {
		fn := obj{"name": name, "arguments": args}
		c := obj{"id": "call_mock", "type": "function", "function": fn}
		if part == 1 {
			fn["arguments"] = args[:split]
			c["index"] = 0
		}
		if part == 2 {
			c = obj{"index": 0, "function": obj{"arguments": args[split:]}}
		}
		return c
	}
	finish := "stop"
	if name != "" {
		finish = "tool_calls"
	}
	chunk := func(delta obj, reason any) obj {
		choice := obj{"index": 0, "delta": delta, "finish_reason": reason}
		return obj{"id": id, "object": "chat.completion.chunk", "created": 1700000000, "model": f.Model, "choices": []obj{choice}}
	}
	if !f.Stream {
		message := obj{"role": "assistant", "content": greeting}
		if name != "" {
			message["content"] = nil
			message["tool_calls"] = []obj{call(0)}
		}
		result := obj{"id": id, "object": "chat.completion", "created": 1700000000, "model": f.Model, "choices": []obj{{"index": 0, "message": message, "finish_reason": finish}}}
		if !m["no-usage"] {
			result["usage"] = usage
		}
		send(w, 200, result)
		return
	}
	events := []obj{chunk(obj{"role": "assistant"}, nil)}
	if name == "" {
		events = append(events, chunk(obj{"content": "Howdy "}, nil), chunk(obj{"content": "🌎"}, nil))
	} else {
		events = append(events, chunk(obj{"tool_calls": []obj{call(1)}}, nil), chunk(obj{"tool_calls": []obj{call(2)}}, nil))
	}
	events = append(events, chunk(obj{}, finish))
	if !m["no-usage"] {
		last := chunk(nil, nil)
		last["choices"] = []obj{}
		last["usage"] = usage
		events = append(events, last)
	}
	s.stream(w, r, events, m, true)
}

func (s *Server) responses(w http.ResponseWriter, r *http.Request, f form, id string, m modes) {
	content := obj{"type": "output_text", "text": greeting, "annotations": []string{}}
	item := obj{"type": "message", "id": "msg_" + id, "role": "assistant", "status": "completed", "content": []obj{content}}
	response := obj{"id": id, "object": "response", "created_at": 1700000000, "status": "completed", "model": f.Model, "output": []obj{item}}
	if !m["no-usage"] {
		response["usage"] = obj{"input_tokens": 17, "output_tokens": 6, "total_tokens": 23, "input_tokens_details": obj{"cached_tokens": 3}, "output_tokens_details": obj{"reasoning_tokens": 2}}
	}
	if !f.Stream {
		send(w, 200, response)
		return
	}
	events := []obj{
		{"type": "response.created", "response": obj{"id": id, "object": "response", "status": "in_progress", "model": f.Model, "output": []obj{}}},
		{"type": "response.output_item.added", "output_index": 0, "item": obj{"type": "message", "id": "msg_" + id, "role": "assistant", "status": "in_progress", "content": []obj{}}},
		{"type": "response.content_part.added", "item_id": "msg_" + id, "output_index": 0, "content_index": 0, "part": obj{"type": "output_text", "text": "", "annotations": []string{}}},
		{"type": "response.output_text.delta", "item_id": "msg_" + id, "output_index": 0, "content_index": 0, "delta": greeting},
		{"type": "response.output_text.done", "item_id": "msg_" + id, "output_index": 0, "content_index": 0, "text": greeting},
		{"type": "response.content_part.done", "item_id": "msg_" + id, "output_index": 0, "content_index": 0, "part": content},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	}
	for i, event := range events {
		event["sequence_number"] = i
	}
	s.stream(w, r, events, m, false)
}
