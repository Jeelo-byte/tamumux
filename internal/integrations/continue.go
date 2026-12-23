package integrations

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

const continueSecret = "${{ secrets." + LocalKeyEnv + " }}"

var (
	continueEnvAssignment = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?` + LocalKeyEnv + `[ \t]*=[ \t]*`)
	continueEnvQuoted     = regexp.MustCompile(`^(?:"(?:[^"\\]|\\.)*"|'[^']*')`)
	continueEnvComment    = regexp.MustCompile(`(?:^|[ \t]+)#`)
)

func planContinueKey(configPath string, owned *ownership, localKey string, remove bool) (editPlan, string, error) {
	path := filepath.Join(filepath.Dir(configPath), ".env")
	if sameConfigPath(path, configPath) {
		return editPlan{}, "", errors.New("Continue configuration and .env paths must be distinct")
	}
	src, err := readConfigFile(path)
	if err != nil {
		return editPlan{}, "", err
	}
	p := editPlan{path: path, before: src, after: src, format: previewText, private: true}
	lines := diffLines(src.data)
	index := -1
	var current *string
	var prefix, suffix string
	for i, line := range lines {
		line = strings.TrimPrefix(line, "\ufeff")
		match := continueEnvAssignment.FindStringIndex(line)
		if match == nil {
			continue
		}
		raw := strings.TrimRight(line[match[1]:], "\r\n")
		value, valid := continueEnvValue(raw)
		if index >= 0 || !valid {
			if remove {
				return p, preservedSetting(LocalKeyEnv), nil
			}
			return p, "", errors.New("Continue .env must use a single, single-line " + LocalKeyEnv + " assignment")
		}
		prefix = lines[i][:len(lines[i])-len(line)+match[1]]
		suffix = line[match[1]+len(value):]
		index, current = i, &value
	}
	if !remove {
		p.after.mode = 0o600
	}
	next, changed, preserved := planValue(owned.Settings, LocalKeyEnv, current, &localKey, remove)
	if preserved {
		return p, preservedSetting(LocalKeyEnv), nil
	}
	if !changed {
		return p, "", nil
	}
	switch {
	case next == nil:
		comment := strings.TrimLeft(suffix, " \t")
		if strings.HasPrefix(comment, "#") {
			lines[index] = comment
		} else {
			lines[index] = ""
		}
		p.after.data = strings.Join(lines, "")
	case index >= 0:
		// An empty value followed immediately by a comment needs a delimiter.
		if strings.HasPrefix(suffix, "#") && *next != "" {
			suffix = " " + suffix
		}
		lines[index] = prefix + *next + suffix
		p.after.data = strings.Join(lines, "")
	default:
		p.after.data = src.data
		nl := newline(src.data)
		if src.data != "" && !strings.HasSuffix(src.data, "\n") {
			p.after.data += nl
		}
		p.after.data += LocalKeyEnv + "=" + *next + nl
		p.after.exists = true
	}
	return p, "", nil
}

func continueEnvValue(raw string) (string, bool) {
	if strings.HasPrefix(raw, "'") || strings.HasPrefix(raw, `"`) {
		value := continueEnvQuoted.FindString(raw)
		rest := strings.TrimSpace(raw[len(value):])
		return value, value != "" && (rest == "" || strings.HasPrefix(rest, "#"))
	}
	if comment := continueEnvComment.FindStringIndex(raw); comment != nil {
		raw = raw[:comment[0]]
	}
	return strings.TrimRight(raw, " \t"), true
}

func continueYAML(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yml", ".yaml":
		return true
	default:
		return false
	}
}

func continueName(value any, path string) string {
	fields, _ := value.(map[string]any)
	key := "title"
	if continueYAML(path) {
		key = "name"
	}
	name, _ := fields[key].(string)
	return name
}

func continueModels(source, path string) ([]any, error) {
	if continueYAML(path) {
		_, _, list, err := parseContinueYAML(source)
		return list, err
	}
	root, err := parseObject(source, true)
	if err != nil {
		return nil, err
	}
	models := root.field("models")
	if models == nil {
		return nil, nil
	}
	if models.kind != '[' {
		return nil, errors.New("Continue models must be an array")
	}
	return models.value.([]any), nil
}

