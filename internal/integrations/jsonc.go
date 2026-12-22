package integrations

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type node struct {
	start, end, entry, comma int
	kind                     byte
	children                 []*node
	key                      string
	value                    any
}

func (n *node) field(key string) *node {
	for _, child := range n.children {
		if child.key == key {
			return child
		}
	}
	return nil
}

type jsoncParser struct {
	source string
	pos    int
	jsonc  bool
}

func parseObject(source string, jsonc bool) (*node, error) {
	p := jsoncParser{source: source, jsonc: jsonc}
	if strings.HasPrefix(source, "\xef\xbb\xbf") {
		p.pos = 3
	}
	n, err := p.parse(0)
	if err == nil {
		err = p.space()
	}
	if err == nil && (n.kind != '{' || p.pos != len(source)) {
		err = fmt.Errorf("expected one JSON object at byte %d", p.pos)
	}
	return n, err
}

func (p *jsoncParser) peek() byte {
	if p.pos == len(p.source) {
		return 0
	}
	return p.source[p.pos]
}

func (p *jsoncParser) space() error {
	for {
		switch {
		case p.peek() != 0 && strings.ContainsRune(" \t\r\n", rune(p.peek())):
			p.pos++
		case p.jsonc && strings.HasPrefix(p.source[p.pos:], "//"):
			end := strings.IndexByte(p.source[p.pos:], '\n')
			if end < 0 {
				p.pos = len(p.source)
			} else {
				p.pos += end
			}
		case p.jsonc && strings.HasPrefix(p.source[p.pos:], "/*"):
			end := strings.Index(p.source[p.pos+2:], "*/")
			if end < 0 {
				return fmt.Errorf("unterminated comment at byte %d", p.pos)
			}
			p.pos += end + 4
		default:
			return nil
		}
	}
}

func (p *jsoncParser) scalar() (any, error) {
	start := p.pos
	if p.peek() == '"' {
		p.pos++
		for p.pos < len(p.source) {
			ch := p.peek()
			p.pos++
			if ch == '"' {
				break
			}
			if ch == '\\' && p.pos < len(p.source) {
				p.pos++
			}
		}
	} else {
		for p.peek() != 0 && !strings.ContainsRune(",]} \t\r\n/", rune(p.peek())) {
			p.pos++
		}
	}
	dec := json.NewDecoder(strings.NewReader(p.source[start:p.pos]))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil || int(dec.InputOffset()) != p.pos-start {
		return nil, fmt.Errorf("invalid JSON value at byte %d", start)
	}
	return value, nil
}

func (p *jsoncParser) parse(depth int) (*node, error) {
	if depth > 256 {
		return nil, fmt.Errorf("JSON nesting exceeds 256 levels")
	}
	if err := p.space(); err != nil {
		return nil, err
	}
	n := &node{start: p.pos, entry: p.pos, kind: p.peek(), comma: -1}
	if n.kind != '{' && n.kind != '[' {
		value, err := p.scalar()
		n.value, n.end = value, p.pos
		return n, err
	}

	p.pos++
	object := n.kind == '{'
	close := byte(']')
	fields := make(map[string]any)
	items := []any{}
	if object {
		close = '}'
	}
	for {
		if err := p.space(); err != nil {
			return nil, err
		}
		if p.peek() == close {
			break
		}
		entry := p.pos
		key := ""
		if object {
			value, err := p.scalar()
			var ok bool
			key, ok = value.(string)
			if err != nil || !ok {
				return nil, fmt.Errorf("expected a JSON member name at byte %d", entry)
			}
			if _, exists := fields[key]; exists {
				return nil, fmt.Errorf("duplicate JSON member at byte %d", entry)
			}
			if err := p.space(); err != nil {
				return nil, err
			}
			if p.peek() != ':' {
				return nil, fmt.Errorf("expected colon at byte %d", p.pos)
			}
			p.pos++
		}
		child, err := p.parse(depth + 1)
		if err != nil {
			return nil, err
		}
		child.key, child.entry = key, entry
		n.children = append(n.children, child)
		if object {
			fields[key] = child.value
		} else {
			items = append(items, child.value)
		}
		if err := p.space(); err != nil {
			return nil, err
		}
		switch p.peek() {
		case ',':
			child.comma = p.pos
			p.pos++
			if err := p.space(); err != nil {
				return nil, err
			}
			if p.peek() == close && !p.jsonc {
				return nil, fmt.Errorf("trailing comma at byte %d", child.comma)
			}
		case close:
		default:
			return nil, fmt.Errorf("expected comma or closing delimiter at byte %d", p.pos)
		}
	}
	p.pos++
	n.end, n.value = p.pos, items
	if object {
		n.value = fields
	}
	return n, nil
}

