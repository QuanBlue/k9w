package am

import (
	"bytes"
	"slices"
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

// The deployment (Helm, alerts.clusters.<id>.config) may set some top-level
// sections of a cluster's configuration. Those sections are locked: the
// console keeps the others and cannot change these.

// Lock names, as the console shows them.
const (
	LockYAML     = "yaml"
	LockBindings = "bindings"
)

// topLevel reads text as a YAML mapping ("" is an empty one).
func topLevel(text string) (*yaml.Node, error) {
	if strings.TrimSpace(text) == "" {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, yamlErr(err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, cfgErr(1, "the configuration must be a mapping with route and receivers")
	}
	return doc.Content[0], nil
}

// Sections are the top-level keys of a configuration, in order.
func Sections(text string) ([]string, error) {
	m, err := topLevel(text)
	if err != nil {
		return nil, err
	}
	var out []string
	for i := 0; i+1 < len(m.Content); i += 2 {
		out = append(out, m.Content[i].Value)
	}
	return out, nil
}

// MergeLocked is the configuration in force when locked sets some sections:
// stored's other sections, then locked's. locked "" gives stored unchanged.
func MergeLocked(stored, locked string) (string, error) {
	if strings.TrimSpace(locked) == "" {
		return stored, nil
	}
	if strings.TrimSpace(stored) == "" {
		return locked, nil
	}
	lm, err := topLevel(locked)
	if err != nil {
		return "", err
	}
	sm, err := topLevel(stored)
	if err != nil {
		return "", err
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	keys := map[string]bool{}
	for i := 0; i+1 < len(lm.Content); i += 2 {
		keys[lm.Content[i].Value] = true
	}
	for i := 0; i+1 < len(sm.Content); i += 2 {
		if !keys[sm.Content[i].Value] {
			out.Content = append(out.Content, sm.Content[i], sm.Content[i+1])
		}
	}
	out.Content = append(out.Content, lm.Content...)
	return encodeNode(out)
}

// ChangedSections are the top-level sections of locked that text also has
// with other content (compared as YAML, not as text).
func ChangedSections(text, locked string) ([]string, error) {
	if strings.TrimSpace(text) == "" || strings.TrimSpace(locked) == "" {
		return nil, nil
	}
	tm, err := topLevel(text)
	if err != nil {
		return nil, err
	}
	lm, err := topLevel(locked)
	if err != nil {
		return nil, err
	}
	var out []string
	for i := 0; i+1 < len(lm.Content); i += 2 {
		name := lm.Content[i].Value
		for j := 0; j+1 < len(tm.Content); j += 2 {
			if tm.Content[j].Value != name {
				continue
			}
			a, aerr := canonical(lm.Content[i+1])
			b, berr := canonical(tm.Content[j+1])
			if aerr != nil || berr != nil || a != b {
				out = append(out, name)
			}
		}
	}
	return out, nil
}

// canonical is a section's value without comments or styles.
func canonical(n *yaml.Node) (string, error) {
	var v any
	if err := n.Decode(&v); err != nil {
		return "", err
	}
	b, err := yaml.Marshal(v)
	return string(b), err
}

// StripSections drops the named top-level sections from text.
func StripSections(text string, drop []string) (string, error) {
	if len(drop) == 0 || strings.TrimSpace(text) == "" {
		return text, nil
	}
	m, err := topLevel(text)
	if err != nil {
		return "", err
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !slices.Contains(drop, m.Content[i].Value) {
			out.Content = append(out.Content, m.Content[i], m.Content[i+1])
		}
	}
	if len(out.Content) == 0 {
		return "", nil
	}
	return encodeNode(out)
}

func encodeNode(n *yaml.Node) (string, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return b.String(), nil
}
