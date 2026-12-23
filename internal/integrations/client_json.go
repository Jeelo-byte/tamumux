package integrations

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jeelo-byte/tamumux/internal/ipc"
)

var (
	claudeBasePath        = []string{"env", "ANTHROPIC_BASE_URL"}
	claudeTokenPath       = []string{"env", "ANTHROPIC_AUTH_TOKEN"}
	claudeDiscoveryPath   = []string{"env", "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"}
	claudeModelPickerPath = []string{"modelPicker"}
	zedProviderPath       = []string{"language_models", "openai_compatible", "tamumux"}
)

func editClientJSON(id string, src fileContents, owned *ownership, port int, req ipc.IntegrationActionRequest, localKey string, remove bool) (string, []string, error) {
	if !src.exists && remove {
		return src.data, nil, nil
	}
	source := src.data
	if strings.TrimSpace(source) == "" && !remove {
		source = "{}" + newline(source)
	}
	var paths [][]string
	var values []any
	var warnings []string
	switch id {
	case "claude-code":
		paths, values = [][]string{claudeBasePath}, []any{loopbackURL(port)}
		if req.ModelID != "" || remove {
			paths, values = append(paths, []string{"model"}), append(values, req.ModelID)
		}
		if localKey != "" || remove {
			paths, values = append(paths, claudeTokenPath), append(values, localKey)
		}
		// Claude Code's /model picker otherwise shows only its built-in rows:
		// gateway discovery is off unless CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY
		// is set, and even then it keeps only model IDs containing "claude" or
		// "anthropic", which drops most TAMU models (gpt-*, gemini-*, llama-*).
		// The modelPicker setting (Claude Code v2.1.242+) lists arbitrary gateway
		// IDs verbatim, so write every discovered model there; the discovery flag
		// still helps older versions at least surface the Claude models.
		modelIDs := []string{}
		for _, model := range append([]string{req.ModelID}, req.ModelIDs...) {
			if model = strings.TrimSpace(model); model != "" {
				modelIDs = addOwned(modelIDs, model)
			}
		}
		picker := claudeModelPicker(modelIDs)
		if remove {
			if picker == nil {
				picker = map[string]any{}
			}
			paths, values = append(paths, claudeDiscoveryPath, claudeModelPickerPath), append(values, "1", picker)
			break
		}
		root, err := parseObject(source, false)
		if err != nil {
			return "", nil, err
		}
		if jsonField(root, "env", "ANTHROPIC_API_KEY") != nil {
			warnings = append(warnings, "If Claude Code reports an authentication conflict, clear ANTHROPIC_API_KEY from its settings or environment.")
		}
		if claudeSettingManaged(root, owned, claudeDiscoveryPath, "1") {
			paths, values = append(paths, claudeDiscoveryPath), append(values, "1")
		} else {
			warnings = append(warnings, "Preserved your existing CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY setting; Claude Code gateway model discovery was left as you configured it.")
		}
		switch {
		case picker == nil:
			warnings = append(warnings, "No discovered models were available, so the Claude Code model picker was left unchanged; rerun setup once TamuMux has loaded models to list them in /model.")
		case claudeSettingManaged(root, owned, claudeModelPickerPath, picker):
			paths, values = append(paths, claudeModelPickerPath), append(values, picker)
		default:
			warnings = append(warnings, "Preserved your existing modelPicker setting; TamuMux models were not added to Claude Code's /model picker. Remove modelPicker from Claude Code settings and rerun setup to have TamuMux manage it.")
		}
	case "zed":
		modelIDs := []string{}
		for _, model := range append([]string{req.ModelID}, req.ModelIDs...) {
			if model != "" {
				modelIDs = addOwned(modelIDs, model)
			}
		}
		if len(modelIDs) == 0 && !remove {
			root, err := parseObject(source, true)
			if err != nil {
				return "", nil, err
			}
			if existing := jsonField(root, zedProviderPath...); existing != nil {
				if models := existing.field("available_models"); models != nil && models.kind == '[' {
					for _, item := range models.children {
						if name := jsonField(item, "name"); name != nil && name.kind == '"' {
							modelIDs = addOwned(modelIDs, name.value.(string))
						}
					}
				}
			}
		}
		available := make([]any, 0, len(modelIDs))
		for _, model := range modelIDs {
			available = append(available, map[string]any{
				"name": model, "display_name": model, "max_tokens": 128000,
				"capabilities": map[string]bool{"tools": true, "chat_completions": true},
			})
		}
		provider := map[string]any{"api_url": inferenceURL(port), "available_models": available}
		paths, values = [][]string{zedProviderPath}, []any{provider}
	}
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

// claudeModelPicker builds the Claude Code modelPicker setting listing every
// discovered gateway model. replaceBuiltInOptions hides the built-in and
// gateway-discovered rows so the picker shows exactly the TAMU models instead
// of duplicates plus Anthropic names this gateway may not serve. It returns
// nil when no models are known: an empty picker with replaceBuiltInOptions
// would leave /model with nothing to select.
func claudeModelPicker(modelIDs []string) map[string]any {
	if len(modelIDs) == 0 {
		return nil
	}
	options := make([]any, 0, len(modelIDs))
	for _, id := range modelIDs {
		options = append(options, map[string]any{
			"model": id, "label": id, "description": "TamuMux (TAMU)",
		})
	}
	return map[string]any{"options": options, "replaceBuiltInOptions": true}
}

// claudeSettingManaged reports whether TamuMux may write a Claude Code setting:
// it is absent, already holds the desired value, or still holds a value an
// earlier TamuMux setup wrote. A value the user wrote or customized is theirs
// and must not be overwritten (unlike the base URL/token, which setup owns).
func claudeSettingManaged(root *node, owned *ownership, path []string, desired any) bool {
	field := jsonField(root, path...)
	if field == nil {
		return true
	}
	current := canonical(field.value)
	if current == canonical(desired) {
		return true
	}
	return slices.Contains(owned.Settings[strings.Join(path, ".")].Written, current)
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
		if _, wantsString := value.(string); wantsString && field.kind != '"' {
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