func canonical(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err) // Values come from the configuration parsers or generated JSON maps.
	}
	return string(data)
}

func newline(source string) string {
	if strings.Contains(source, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func indentation(source string, at int) string {
	line := source[strings.LastIndexByte(source[:at], '\n')+1 : at]
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

func appendJSON(source string, parent *node, key string, value any) string {
	at := parent.end - 1
	indent := indentation(source, at)
	childIndent := indent + "  "
	prefix := ""
	if count := len(parent.children); count > 0 {
		childIndent = indentation(source, parent.children[0].entry)
		last := parent.children[count-1]
		if last.comma < 0 {
			source = source[:last.end] + "," + source[last.end:]
			at++
		}
	}
	if lineStart := strings.LastIndexByte(source[:at], '\n') + 1; strings.TrimSpace(source[lineStart:at]) == "" {
		at = lineStart
	} else {
		prefix = newline(source)
	}
	raw, _ := json.MarshalIndent(value, "", "  ")
	entry := string(raw)
	if parent.kind == '{' {
		entry = canonical(key) + ": " + entry
	}
	nl := newline(source)
	entry = strings.ReplaceAll(entry, "\n", nl+childIndent)
	suffix := indent
	if at < len(source) && (source[at] == ' ' || source[at] == '\t') {
		suffix = ""
	}
	return source[:at] + prefix + childIndent + entry + nl + suffix + source[at:]
}

func removeJSON(source string, parent, child *node) string {
	index := slices.Index(parent.children, child)
	if child.comma >= 0 {
		source = source[:child.comma] + source[child.comma+1:]
	} else if index > 0 {
		comma := parent.children[index-1].comma
		source = source[:comma] + source[comma+1:]
		child.entry--
		child.end--
	}
	removed := source[child.entry:child.end]
	comments := jsonComments(removed)
	if comments == "" {
		start := strings.LastIndexByte(source[:child.entry], '\n') + 1
		if strings.TrimSpace(source[start:child.entry]) == "" {
			if end := strings.IndexByte(source[child.end:], '\n'); end >= 0 && strings.TrimSpace(source[child.end:child.end+end]) == "" {
				return source[:start] + source[child.end+end+1:]
			}
		}
	}
	return source[:child.entry] + comments + source[child.end:]
}

func jsonComments(source string) string {
	p := jsoncParser{source: source, jsonc: true}
	var out bytes.Buffer
	for p.pos < len(source) {
		start := p.pos
		switch {
		case p.peek() == '"':
			_, _ = p.scalar()
		case strings.HasPrefix(source[p.pos:], "//"):
			end := strings.IndexByte(source[p.pos:], '\n')
			if end < 0 {
				end = len(source) - p.pos
			}
			p.pos += end
			out.WriteString(source[start:p.pos] + newline(source))
		case strings.HasPrefix(source[p.pos:], "/*"):
			p.pos += strings.Index(source[p.pos+2:], "*/") + 4
			out.WriteString(source[start:p.pos] + newline(source))
		default:
			p.pos++
		}
	}
	return out.String()
}