func parseContinueYAML(source string) (*yaml.Node, *yaml.Node, []any, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(source))
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return nil, nil, nil, nil
		}
		return nil, nil, nil, fmt.Errorf("parse Continue YAML: %w", err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); err != io.EOF {
		return nil, nil, nil, errors.New("Continue configuration must contain one YAML document")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, nil, errors.New("Continue configuration must be a YAML mapping")
	}
	root := doc.Content[0]
	var decoded map[string]any
	if err := root.Decode(&decoded); err != nil {
		return nil, nil, nil, errors.New("invalid Continue YAML configuration")
	}
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value == "models" {
			models := root.Content[i+1]
			if models.Kind != yaml.SequenceNode {
				return nil, nil, nil, errors.New("Continue YAML models must be a sequence")
			}
			return root, models, decoded["models"].([]any), nil
		}
	}
	if _, inherited := decoded["models"]; inherited {
		return nil, nil, nil, errors.New("Continue YAML models are inherited; edit the source sequence directly")
	}
	return root, nil, nil, nil
}

func editContinue(src fileContents, path string, owned *ownership, port int, model string, remove bool) (string, []string, error) {
	if !src.exists && remove {
		return "", nil, nil
	}
	source := src.data
	if !src.exists && !continueYAML(path) {
		source = "{}\n"
	}
	list, err := continueModels(source, path)
	if err != nil {
		return "", nil, err
	}
	var existing any
	index := -1
	for i, item := range list {
		if continueName(item, path) == "TamuMux" {
			if index != -1 {
				return "", nil, errors.New("Continue config contains multiple TamuMux models")
			}
			index, existing = i, item
		}
	}
	if existing != nil && !slices.Contains(owned.Continue, canonical(existing)) {
		if remove {
			return source, []string{"Preserved the existing or customized TamuMux model."}, nil
		}
		return "", nil, errors.New("Continue already has an existing or customized TamuMux model")
	}
	if remove && existing == nil {
		return source, nil, nil
	}
	if model == "" && existing != nil {
		model, _ = existing.(map[string]any)["model"].(string)
	}
	if !remove && model == "" {
		return "", nil, errors.New("Continue requires an exact model ID")
	}
	displayKey := "title"
	secretRef := LocalKeyEnv
	if continueYAML(path) {
		displayKey = "name"
		secretRef = continueSecret
	}
	desired := map[string]any{displayKey: "TamuMux", "model": model,
		"provider": "openai", "apiBase": inferenceURL(port), "apiKey": secretRef}
	unchanged := !remove && existing != nil && canonical(existing) == canonical(desired)
	var out string
	if continueYAML(path) {
		if unchanged {
			return source, nil, nil
		}
		out, err = editContinueYAML(source, index, existing, desired, remove)
	} else {
		out, err = editContinueJSON(source, index, desired, owned, remove, unchanged)
	}
	if err != nil {
		return "", nil, err
	}
	if _, err := continueModels(out, path); err != nil {
		return "", nil, err
	}
	if !remove {
		owned.Continue = addOwned(owned.Continue, canonical(desired))
	}
	return out, nil, nil
}

func editContinueJSON(source string, index int, desired map[string]any, owned *ownership, remove, unchanged bool) (string, error) {
	root, err := parseObject(source, true)
	if err != nil {
		return "", err
	}
	models := root.field("models")
	out := source
	switch {
	case models == nil:
		out = appendJSON(source, root, "models", []any{desired})
	case index < 0:
		out = appendJSON(source, models, "", desired)
	case remove:
		out = removeJSON(source, models, models.children[index])
	case !unchanged:
		item := models.children[index]
		out = source[:item.start] + jsonComments(source[item.start:item.end]) + canonical(desired) + source[item.end:]
	}
	root, err = parseObject(out, true)
	if err != nil {
		return "", err
	}
	env := root.field("env")
	if env == nil {
		if remove {
			return out, nil
		}
		owned.ContinueEnv, owned.ContinueEnvContainer = true, true
		return appendJSON(out, root, "env", []string{LocalKeyEnv}), nil
	}
	if env.kind != '[' {
		if remove {
			return out, nil
		}
		return "", errors.New("Continue JSON env must be an array")
	}
	for _, item := range env.children {
		if item.value != LocalKeyEnv {
			continue
		}
		if remove && owned.ContinueEnv && !referencesLocalKey(root, env) {
			if owned.ContinueEnvContainer && len(env.children) == 1 {
				return removeJSON(out, root, env), nil
			}
			return removeJSON(out, env, item), nil
		}
		return out, nil
	}
	if remove {
		return out, nil
	}
	owned.ContinueEnv = true
	return appendJSON(out, env, "", LocalKeyEnv), nil
}

