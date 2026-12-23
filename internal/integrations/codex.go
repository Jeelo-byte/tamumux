package integrations

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

var codexProvider = []string{"model_providers", "tamumux"}

type tomlStatement struct {
	path, table          []string
	start, end           int
	valueStart, valueEnd int
	header, array        bool
}

type tomlDocument struct {
	source     string
	statements []tomlStatement
	rootEnd    int
}

func codexFields(port int) []struct{ key, value string } {
	return []struct{ key, value string }{
		{"name", "TamuMux"},
		{"base_url", inferenceURL(port)},
		{"wire_api", "responses"},
	}
}

func editCodex(source string, owned *ownership, port int, model, localKey string, remove bool) (string, []string, error) {
	doc, err := parseTOML(source)
	if err != nil {
		return "", nil, err
	}
	var warnings []string
	providerErr := doc.checkCodexProvider()
	if providerErr != nil && !remove {
		return "", nil, providerErr
	}
	edit := func(path []string, value *string) error {
		var warning string
		source, warning, err = doc.editValue(path, value, owned, remove)
		if err != nil {
			return err
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
		doc, err = parseTOML(source)
		return err
	}
	if providerErr == nil {
		for _, field := range codexFields(port) {
			if err := edit(append(slices.Clone(codexProvider), field.key), &field.value); err != nil {
				return "", nil, err
			}
		}
		env := append(slices.Clone(codexProvider), "env_key")
		bearer := append(slices.Clone(codexProvider), "experimental_bearer_token")
		switch {
		case remove || localKey != "":
			if err := edit(env, nil); err != nil {
				return "", nil, err
			}
			if err := edit(bearer, &localKey); err != nil {
				return "", nil, err
			}
		default:
			// A repair with key sync disabled can keep a bearer already configured.
			key, exists := doc.value(bearer)
			if strings.TrimSpace(key) == "" {
				if exists {
					if err := edit(bearer, nil); err != nil {
						return "", nil, err
					}
				}
				envName := LocalKeyEnv
				if err := edit(env, &envName); err != nil {
					return "", nil, err
				}
			} else if _, hasEnv := doc.value(env); hasEnv {
				if err := edit(env, nil); err != nil {
					return "", nil, err
				}
			}
		}
	} else {
		warnings = append(warnings, preservedSetting("model_providers"))
	}
	if remove || model != "" {
		// Preserve the model if the user has switched providers since setup.
		provider, present := doc.value([]string{"model_provider"})
		if !remove || !present || provider == "tamumux" {
			if err := edit([]string{"model"}, &model); err != nil {
				return "", nil, err
			}
		}
		providerName := "tamumux"
		if err := edit([]string{"model_provider"}, &providerName); err != nil {
			return "", nil, err
		}
	}
	if remove && owned.CodexTable {
		source = doc.removeEmptyProvider()
	}
	return source, warnings, nil
}

func codexConfigured(source string) (bool, error) {
	doc, err := parseTOML(source)
	if err != nil {
		return false, err
	}
	base, _ := doc.value([]string{"model_providers", "tamumux", "base_url"})
	wire, _ := doc.value([]string{"model_providers", "tamumux", "wire_api"})
	env, _ := doc.value([]string{"model_providers", "tamumux", "env_key"})
	bearer, _ := doc.value([]string{"model_providers", "tamumux", "experimental_bearer_token"})
	return localBase(base, "/v1") && wire == "responses" && (env == LocalKeyEnv || strings.TrimSpace(bearer) != ""), nil
}

func (d tomlDocument) checkCodexProvider() error {
	for _, s := range d.statements {
		if len(s.path) > len(codexProvider) || !slices.Equal(s.path, codexProvider[:len(s.path)]) {
			continue
		}
		if !s.header || s.array {
			return errors.New("Codex model_providers uses an inline value or array table. Use standard TOML provider keys for TamuMux setup")
		}
	}
	return nil
}

func (d tomlDocument) value(path []string) (string, bool) {
	for _, s := range d.statements {
		if !s.header && slices.Equal(s.path, path) {
			v, _ := tomlString(d.source[s.valueStart:s.valueEnd])
			return v, true
		}
	}
	return "", false
}

func (d tomlDocument) editValue(path []string, value *string, owned *ownership, remove bool) (string, string, error) {
	key := strings.Join(path, ".")
	var target *tomlStatement
	for i := range d.statements {
		s := &d.statements[i]
		if !slices.Equal(s.path, path) {
			if len(s.path) > len(path) && slices.Equal(s.path[:len(path)], path) {
				return "", "", errors.New("conflicting Codex TOML setting " + key)
			}
			continue
		}
		if s.header || target != nil {
			return "", "", errors.New("conflicting Codex TOML setting " + key)
		}
		target = s
	}
	var current *string
	if target != nil {
		raw := d.source[target.valueStart:target.valueEnd]
		current = &raw
		decoded, ok := tomlString(raw)
		switch {
		case !ok && remove:
			return d.source, preservedSetting(key), nil
		case !ok:
			return "", "", errors.New("Codex setting " + key + " must be a single-line string")
		case !remove && value != nil && decoded == *value:
			return d.source, "", nil
		}
	}
	var desired *string
	if value != nil {
		quoted := tomlQuote(*value)
		desired = &quoted
	}
	next, changed, preserved := planValue(owned.Settings, key, current, desired, remove)
	if preserved {
		return d.source, preservedSetting(key), nil
	}
	if !changed {
		return d.source, "", nil
	}
	if next == nil {
		return d.removeLine(*target), "", nil
	}
	if target != nil {
		return d.source[:target.valueStart] + *next + d.source[target.valueEnd:], "", nil
	}
	at, tableSize := d.rootEnd, 0
	header := ""
	if len(path) > 1 {
		// Insert into the table that already defines the provider. For a
		// provider defined with dotted keys, keep using those keys in its table.
		found := false
		for _, s := range d.statements {
			if s.header && slices.Equal(s.path, codexProvider) ||
				!s.header && len(s.path) > len(codexProvider) && slices.Equal(s.path[:len(codexProvider)], codexProvider) &&
					len(s.table) <= len(codexProvider) {
				found = true
				at, tableSize = s.end, len(s.table)
			}
		}
		if !found {
			at, tableSize = len(d.source), len(codexProvider)
			header = "[" + strings.Join(codexProvider, ".") + "]" + newline(d.source)
			owned.CodexTable = true
		}
	}
	line := strings.Join(path[tableSize:], ".") + " = " + *next
	return d.insert(at, header+line), "", nil
}

func (d tomlDocument) insert(at int, lines string) string {
	prefix := d.source[:at]
	if prefix != "" && prefix != "\ufeff" && !strings.HasSuffix(prefix, "\n") {
		prefix += newline(d.source)
	}
	return prefix + lines + newline(d.source) + d.source[at:]
}

// Keep comments from deleted settings as standalone comments.
func (d tomlDocument) removeLine(s tomlStatement) string {
	after := d.source[s.valueEnd:s.end]
	if strings.HasPrefix(strings.TrimLeft(after, " \t"), "#") {
		after = indentation(d.source, s.start) + strings.TrimLeft(after, " \t")
	} else {
		after = ""
	}
	return d.source[:s.start] + after + d.source[s.end:]
}

func (d tomlDocument) removeEmptyProvider() string {
	for i, header := range d.statements {
		if !header.header || !slices.Equal(header.path, codexProvider) {
			continue
		}
		if i+1 == len(d.statements) || d.statements[i+1].header {
			return d.removeLine(header)
		}
		break
	}
	return d.source
}

// Scan statement boundaries without serializing unrelated TOML. Quoted keys,
// inline tables, arrays, and multiline strings can all contain delimiter text.
func parseTOML(source string) (tomlDocument, error) {
	doc := tomlDocument{source: source}
	at := len(source) - len(strings.TrimPrefix(source, "\ufeff"))
	doc.rootEnd = at
	var table []string
	for at < len(source) {
		start := at
		at = tomlSpaces(source, at)
		if at == len(source) {
			break
		}
		if source[at] == '#' || source[at] == '\n' {
			at = tomlNextLine(source, at)
			continue
		}
		s := tomlStatement{start: start, header: source[at] == '['}
		if s.header {
			at++
			s.array = at < len(source) && source[at] == '['
			if s.array {
				at++
			}
		}
		path, end, ok := tomlKey(source, at)
		if !ok || end >= len(source) {
			return doc, errors.New("invalid TOML key or table header")
		}
		if s.header {
			close := "]"
			if s.array {
				close = "]]"
			}
			if !strings.HasPrefix(source[end:], close) {
				return doc, errors.New("invalid TOML table header")
			}
			table = path
			s.path, s.valueEnd = path, end+len(close)
		} else {
			if source[end] != '=' {
				return doc, errors.New("expected a TOML assignment")
			}
			s.table = table
			s.path = append(slices.Clone(table), path...)
			s.valueStart = tomlSpaces(source, end+1)
			s.valueEnd, ok = tomlValueEnd(source, s.valueStart)
			if !ok || s.valueEnd == s.valueStart {
				return doc, errors.New("invalid TOML value")
			}
		}
		at = tomlSpaces(source, s.valueEnd)
		if at < len(source) && source[at] != '\n' && source[at] != '#' {
			return doc, errors.New("unexpected text after TOML value or header")
		}
		s.end = tomlNextLine(source, at)
		doc.statements = append(doc.statements, s)
		if table == nil {
			doc.rootEnd = s.end
		}
		at = s.end
	}
	return doc, nil
}

func tomlKey(source string, at int) ([]string, int, bool) {
	var path []string
	for {
		at = tomlSpaces(source, at)
		start := at
		if at < len(source) && (source[at] == '"' || source[at] == '\'') {
			end, ok := tomlQuotedEnd(source, at, false)
			if !ok {
				return nil, end, false
			}
			at = end
		} else {
			for at < len(source) && strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-", rune(source[at])) {
				at++
			}
		}
		if start == at {
			return nil, at, false
		}
		key := source[start:at]
		if key[0] == '"' || key[0] == '\'' {
			var ok bool
			key, ok = tomlString(key)
			if !ok {
				return nil, at, false
			}
		}
		path = append(path, key)
		at = tomlSpaces(source, at)
		if at == len(source) || source[at] != '.' {
			return path, at, true
		}
		at++
	}
}

