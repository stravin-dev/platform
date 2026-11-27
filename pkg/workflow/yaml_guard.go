package workflow

import (
	"encoding/json"
	"fmt"
	"strconv"

	"gopkg.in/yaml.v3"
)

const (
	// MaxYAMLAliasDepth limits nested YAML anchor/alias expansion depth (ADR-0005).
	MaxYAMLAliasDepth = 4
	// MaxYAMLExpandedNodes limits total AST nodes after alias expansion to block billion-laughs DoS.
	MaxYAMLExpandedNodes = 10000
)

// parseAndValidateYAML12 parses a YAML 1.2 document, strictly rejecting duplicate keys,
// alias nesting deeper than maxAliasDepth, and alias-bomb node explosions beyond maxNodes.
// It returns normalized JSON bytes ready for CUE #Workflow unification.
func parseAndValidateYAML12(raw []byte, maxAliasDepth, maxNodes int) ([]byte, error) {
	if maxAliasDepth <= 0 {
		maxAliasDepth = MaxYAMLAliasDepth
	}
	if maxNodes <= 0 {
		maxNodes = MaxYAMLExpandedNodes
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, fmt.Errorf("parse yaml: empty workflow document")
	}

	state := &yamlWalkState{
		maxAliasDepth: maxAliasDepth,
		maxNodes:      maxNodes,
	}
	converted, err := state.convert(doc.Content[0], 0)
	if err != nil {
		return nil, err
	}

	out, err := json.Marshal(converted)
	if err != nil {
		return nil, fmt.Errorf("encode normalized yaml: %w", err)
	}
	return out, nil
}

type yamlWalkState struct {
	maxAliasDepth int
	maxNodes      int
	nodeCount     int
}

func (s *yamlWalkState) convert(n *yaml.Node, aliasDepth int) (any, error) {
	if n == nil {
		return nil, nil
	}
	s.nodeCount++
	if s.nodeCount > s.maxNodes {
		return nil, fmt.Errorf("yaml expansion exceeded max node limit (%d): possible alias bomb", s.maxNodes)
	}

	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return s.convert(n.Content[0], aliasDepth)

	case yaml.AliasNode:
		nextDepth := aliasDepth + 1
		if nextDepth > s.maxAliasDepth {
			return nil, fmt.Errorf("yaml alias depth exceeded maximum (%d)", s.maxAliasDepth)
		}
		if n.Alias == nil {
			return nil, fmt.Errorf("yaml alias has nil target at line %d", n.Line)
		}
		return s.convert(n.Alias, nextDepth)

	case yaml.MappingNode:
		if len(n.Content)%2 != 0 {
			return nil, fmt.Errorf("yaml mapping has odd number of entries at line %d", n.Line)
		}
		result := make(map[string]any, len(n.Content)/2)
		seen := make(map[string]int, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			kNode := n.Content[i]
			vNode := n.Content[i+1]

			// Support YAML merge key `<<` cleanly while still enforcing alias caps & duplicate keys.
			if kNode.Kind == yaml.ScalarNode && kNode.Tag == "!!merge" && kNode.Value == "<<" {
				merged, err := s.convert(vNode, aliasDepth)
				if err != nil {
					return nil, err
				}
				if err := applyYAMLMerge(result, merged, kNode.Line); err != nil {
					return nil, err
				}
				continue
			}

			keyVal, err := s.convertKey(kNode, aliasDepth)
			if err != nil {
				return nil, err
			}
			if prevLine, dup := seen[keyVal]; dup {
				return nil, fmt.Errorf("duplicate yaml key %q at line %d (first defined at line %d)", keyVal, kNode.Line, prevLine)
			}
			seen[keyVal] = kNode.Line

			val, err := s.convert(vNode, aliasDepth)
			if err != nil {
				return nil, err
			}
			result[keyVal] = val
		}
		return result, nil

	case yaml.SequenceNode:
		items := make([]any, 0, len(n.Content))
		for _, elem := range n.Content {
			v, err := s.convert(elem, aliasDepth)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return items, nil

	case yaml.ScalarNode:
		return convertYAML12Scalar(n)

	default:
		return nil, fmt.Errorf("unsupported yaml node kind %d at line %d", n.Kind, n.Line)
	}
}

func (s *yamlWalkState) convertKey(n *yaml.Node, aliasDepth int) (string, error) {
	v, err := s.convert(n, aliasDepth)
	if err != nil {
		return "", err
	}
	switch k := v.(type) {
	case string:
		return k, nil
	case int64:
		return strconv.FormatInt(k, 10), nil
	case float64:
		return strconv.FormatFloat(k, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(k), nil
	default:
		return "", fmt.Errorf("yaml mapping key at line %d must be scalar", n.Line)
	}
}

// convertYAML12Scalar applies YAML 1.2 Core Schema scalar typing so YAML 1.1
// gotchas ("on", "off", "yes", "no") always remain strings.
func convertYAML12Scalar(n *yaml.Node) (any, error) {
	// Quoted scalars are always strings.
	if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return n.Value, nil
	}
	switch n.Tag {
	case "!!null":
		return nil, nil
	case "!!bool":
		switch n.Value {
		case "true", "True", "TRUE":
			return true, nil
		case "false", "False", "FALSE":
			return false, nil
		default:
			return n.Value, nil
		}
	case "!!int":
		i, err := strconv.ParseInt(n.Value, 0, 64)
		if err != nil {
			return n.Value, nil
		}
		return i, nil
	case "!!float":
		f, err := strconv.ParseFloat(n.Value, 64)
		if err != nil {
			return n.Value, nil
		}
		return f, nil
	default:
		return n.Value, nil
	}
}

func applyYAMLMerge(dst map[string]any, src any, line int) error {
	switch m := src.(type) {
	case map[string]any:
		for k, v := range m {
			if _, exists := dst[k]; !exists {
				dst[k] = v
			}
		}
		return nil
	case []any:
		for _, elem := range m {
			sub, ok := elem.(map[string]any)
			if !ok {
				return fmt.Errorf("yaml merge sequence element at line %d must be a mapping", line)
			}
			for k, v := range sub {
				if _, exists := dst[k]; !exists {
					dst[k] = v
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("yaml merge target at line %d must be a mapping or sequence of mappings", line)
	}
}
