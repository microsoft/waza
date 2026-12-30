package argmatcher

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxExactDigits = 4096

// Preserve YAML spellings with a leading plus or no digits on one side of the decimal point.
var exactDecimal = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE]([+-]?[0-9]+))?$`)

// MatchExactNumber changes only equals and range. The caller must verify saved
// argument provenance and use the original matcher declaration, not a legacy
// MarshalJSON projection that may already have rounded the operands.
func (m *Matcher) MatchExactNumber(actual any) (bool, error) {
	switch m.Kind {
	case KindEquals:
		expected := m.Equals
		if m.exactYAML != nil || m.exactJSON != nil {
			if err := m.decodeExact(&expected); err != nil {
				return false, err
			}
		}
		left, err := exactJSONValue(expected, m.exactYAML != nil)
		if err != nil {
			return false, err
		}
		right, err := exactJSONValue(actual, false)
		return reflect.DeepEqual(left, right), err
	case KindRange:
		return m.matchExactRange(actual)
	default:
		ok, _ := m.Match(actual)
		return ok, nil
	}
}

func exactJSONValue(value any, yamlTokens bool) (any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var decoded any
	if err := decodeNumbers(raw, &decoded); err != nil {
		return nil, err
	}
	return replaceNumbers(decoded, yamlTokens)
}

func decodeNumbers(raw []byte, result any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(result)
}

func replaceNumbers(value any, yamlTokens bool) (any, error) {
	var err error
	switch v := value.(type) {
	case json.Number:
		return canonicalRat(v.String())
	case string:
		if yamlTokens {
			if text, ok := strings.CutPrefix(v, "\x00n"); ok {
				return canonicalRat(text)
			}
			return strings.TrimPrefix(v, "\x00s"), nil
		}
	case map[string]any:
		for key, item := range v {
			if v[key], err = replaceNumbers(item, yamlTokens); err != nil {
				break
			}
		}
	case []any:
		for i, item := range v {
			if v[i], err = replaceNumbers(item, yamlTokens); err != nil {
				break
			}
		}
	}
	return value, err
}

func canonicalRat(text string) (any, error) {
	n, err := exactRat(text)
	if err != nil {
		return nil, err
	}
	return exactValue(n.RatString()), nil
}

func exactRat(text string) (*big.Rat, error) {
	if len(text) > maxExactDigits {
		return nil, fmt.Errorf("exact numeric operand exceeds supported length")
	}
	parts := exactDecimal.FindStringSubmatch(text)
	if parts == nil {
		return nil, fmt.Errorf("unsupported exact numeric operand: expected decimal syntax")
	}
	if exponent := parts[1]; exponent != "" {
		power, err := strconv.Atoi(exponent)
		if err != nil || power > maxExactDigits || power < -maxExactDigits {
			return nil, fmt.Errorf("exact numeric exponent exceeds supported bound")
		}
	}
	if n, ok := new(big.Rat).SetString(text); ok {
		return n, nil
	}
	return nil, fmt.Errorf("unsupported exact numeric operand")
}

type exactValue string

func (m *Matcher) decodeExact(dest any) error {
	if m.exactYAML != nil {
		return exactYAMLNode(m.exactYAML, make(map[*yaml.Node]*yaml.Node)).Decode(dest)
	}
	return decodeNumbers(m.exactJSON, dest)
}

// Shadow numeric values, not keys, so the YAML decoder still applies its own
// alias, merge and collection rules. NUL-prefixed strings cannot collide.
func exactYAMLNode(node *yaml.Node, seen map[*yaml.Node]*yaml.Node) *yaml.Node {
	if copyNode := seen[node]; copyNode != nil {
		return copyNode
	}
	copyNode := *node
	seen[node] = &copyNode
	switch node.Kind {
	case yaml.AliasNode:
		copyNode.Alias = exactYAMLNode(node.Alias, seen)
	case yaml.MappingNode, yaml.SequenceNode:
		copyNode.Content = append([]*yaml.Node(nil), node.Content...)
		for i, item := range node.Content {
			if node.Kind != yaml.MappingNode || i%2 == 1 {
				copyNode.Content[i] = exactYAMLNode(item, seen)
			}
		}
	case yaml.ScalarNode:
		var value any
		if node.Decode(&value) == nil {
			if text, ok := yamlExactNumber(node.Value, value); ok {
				copyNode.Tag, copyNode.Value = "!!str", "\x00n"+text
			} else if str, ok := value.(string); ok && strings.HasPrefix(str, "\x00") {
				copyNode.Tag, copyNode.Value = "!!str", "\x00s"+str
			}
		}
	}
	return &copyNode
}

func yamlExactNumber(text string, value any) (string, bool) {
	switch n := value.(type) {
	case int, int64, uint64:
		return fmt.Sprint(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return "", false
		}
		text = strings.ReplaceAll(text, "_", "")
		if i, err := strconv.ParseInt(text, 0, 64); err == nil {
			return strconv.FormatInt(i, 10), true
		}
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return text, true
	default:
		return "", false
	}
}

func (m *Matcher) matchExactRange(actual any) (bool, error) {
	n, err := exactRangeNumber(actual)
	if n == nil || err != nil {
		return false, err
	}
	var bounds struct {
		GTE, GT, LTE, LT any
	}
	if m.exactYAML != nil || m.exactJSON != nil {
		if err := m.decodeExact(&bounds); err != nil {
			return false, err
		}
	}
	for _, bound := range []struct {
		legacy    *float64
		exact     any
		direction int
		strict    bool
	}{
		{m.Range.GTE, bounds.GTE, 1, false}, {m.Range.GT, bounds.GT, 1, true},
		{m.Range.LTE, bounds.LTE, -1, false}, {m.Range.LT, bounds.LT, -1, true},
	} {
		// Match the existing treatment of unordered YAML NaN bounds.
		if bound.legacy == nil || math.IsNaN(*bound.legacy) {
			continue
		}
		cmp, err := compareExactBound(n, bound.exact, *bound.legacy)
		if err != nil || cmp*bound.direction < 0 || cmp == 0 && bound.strict {
			return false, err
		}
	}
	return true, nil
}

func exactRangeNumber(actual any) (*big.Rat, error) {
	if number, ok := actual.(json.Number); ok {
		return exactRat(number.String())
	}
	if _, numeric := toFloat(actual); !numeric {
		return nil, nil
	}
	raw, err := json.Marshal(actual)
	if err != nil {
		return nil, err
	}
	return exactRat(string(raw))
}

func compareExactBound(number *big.Rat, exact any, bound float64) (int, error) {
	if math.IsInf(bound, 0) {
		return -int(math.Copysign(1, bound)), nil
	}
	text := strconv.FormatFloat(bound, 'g', -1, 64)
	switch v := exact.(type) {
	case json.Number:
		text = v.String()
	case string:
		if token, ok := strings.CutPrefix(v, "\x00n"); ok {
			text = token
		}
	}
	b, err := exactRat(text)
	if err != nil {
		return 0, err
	}
	return number.Cmp(b), nil
}
