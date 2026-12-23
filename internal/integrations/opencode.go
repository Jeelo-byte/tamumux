package integrations

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

func editOpenCode(src fileContents, path string, owned *ownership, plugin string, port int, modelsToAdd []string, remove bool) (string, []string, error) {
	if !src.exists && remove {
		return "", nil, nil
	}
	out := src.data
	if !src.exists {
		out = "{}\n"
	}
	jsonc := strings.EqualFold(filepath.Ext(path), ".jsonc")
	root, err := parseObject(out, jsonc)
	if err != nil {
		return "", nil, err
	}
	providers := root.field("provider")
	if providers != nil && providers.kind != '{' {
		return "", nil, fmt.Errorf("OpenCode provider field must be an object")
	}
	var warnings []string
	var current *node
	if providers != nil {
		current = providers.field("tamumux")
	}
	if remove {
		if current != nil {
			if slices.Contains(owned.Provider, canonical(current.value)) {
				if owned.ProviderContainer && len(providers.children) == 1 {
					out = removeJSON(out, root, providers)
				} else {
					out = removeJSON(out, providers, current)
				}
			} else {
				warnings = append(warnings, "Preserved the existing or customized tamumux provider.")
			}
		}
	} else {
		if native := root.field("providers"); native != nil && native.field("tamumux") != nil {
			return "", nil, fmt.Errorf("OpenCode already has a native V2 tamumux provider; it remains under your control")
		}
		if current != nil && !slices.Contains(owned.Provider, canonical(current.value)) {
			return "", nil, fmt.Errorf("OpenCode already has an existing or customized tamumux provider")
		}
		models := map[string]any{}
		if current != nil {
			if fields, ok := current.value.(map[string]any); ok {
				if existing, ok := fields["models"].(map[string]any); ok {
					maps.Copy(models, existing)
				}
			}
		}
		for _, model := range modelsToAdd {
			if model = strings.TrimSpace(model); model != "" {
				models[model] = map[string]any{"name": model, "tool_call": true}
			}
		}
		desired := openCodeProvider(port, models)
		expected := canonical(desired)
		switch {
		case providers == nil:
			out = appendJSON(out, root, "provider", map[string]any{"tamumux": desired})
			owned.ProviderContainer = true
		case current == nil:
			out = appendJSON(out, providers, "tamumux", desired)
		case canonical(current.value) != expected:
			// Keep all comments even when replacing an owned value.
			comments := jsonComments(out[current.start:current.end])
			out = out[:current.start] + comments + expected + out[current.end:]
		}
		owned.Provider = addOwned(owned.Provider, expected)
	}
	root, err = parseObject(out, jsonc)
	if err != nil {
		return "", nil, err
	}
	plugins := root.field("plugins")
	if plugins != nil && plugins.kind != '[' {
		return "", nil, fmt.Errorf("OpenCode plugins field must be an array")
	}
	if !remove {
		plugin = filepath.ToSlash(plugin)
		if owned.Plugin != "" && owned.Plugin != plugin {
			out = removePlugin(out, root, plugins, owned.Plugin, false)
			root, err = parseObject(out, jsonc)
			if err != nil {
				return "", nil, err
			}
			plugins = root.field("plugins")
		}
	}
	switch {
	case remove:
		out = removePlugin(out, root, plugins, owned.Plugin, owned.PluginContainer)
	case plugins == nil:
		out = appendJSON(out, root, "plugins", []string{plugin})
		owned.Plugin, owned.PluginContainer = plugin, true
	case !slices.ContainsFunc(plugins.children, func(n *node) bool { return n.value == plugin }):
		out = appendJSON(out, plugins, "", plugin)
		owned.Plugin = plugin
	}
	_, err = parseObject(out, jsonc)
	return out, warnings, err
}

func openCodeProvider(port int, models map[string]any) map[string]any {
	return map[string]any{
		"name": "TamuMux",
		"npm":  "@ai-sdk/openai-compatible",
		"options": map[string]string{
			"baseURL": inferenceURL(port),
			"apiKey":  "{env:" + LocalKeyEnv + "}",
		},
		"models":  models,
		"headers": map[string]string{"X-TamuMux-Client": "opencode"},
	}
}

func removePlugin(source string, root, plugins *node, plugin string, ownContainer bool) string {
	if plugins == nil || plugin == "" {
		return source
	}
	for _, item := range plugins.children {
		if item.value == plugin {
			if ownContainer && len(plugins.children) == 1 {
				return removeJSON(source, root, plugins)
			}
			return removeJSON(source, plugins, item)
		}
	}
	return source
}
