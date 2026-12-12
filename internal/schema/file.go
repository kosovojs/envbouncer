package schema

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

var yamlLine = regexp.MustCompile(`line (\d+)`)

// LoadFile reads a YAML schema file; rules keep file order.
func LoadFile(path string) ([]*Rule, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read schema: %w", err)
	}
	var doc, extra yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(b))
	err = dec.Decode(&doc)
	if err == nil {
		if err = dec.Decode(&extra); err == nil {
			return nil, fmt.Errorf("%s: multiple YAML documents not allowed", path)
		}
		if err == io.EOF {
			err = nil
		}
	}
	if err == io.EOF { // empty file
		return nil, nil
	}
	if err != nil {
		if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
			return nil, fmt.Errorf("%s:%s: %v", path, m[1], err)
		}
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if err := noAnchors(path, &doc); err != nil {
		return nil, err
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return nil, nil
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s:%d: schema must be a mapping of NAME: rule", path, root.Line)
	}
	l := &loader{path: path}
	var rules []*Rule
	seen := map[string]bool{}
	for i := 0; i < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if strings.HasPrefix(k.Value, "$") {
			// $ values are opaque; only duplicates are checked
			if seen[k.Value] {
				return nil, fmt.Errorf("%s:%d: duplicate key %q", path, k.Line, k.Value)
			}
			seen[k.Value] = true
			continue
		}
		l.name = k.Value
		name, optional := strings.CutSuffix(k.Value, "?")
		if k.Kind != yaml.ScalarNode || !ValidName(name) {
			return nil, l.errf(k, "invalid variable name")
		}
		l.name = name
		if seen[name] {
			return nil, l.errf(k, "duplicate variable")
		}
		seen[name] = true
		r, err := l.rule(v, optional)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, nil
}

func noAnchors(path string, n *yaml.Node) error {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return fmt.Errorf("%s:%d: YAML anchors and aliases are not supported", path, n.Line)
	}
	for _, c := range n.Content {
		if err := noAnchors(path, c); err != nil {
			return err
		}
	}
	return nil
}

type loader struct{ path, name string }

// errf formats "<path>:<line>: NAME: msg".
func (l *loader) errf(n *yaml.Node, f string, a ...any) error {
	return fmt.Errorf("%s:%d: %s: %s", l.path, n.Line, l.name, fmt.Sprintf(f, a...))
}

func (l *loader) rule(v *yaml.Node, optional bool) (*Rule, error) {
	var e Expr
	switch v.Kind {
	case yaml.ScalarNode:
		if v.Tag == "!!null" || strings.TrimSpace(v.Value) == "" {
			return nil, l.errf(v, "empty rule")
		}
		var err error
		if e, err = ParseExpr(v.Value); err != nil {
			return nil, l.errf(v, "%v", err)
		}
	case yaml.MappingNode:
		var req *bool
		var err error
		if e, req, err = l.object(v, true); err != nil {
			return nil, err
		}
		hasDefault := false
		for _, a := range e.Args {
			hasDefault = hasDefault || a.Key == "default"
		}
		if req != nil && *req {
			if optional {
				return nil, l.errf(v, "required: true conflicts with ?")
			}
			if hasDefault {
				return nil, l.errf(v, "required: true conflicts with default")
			}
		}
		if req != nil && !*req {
			optional = true
		}
	default:
		return nil, l.errf(v, "rule must be a string or object")
	}
	r, err := Build(l.name, optional, e)
	if err != nil {
		return nil, fmt.Errorf("%s:%d: %w", l.path, v.Line, err)
	}
	return r, nil
}

// object converts the object form to an Expr; required is only recognised when top.
func (l *loader) object(m *yaml.Node, top bool) (e Expr, req *bool, err error) {
	seen := map[string]bool{}
	hasType := false
	var valuesNode *yaml.Node
	for i := 0; i < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind != yaml.ScalarNode {
			return e, nil, l.errf(k, "option names must be strings")
		}
		key := k.Value
		if key == "" {
			return e, nil, l.errf(k, "option names must be non-empty")
		}
		if seen[key] {
			return e, nil, l.errf(k, "duplicate key %q", key)
		}
		seen[key] = true
		if v.Kind == yaml.ScalarNode && v.Tag == "!!null" {
			return e, nil, l.errf(v, "option %q must not be null", key)
		}
		scalar := v.Kind == yaml.ScalarNode
		switch {
		case key == "type":
			if !scalar {
				return e, nil, l.errf(v, `"type" must be a string`)
			}
			e.Type, hasType = v.Value, true
		case key == "required" && top:
			if !scalar || v.Value != "true" && v.Value != "false" {
				return e, nil, l.errf(v, "required must be true or false")
			}
			req = new(v.Value == "true")
		case key == "values":
			if v.Kind != yaml.SequenceNode {
				return e, nil, l.errf(v, `"values" must be a list`)
			}
			valuesNode = k
			for _, c := range v.Content {
				if c.Kind != yaml.ScalarNode || c.Tag == "!!null" {
					return e, nil, l.errf(c, `"values" members must be strings`)
				}
				e.Args = append(e.Args, Arg{Value: c.Value, Quoted: true})
			}
		case key == "schemes" && v.Kind == yaml.SequenceNode:
			var ss []string
			for _, c := range v.Content {
				if c.Kind != yaml.ScalarNode || c.Tag == "!!null" {
					return e, nil, l.errf(c, `"schemes" members must be strings`)
				}
				ss = append(ss, c.Value)
			}
			e.Args = append(e.Args, Arg{Key: key, Value: strings.Join(ss, "|"), Quoted: true})
		case key == "of" && v.Kind == yaml.MappingNode:
			sub, _, err := l.object(v, false)
			if err != nil {
				return e, nil, err
			}
			e.Args = append(e.Args, Arg{Key: key, Sub: &sub})
		case scalar:
			e.Args = append(e.Args, Arg{Key: key, Value: v.Value, Quoted: true})
		default:
			return e, nil, l.errf(v, "option %q must be a scalar", key)
		}
	}
	if !hasType {
		return e, nil, l.errf(m, `missing "type"`)
	}
	if _, known := types[e.Type]; known && valuesNode != nil && e.Type != "enum" { // not caught by Build when the list is empty; unknown types are left to Build
		return e, nil, l.errf(valuesNode, "unknown option \"values\" for type %s", e.Type)
	}
	return e, req, nil
}

// Inline builds rules from "NAME[?]: type" arguments.
func Inline(args []string) ([]*Rule, error) {
	var rules []*Rule
	seen := map[string]bool{}
	for _, s := range args {
		name, optional, e, err := ParseRule(s)
		if err != nil {
			return nil, err
		}
		if seen[name] {
			return nil, fmt.Errorf("%s: duplicate inline rule", name)
		}
		seen[name] = true
		r, err := Build(name, optional, e)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// Merge keeps file order; an inline rule replaces the same-named file rule, the rest are appended.
func Merge(file, inline []*Rule) []*Rule {
	by := map[string]*Rule{}
	for _, r := range inline {
		by[r.Name] = r
	}
	out := make([]*Rule, 0, len(file)+len(inline))
	used := map[string]bool{}
	for _, r := range file {
		if x, ok := by[r.Name]; ok {
			r, used[r.Name] = x, true
		}
		out = append(out, r)
	}
	for _, r := range inline {
		if !used[r.Name] {
			out = append(out, r)
		}
	}
	return out
}
