package utils

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	yamlStrTag       = "!!str"
	yamlNullTag      = "!!null"
	yamlFloatTag     = "!!float"
	yamlTimestampTag = "!!timestamp"
	yamlMergeTag     = "!!merge"
)

var (
	yamlIntegerLiteral = regexp.MustCompile(`^[-+]?[0-9]+$`)
	yamlDecimalLiteral = regexp.MustCompile(`^([-+]?)([0-9]*)(?:\.([0-9]*))?([eE][-+]?[0-9]+)?$`)
)

// YAMLDocuments converts a YAML stream into one JSON-encodable value per
// document, in stream order. Empty and null documents are dropped, so the
// result can be empty but is never nil.
//
// Scalars follow the YAML 1.2 core schema, with one exception inherited from
// yaml.v3: an integer with a leading zero is octal. Dates and timestamps stay
// strings exactly as written, and scalar mapping keys become strings exactly
// as written. Decimal numbers within float64's range keep every digit, as
// a json.Number in JSON's spelling: 1.10 stays 1.10, +.5 becomes 0.5, and
// 01.50 becomes 1.50. A leading zero is dropped only where a decimal point
// or an exponent rules out octal: 089 is an error. Duplicate keys,
// non-scalar keys, and numbers that JSON cannot carry (infinities, NaN) are
// errors. Hex, octal and binary integers beyond 64 bits, and decimal
// numbers beyond float64's range, are strings exactly as written.
func YAMLDocuments(content []byte) ([]any, error) {
	documents := []any{}
	numbers := yamlNumbers{marker: "\x00" + rand.Text() + ":", written: map[*yaml.Node]string{}}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	for position := 1; ; position++ {
		var document yaml.Node
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			return documents, nil
		}
		if err != nil {
			return nil, inYAMLDocument(position, err)
		}
		if isNullYAMLDocument(&document) {
			continue
		}
		if err := numbers.prepareNode(&document); err != nil {
			return nil, inYAMLDocument(position, err)
		}
		var value any
		if err := document.Decode(&value); err != nil {
			return nil, inYAMLDocument(position, err)
		}
		documents = append(documents, numbers.restore(value))
	}
}

func inYAMLDocument(position int, err error) error {
	if position == 1 {
		return err
	}
	return fmt.Errorf("document %d: %w", position, err)
}

func isNullYAMLDocument(document *yaml.Node) bool {
	if len(document.Content) == 0 {
		return true
	}
	root := document.Content[0]
	return root.Kind == yaml.ScalarNode && root.ShortTag() == yamlNullTag
}

// yamlNumbers carries decimal numbers through yaml.v3, which decodes a
// number only to an int64, a uint64 or a float64. A number node becomes a
// string holding marker and the number, and restore turns such strings
// back into numbers.
type yamlNumbers struct {
	// marker is random, so no string in a document starts with it.
	marker string
	// written holds the original text of each node turned into a string.
	written map[*yaml.Node]string
}

// prepareNode rewrites the tree so that decoding it into any gives a
// value encoding/json can marshal without changing what the author wrote.
// Alias nodes are not followed: their targets are visited where they are
// anchored.
func (n yamlNumbers) prepareNode(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return n.prepareScalar(node)
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, err := n.stringKey(node.Content[i])
			if err != nil {
				return err
			}
			node.Content[i] = key
			if err := n.prepareNode(node.Content[i+1]); err != nil {
				return err
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range node.Content {
			if err := n.prepareNode(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n yamlNumbers) prepareScalar(node *yaml.Node) error {
	switch node.ShortTag() {
	case yamlTimestampTag:
		// yaml.v3 would decode this to a time.Time, which marshals as a
		// full RFC 3339 timestamp even when only a date was written.
		node.Tag = yamlStrTag
	case yamlFloatTag:
		explicitlyTagged := node.Style&yaml.TaggedStyle != 0
		literal := strings.ReplaceAll(node.Value, "_", "")
		if !explicitlyTagged {
			// yaml.v3 resolves a decimal integer it cannot parse as one
			// to a float: one that overflows 64 bits, or one with a
			// leading zero that is not octal, such as 089.
			if yamlIntegerLiteral.MatchString(literal) && strings.HasPrefix(strings.TrimLeft(literal, "+-"), "0") {
				return fmt.Errorf("line %d: %s has a leading zero but is not an octal number; quote it to send it as a string", node.Line, node.Value)
			}
			if number, ok := jsonNumber(literal); ok {
				n.written[node] = node.Value
				node.Tag = yamlStrTag
				node.Value = n.marker + number
				return nil
			}
		}
		var value float64
		if err := node.Decode(&value); err != nil {
			return err
		}
		if math.IsInf(value, 0) || math.IsNaN(value) {
			return fmt.Errorf("line %d: %s has no JSON representation; quote it to send it as a string", node.Line, node.Value)
		}
	}
	return nil
}

// jsonNumber spells a YAML decimal number the way JSON does, keeping every
// digit. It reports false for a literal that is not a decimal number.
func jsonNumber(literal string) (string, bool) {
	parts := yamlDecimalLiteral.FindStringSubmatch(literal)
	if parts == nil || parts[2]+parts[3] == "" {
		return "", false
	}
	sign, integer, fraction, exponent := parts[1], strings.TrimLeft(parts[2], "0"), parts[3], parts[4]
	if sign == "+" {
		sign = ""
	}
	if integer == "" {
		integer = "0"
	}
	if fraction != "" {
		fraction = "." + fraction
	}
	return sign + integer + fraction + exponent, true
}

// restore replaces, throughout a decoded value, each string prepareScalar
// made from a number with that number.
func (n yamlNumbers) restore(value any) any {
	switch value := value.(type) {
	case string:
		if number, ok := strings.CutPrefix(value, n.marker); ok {
			return json.Number(number)
		}
	case []any:
		for i, item := range value {
			value[i] = n.restore(item)
		}
	case map[string]any:
		for key, item := range value {
			value[key] = n.restore(item)
		}
	}
	return value
}

// stringKey returns the node to use as a mapping key in place of key, so
// that every mapping decodes to a map[string]any.
func (n yamlNumbers) stringKey(key *yaml.Node) (*yaml.Node, error) {
	target := key
	if key.Kind == yaml.AliasNode {
		target = key.Alias
	}
	if target.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("line %d: a mapping key must be a scalar, found %s", key.Line, yamlKindName(target.Kind))
	}
	if key.Anchor != "" {
		// An alias elsewhere can use this node as a value, and the walk
		// reaches it only here.
		if err := n.prepareScalar(key); err != nil {
			return nil, err
		}
	}
	written, isNumber := n.written[target]
	if !isNumber {
		switch target.ShortTag() {
		case yamlStrTag, yamlMergeTag:
			return key, nil
		}
		written = target.Value
	}
	// A copy, because an aliased key's target may also be used as a value.
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: yamlStrTag, Value: written, Line: key.Line, Column: key.Column}, nil
}

func yamlKindName(kind yaml.Kind) string {
	switch kind {
	case yaml.SequenceNode:
		return "a sequence"
	case yaml.MappingNode:
		return "a mapping"
	default:
		return "a non-scalar node"
	}
}
