package integrations

import (
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const previewRedacted = `"[REDACTED]"`

var (
	previewToken          = regexp.MustCompile(`(?i)(?:bearer[ \t]+|sk-|tmx_local_|tamu_|ghp_|gho_)[a-z0-9_.:+/=-]+`)
	previewURLCredentials = regexp.MustCompile(`(?i)(https?://)[^@/\s"'<>]+@`)
	// Catch inline assignments in comments and other text outside parsed fields.
	previewAssignment = regexp.MustCompile(`(?i)\b["']?[a-z0-9_-]*(?:api[-_]?key|tokens?|secrets?|password|authorization|credentials?)["']?[ \t]*[:=][ \t]*`)
	previewFieldName  = strings.NewReplacer("-", "", "_", "", " ", "")
)

type previewLine struct {
	original, display string
}

type previewFormat int

const (
	previewText previewFormat = iota
	previewJSON
	previewAuthJSON
	previewYAML
	previewTOML
)

type previewSpan struct {
	start, end int
}

// Match hunks using the original lines, and emit only the sanitized display lines.
func previewLines(format previewFormat, source string) []previewLine {
	if source == "" {
		return nil
	}
	var spans []previewSpan
	switch format {
	case previewTOML:
		spans = tomlPreviewSpans(source)
	case previewYAML:
		spans = yamlPreviewSpans(source)
	case previewJSON, previewAuthJSON:
		root, err := parseObject(source, true)
		if err != nil {
			spans = []previewSpan{{0, len(source)}}
		} else if format == previewAuthJSON {
			// OpenCode credentials can use different field names for API keys
			// and OAuth tokens. Only expose provider IDs in auth-store diffs.
			for _, provider := range root.children {
				spans = append(spans, previewSpan{provider.start, provider.end})
			}
		} else {
			jsonPreviewSpans(root, &spans)
		}
	}
	original := diffLines(source)
	display := diffLines(maskPreviewSpans(source, spans))
	lines := make([]previewLine, len(original))
	for i, line := range original {
		lines[i] = previewLine{line, display[i]}
	}
	return lines
}

func tomlPreviewSpans(source string) []previewSpan {
	doc, err := parseTOML(source)
	if err != nil {
		return []previewSpan{{0, len(source)}}
	}
	var spans []previewSpan
	for _, s := range doc.statements {
		if s.header {
			continue
		}
		raw := source[s.valueStart:s.valueEnd]
		value, _ := tomlString(raw)
		if isPreviewSecret(s.path[len(s.path)-1], value) ||
			strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "{") || strings.ContainsAny(raw, "\r\n") {
			spans = append(spans, previewSpan{s.valueStart, s.valueEnd})
		}
	}
	return spans
}

func isPreviewSecret(key string, value any) bool {
	if v, ok := value.(string); ok {
		switch v {
		case LocalKeyEnv, "{env:" + LocalKeyEnv + "}", continueSecret:
			return false
		}
		if previewToken.MatchString(v) {
			return true
		}
	}
	key = previewFieldName.Replace(strings.ToLower(key))
	for _, suffix := range []string{"apikey", "token", "tokens", "secret", "secrets", "password", "authorization", "credential", "credentials"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

func jsonPreviewSpans(n *node, spans *[]previewSpan) {
	if isPreviewSecret(n.key, n.value) {
		*spans = append(*spans, previewSpan{n.start, n.end})
		return
	}
	for _, child := range n.children {
		jsonPreviewSpans(child, spans)
	}
}

func yamlPreviewSpans(source string) []previewSpan {
	doc, _, err := parseYAMLMapping(source)
	// Keep position calculations limited to LF and CRLF sources.
	if err != nil || strings.ContainsAny(source, "\ufeff\u0085\u2028\u2029") || strings.Contains(strings.ReplaceAll(source, "\r\n", ""), "\r") {
		return []previewSpan{{0, len(source)}}
	}
	if doc == nil {
		return nil
	}
	root := doc.Content[0]
	// yaml.Node positions use rune columns. Record offsets once so even a large
	// flow mapping can be walked in document order without rescanning lines.
	lineStarts, runeOffsets := []int{0}, []int{}
	for i, r := range source {
		runeOffsets = append(runeOffsets, i)
		if r == '\n' {
			lineStarts = append(lineStarts, len(runeOffsets))
		}
	}
	runeOffsets = append(runeOffsets, len(source))
	offset := func(n *yaml.Node) int { return runeOffsets[lineStarts[n.Line-1]+n.Column-1] }

	var sensitive []*yaml.Node
	ranges := make(map[*yaml.Node]previewSpan)
	var visit func(*yaml.Node, int, string)
	visit = func(n *yaml.Node, end int, key string) {
		start := offset(n)
		ranges[n] = previewSpan{start, start + len(strings.TrimRight(source[start:end], " \t\r\n"))}
		var value any
		if n.Kind == yaml.ScalarNode {
			value = n.Value
		}
		if isPreviewSecret(key, value) {
			sensitive = append(sensitive, n)
		}
		for i, child := range n.Content {
			childEnd, childKey := end, ""
			if i+1 < len(n.Content) {
				childEnd = offset(n.Content[i+1])
			}
			if n.Kind == yaml.MappingNode && i%2 == 1 {
				keyNode := n.Content[i-1]
				if keyNode.Alias != nil {
					keyNode = keyNode.Alias
				}
				childKey = keyNode.Value
			}
			visit(child, childEnd, childKey)
		}
	}
	visit(root, len(source), "")

	var spans []previewSpan
	seen := make(map[*yaml.Node]bool)
	var mask func(*yaml.Node)
	mask = func(n *yaml.Node) {
		if seen[n] {
			return
		}
		seen[n] = true
		spans = append(spans, ranges[n])
		if n.Alias != nil {
			mask(n.Alias)
		}
		for _, child := range n.Content {
			mask(child)
		}
	}
	for _, n := range sensitive {
		mask(n)
	}
	return spans
}

func maskPreviewSpans(source string, spans []previewSpan) string {
	if len(spans) == 0 {
		return source
	}
	slices.SortFunc(spans, func(a, b previewSpan) int { return a.start - b.start })
	var out strings.Builder
	at := 0
	for _, span := range spans {
		start := max(at, span.start)
		if start >= span.end {
			continue
		}
		out.WriteString(source[at:start])
		for _, line := range diffLines(source[start:span.end]) {
			out.WriteString(previewRedacted)
			if strings.HasSuffix(line, "\n") {
				out.WriteString(newline(line))
			}
		}
		at = span.end
	}
	out.WriteString(source[at:])
	return out.String()
}

func redactPreviewTokens(line string) string {
	line = previewToken.ReplaceAllString(line, "[REDACTED]")
	return previewURLCredentials.ReplaceAllString(line, "${1}[REDACTED]@")
}

func redactPreviewLine(line string) string {
	line = redactPreviewTokens(line)
	for _, match := range previewAssignment.FindAllStringIndex(line, -1) {
		value := line[match[1]:]
		if strings.HasPrefix(value, previewRedacted) || strings.HasPrefix(value, `"`+LocalKeyEnv+`"`) ||
			strings.HasPrefix(value, `"{env:`+LocalKeyEnv+`}"`) || strings.HasPrefix(value, `"`+continueSecret+`"`) {
			continue
		}
		ending := line[len(strings.TrimRight(line, "\r\n")):]
		return line[:match[1]] + previewRedacted + ending
	}
	return line
}
