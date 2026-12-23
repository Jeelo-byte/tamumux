package integrations

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jeelo-byte/tamumux/internal/ipc"
)

var (
	claudeBasePath  = []string{"env", "ANTHROPIC_BASE_URL"}
	zedProviderPath = []string{"language_models", "openai_compatible", "tamumux"}
)

func editClientJSON(id string, src fileContents, owned *ownership, port int, req ipc.IntegrationActionRequest, remove bool) (string, []string, error) {
	if !src.exists && remove {
		return src.data, nil, nil
	}
	source := src.data
	if strings.TrimSpace(source) == "" && !remove {
		source = "{}" + newline(source)
	}
	var paths [][]string
	var values []any
	switch id {
	case "claude-code":
		paths, values = [][]string{claudeBasePath}, []any{loopbackURL(port)}
		if req.ModelID != "" || remove {
			paths, values = append(paths, []string{"model"}), append(values, req.ModelID)
		}
	case "zed":
		modelIDs := []string{}
		for _, model := range append([]string{req.ModelID}, req.ModelIDs...) {
			if model != "" {
				modelIDs = addOwned(modelIDs, model)
			}
		}
		available := make([]any, 0, len(modelIDs))
		for _, model := range modelIDs {
			// Zed requires a token limit. Gateway model discovery has no context-window field.
			available = append(available, map[string]any{"name": model, "display_name": model, "max_tokens": 4096})
		}
		provider := map[string]any{"api_url": inferenceURL(port), "available_models": available}
		if len(modelIDs) == 0 && !remove {
			root, err := parseObject(source, true)
			if err != nil {
				return "", nil, err
			}
			if existing := jsonField(root, zedProviderPath...); existing != nil {
				if models := existing.field("available_models"); models != nil && models.kind == '[' {
					provider["available_models"] = models.value
				}
			}
		}
		paths, values = [][]string{zedProviderPath}, []any{provider}
	}
	var warnings []string
	for i, path := range paths {
		var warning string
		var err error
		source, warning, err = editJSONField(source, id == "zed", path, values[i], owned, remove)
		if err != nil {
			return "", nil, err
		}
		if warning != "" {
			warnings = append(warnings, warning)
		}
	}
	return source, warnings, nil
}

func editJSONField(source string, jsonc bool, path []string, value any, owned *ownership, remove bool) (string, string, error) {
	if strings.TrimSpace(source) == "" && remove {
		return source, "", nil
	}
	root, err := parseObject(source, jsonc)
	if err != nil {
		return "", "", err
	}
	parent := root
	parentDepth := 0
	for i, key := range path[:len(path)-1] {
		child := parent.field(key)
		if child == nil {
			break
		}
		if child.kind != '{' {
			if remove {
				return source, preservedSetting(strings.Join(path[:i+1], ".")), nil
			}
			return "", "", fmt.Errorf("%s must be a JSON object", strings.Join(path[:i+1], "."))
		}
		parent, parentDepth = child, i+1
	}
	key := strings.Join(path, ".")
	field := parent.field(path[len(path)-1])
	if parentDepth != len(path)-1 {
		field = nil
	}
	var current *string
	if field != nil {
		if !jsonc && field.kind != '"' {
			if remove {
				return source, preservedSetting(key), nil
			}
			return "", "", fmt.Errorf("%s must be a JSON string", key)
		}
		v := canonical(field.value)
		current = &v
	}
	desired := canonical(value)
	// The Zed provider is a dedicated namespace. Preserve an independently
	// defined provider or a provider edited since installation.
	if jsonc && !remove && current != nil && *current != desired {
		entry := owned.Settings[key]
		if !slices.Contains(entry.Written, *current) {
			return "", "", fmt.Errorf("Zed already has an existing or customized tamumux provider")
		}
	}
	next, changed, preserved := planValue(owned.Settings, key, current, &desired, remove)
	if preserved {
		return source, preservedSetting(key), nil
	}
	if !changed {
		return source, "", nil
	}
	switch {
	case next == nil:
		source = removeJSON(source, parent, field)
		for depth := len(path) - 1; depth > 0; depth-- {
			containerKey := strings.Join(path[:depth], ".")
			if !owned.JSONContainers[containerKey] {
				break
			}
			root, err := parseObject(source, jsonc)
			if err != nil {
				return "", "", err
			}
			ancestor := jsonField(root, path[:depth-1]...)
			child := ancestor.field(path[depth-1])
			if child == nil || len(child.children) != 0 || jsonComments(source[child.start:child.end]) != "" {
				break
			}
			source = removeJSON(source, ancestor, child)
		}
	case field != nil:
		source = source[:field.start] + jsonComments(source[field.start:field.end]) + *next + source[field.end:]
	default:
		for i := len(path) - 1; i > parentDepth; i-- {
			value = map[string]any{path[i]: value}
			owned.JSONContainers[strings.Join(path[:i], ".")] = true
		}
		source = appendJSON(source, parent, path[parentDepth], value)
	}
	return source, "", nil
}

func jsonField(root *node, path ...string) *node {
	for _, key := range path {
		if root == nil || root.kind != '{' {
			return nil
		}
		root = root.field(key)
	}
	return root
}

func clientJSONConfigured(id, source string) (bool, error) {
	if strings.TrimSpace(source) == "" {
		return false, nil
	}
	root, err := parseObject(source, id == "zed")
	if err != nil {
		return false, err
	}
	path, suffix := claudeBasePath, ""
	if id == "zed" {
		path, suffix = append(append([]string{}, zedProviderPath...), "api_url"), "/v1"
	}
	field := jsonField(root, path...)
	if field == nil {
		return false, nil
	}
	value, _ := field.value.(string)
	return localBase(value, suffix), nil
}
