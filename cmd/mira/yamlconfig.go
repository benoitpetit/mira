package main

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

const (
	yamlMapTag = "!!map"
	yamlSeqTag = "!!seq"
	yamlStrTag = "!!str"
)

// loadYAMLDocument parses path into a document node. A missing or empty file
// yields an empty mapping document so callers can create the file.
func loadYAMLDocument(path string) (*yaml.Node, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(raw) == 0 {
		return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{
			{Kind: yaml.MappingNode, Tag: yamlMapTag},
		}}, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("parse %s: top-level value must be a mapping", path)
	}
	return &doc, nil
}

func yamlRootMapping(doc *yaml.Node) *yaml.Node {
	return doc.Content[0]
}

// yamlChild returns the value stored under key, creating a node of the wanted
// kind when the key is absent. An existing node of another kind is an error so
// a malformed configuration is reported instead of overwritten.
func yamlChild(mapping *yaml.Node, key string, kind yaml.Kind) (*yaml.Node, error) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != key {
			continue
		}
		value := mapping.Content[i+1]
		if value.Kind != kind {
			return nil, fmt.Errorf("%q must be a YAML %s", key, yamlKindName(kind))
		}
		return value, nil
	}
	value := &yaml.Node{Kind: kind, Tag: yamlTag(kind)}
	mapping.Content = append(mapping.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: yamlStrTag, Value: key}, value)
	return value, nil
}

func yamlKindName(kind yaml.Kind) string {
	if kind == yaml.SequenceNode {
		return "sequence"
	}
	return "mapping"
}

func yamlTag(kind yaml.Kind) string {
	if kind == yaml.SequenceNode {
		return yamlSeqTag
	}
	return yamlMapTag
}

// yamlMappingValue returns the value stored under key, or nil.
func yamlMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// yamlStringSequence returns the scalar values of a sequence node.
func yamlStringSequence(seq *yaml.Node) []string {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	values := make([]string, 0, len(seq.Content))
	for _, item := range seq.Content {
		if item.Kind == yaml.ScalarNode {
			values = append(values, item.Value)
		}
	}
	return values
}

// yamlCommand returns the string value stored under "command", or "".
func yamlCommand(mapping *yaml.Node) string {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == mcpConfigCommandField && mapping.Content[i+1].Kind == yaml.ScalarNode {
			return mapping.Content[i+1].Value
		}
	}
	return ""
}

func setYAMLScalar(node *yaml.Node, value string) {
	node.Kind = yaml.ScalarNode
	node.Tag = yamlStrTag
	node.Value = value
	node.Content = nil
	node.Style = 0
}

func setYAMLSequence(node *yaml.Node, values []string) {
	node.Kind = yaml.SequenceNode
	node.Tag = yamlSeqTag
	node.Value = ""
	node.Style = 0
	node.Content = make([]*yaml.Node, 0, len(values))
	for _, value := range values {
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: yamlStrTag, Value: value})
	}
}

func yamlSequenceAppend(seq *yaml.Node, item *yaml.Node) {
	seq.Content = append(seq.Content, item)
}

// yamlSequenceFilter keeps the items for which keep returns true.
func yamlSequenceFilter(seq *yaml.Node, keep func(*yaml.Node) bool) {
	kept := make([]*yaml.Node, 0, len(seq.Content))
	for _, item := range seq.Content {
		if keep(item) {
			kept = append(kept, item)
		}
	}
	seq.Content = kept
}

func yamlMappingDelete(mapping *yaml.Node, key string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != key {
			continue
		}
		mapping.Content = append(mapping.Content[:i], mapping.Content[i+2:]...)
		return
	}
}

func encodeYAMLDocument(doc *yaml.Node) ([]byte, error) {
	data, err := yaml.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode YAML document: %w", err)
	}
	return data, nil
}
