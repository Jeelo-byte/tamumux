package integrations

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

func parseYAMLMapping(source string) (*yaml.Node, map[string]any, error) {
	var doc, next yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(source))
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return nil, nil, nil
		}
		return nil, nil, errors.New("invalid YAML configuration")
	}
	if err := dec.Decode(&next); err != io.EOF {
		return nil, nil, errors.New("configuration must contain one YAML document")
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, errors.New("configuration must be a YAML mapping")
	}
	var decoded map[string]any
	if err := doc.Content[0].Decode(&decoded); err != nil {
		return nil, nil, errors.New("invalid YAML mapping")
	}
	return &doc, decoded, nil
}

func editAider(source string, owned *ownership, port int, model, localKey string, remove bool) (string, []string, error) {
	doc, decoded, err := parseYAMLMapping(source)
	if err != nil {
		return "", nil, err
	}
	var prefix string
	if doc == nil {
		if remove {
			return source, nil, nil
		}
		prefix = source
		if prefix != "" && !strings.HasSuffix(prefix, "\n") {
			prefix += newline(source)
		}
		doc = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	type setting struct{ key, value string }
	fields := []setting{{"openai-api-base", inferenceURL(port)}}
	if model != "" || remove {
		fields = append(fields, setting{"model", "openai/" + model})
	}
	if localKey != "" || remove {
		fields = append(fields, setting{"openai-api-key", localKey})
	}
	var warnings []string
	dirty := false
	for _, field := range fields {
		index := -1
		var current *string
		for i := 0; i < len(root.Content); i += 2 {
			if root.Content[i].Value == field.key {
				index = i
				break
			}
		}
		if index >= 0 {
			node := root.Content[index+1]
			if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || node.Anchor != "" {
				if remove {
					warnings = append(warnings, preservedSetting(field.key))
					continue
				}
				return "", nil, errors.New("Aider setting " + field.key + " must be a plain string value")
			}
			value := node.Value
			current = &value
		} else if _, inherited := decoded[field.key]; inherited && !remove {
			return "", nil, errors.New("Aider setting " + field.key + " is inherited from a YAML merge")
		}
		next, changed, preserved := planValue(owned.Settings, field.key, current, &field.value, remove)
		if preserved {
			warnings = append(warnings, preservedSetting(field.key))
		}
		if !changed {
			continue
		}
		dirty = true
		switch {
		case next == nil:
			root.Content = append(root.Content[:index], root.Content[index+2:]...)
		case index >= 0:
			root.Content[index+1].Value = *next
		default:
			root.Content = append(root.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: field.key},
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: *next})
		}
	}
	if !dirty {
		return source, warnings, nil
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", nil, errors.New("could not encode Aider YAML")
	}
	return prefix + strings.ReplaceAll(out.String(), "\n", newline(source)), warnings, nil
}

func aiderConfigured(source string) (bool, error) {
	_, decoded, err := parseYAMLMapping(source)
	value, _ := decoded["openai-api-base"].(string)
	return localBase(value, "/v1"), err
}