func referencesLocalKey(n, ignore *node) bool {
	if n == ignore {
		return false
	}
	if n.value == LocalKeyEnv {
		return true
	}
	for _, child := range n.children {
		if referencesLocalKey(child, ignore) {
			return true
		}
	}
	return false
}

func editContinueYAML(source string, index int, existing any, desired map[string]any, remove bool) (string, error) {
	root, models, _, err := parseContinueYAML(source)
	if err != nil {
		return "", err
	}
	nl := newline(source)
	raw := canonical(desired)
	if root == nil {
		if source != "" && !strings.HasSuffix(source, "\n") {
			source += nl
		}
		return source + "name: Local TamuMux" + nl + "version: 1.0.0" + nl + "schema: v1" + nl + "models:" + nl + "  - " + raw + nl, nil
	}
	if models == nil {
		if root.Style&yaml.FlowStyle != 0 {
			at := yamlOffset(source, root) + 1
			suffix := ""
			if len(root.Content) != 0 {
				suffix = ", "
			}
			return source[:at] + "models: [" + raw + "]" + suffix + source[at:], nil
		}
		pos := len(source)
		offset := 0
		for _, line := range diffLines(source) {
			if strings.TrimSpace(line) == "..." {
				pos = offset
				break
			}
			offset += len(line)
		}
		prefix := source[:pos]
		if prefix != "" && !strings.HasSuffix(prefix, "\n") {
			prefix += nl
		}
		return prefix + "models:" + nl + "  - " + raw + nl + source[pos:], nil
	}
	flow := models.Style&yaml.FlowStyle != 0
	if index < 0 {
		if flow {
			at := yamlOffset(source, models) + 1
			separator := ""
			if len(models.Content) > 0 {
				separator = ", "
			}
			return source[:at] + raw + separator + source[at:], nil
		}
		first := models.Content[0]
		at := yamlLineStart(source, first.Line)
		before := source[at:yamlOffset(source, first)]
		dash := strings.IndexByte(before, '-')
		if dash < 0 {
			return "", errors.New("Continue YAML uses a multiline first item; add an empty models list or a standard list item first")
		}
		return source[:at] + before[:dash] + "- " + raw + nl + source[at:], nil
	}
	item := models.Content[index]
	at := yamlOffset(source, item)
	prior := canonical(existing)
	if !strings.HasPrefix(source[at:], prior) {
		return "", errors.New("TamuMux model was reformatted; remove or edit it directly to preserve YAML comments and style")
	}
	end := at + len(prior)
	if !remove {
		return source[:at] + raw + source[end:], nil
	}
	if flow {
		if index == 0 {
			comma := yamlTriviaEnd(source, end)
			if comma < len(source) && source[comma] == ',' {
				// Keep any comments or whitespace after the removed entry.
				return source[:at] + source[end:comma] + strings.TrimPrefix(source[comma+1:], " "), nil
			}
		} else if index > 0 {
			previous := yamlOffset(source, models.Content[index-1])
			if comma := strings.LastIndexByte(source[previous:at], ','); comma >= 0 {
				at = previous + comma
			}
		}
		return source[:at] + source[end:], nil
	}
	start := yamlLineStart(source, item.Line)
	suffix := source[end:]
	if len(models.Content) == 1 {
		indent := indentation(source, at)
		if indent == "" {
			indent = "  "
		}
		return source[:start] + indent + "[]" + suffix, nil
	}
	if lineEnd := strings.IndexByte(suffix, '\n'); lineEnd >= 0 && strings.TrimSpace(suffix[:lineEnd]) == "" {
		suffix = suffix[lineEnd+1:]
	} else if strings.HasPrefix(strings.TrimSpace(suffix), "#") {
		suffix = indentation(source, at) + strings.TrimLeft(suffix, " \t")
	}
	return source[:start] + suffix, nil
}

func yamlTriviaEnd(source string, from int) int {
	i := from
	for i < len(source) {
		switch source[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '#':
			end := strings.IndexByte(source[i:], '\n')
			if end < 0 {
				return len(source)
			}
			i += end + 1
		default:
			return i
		}
	}
	return i
}

func yamlLineStart(source string, line int) int {
	at := 0
	for i := 1; i < line; i++ {
		at += strings.IndexByte(source[at:], '\n') + 1
	}
	return at
}

func yamlOffset(source string, node *yaml.Node) int {
	start := yamlLineStart(source, node.Line)
	column := 1
	for offset := range source[start:] {
		if column == node.Column {
			return start + offset
		}
		column++
	}
	return len(source)
}