func tomlSpaces(source string, at int) int {
	for at < len(source) && strings.ContainsRune(" \t\r", rune(source[at])) {
		at++
	}
	return at
}

func tomlNextLine(source string, at int) int {
	if end := strings.IndexByte(source[at:], '\n'); end >= 0 {
		return at + end + 1
	}
	return len(source)
}

func tomlQuotedEnd(source string, start int, allowMulti bool) (int, bool) {
	quote := source[start]
	multi := allowMulti && len(source)-start >= 3 && source[start+1] == quote && source[start+2] == quote
	at := start + 1
	if multi {
		at += 2
	}
	for at < len(source) {
		switch source[at] {
		case '\n':
			if !multi {
				return at, false
			}
		case '\\':
			if quote == '"' {
				at++
			}
		case quote:
			if !multi {
				return at + 1, true
			}
			end := at
			for end < len(source) && source[end] == quote {
				end++
			}
			if end-at >= 3 {
				return end, end-at <= 5
			}
			at = end
			continue
		}
		at++
	}
	return at, false
}

func tomlValueEnd(source string, start int) (int, bool) {
	var stack []byte
	at := start
	for at < len(source) {
		switch source[at] {
		case '"', '\'':
			end, ok := tomlQuotedEnd(source, at, true)
			if !ok {
				return end, false
			}
			at = end
			continue
		case '[', '{':
			stack = append(stack, source[at])
		case ']', '}':
			if len(stack) == 0 || (source[at] == ']') != (stack[len(stack)-1] == '[') {
				return at, false
			}
			stack = stack[:len(stack)-1]
		case '#', '\n':
			if len(stack) == 0 {
				return start + len(strings.TrimRight(source[start:at], " \t\r")), true
			}
			at = tomlNextLine(source, at)
			continue
		}
		at++
	}
	return start + len(strings.TrimRight(source[start:at], " \t\r")), len(stack) == 0
}

func tomlString(raw string) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' && raw[0] != '\'' {
		return "", false
	}
	end, ok := tomlQuotedEnd(raw, 0, false)
	if !ok || end != len(raw) {
		return "", false
	}
	if raw[0] == '\'' {
		return raw[1 : len(raw)-1], true
	}
	value, err := strconv.Unquote(raw)
	return value, err == nil
}

func tomlQuote(value string) string {
	return strings.ReplaceAll(canonical(value), "\x7f", `\u007f`)
}
