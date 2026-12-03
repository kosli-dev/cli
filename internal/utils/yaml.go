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
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	yamlStrTag       = "!!str"
	yamlNullTag      = "!!null"
	yamlIntTag       = "!!int"
	yamlFloatTag     = "!!float"
	yamlTimestampTag = "!!timestamp"
	yamlMergeTag     = "!!merge"
)

var yamlIntegerLiteral = regexp.MustCompile(`^[-+]?[0-9]+$`)

// YAMLDocuments converts a YAML stream into one JSON-encodable value per
// document, in stream order. Empty and null documents are dropped, so the
// result can be empty but is never nil.
//
// Scalars follow the YAML 1.2 core schema, with one exception inherited from
// yaml.v3: an integer with a leading zero is octal. Dates and timestamps stay
// strings exactly as written, and scalar mapping keys become strings exactly
// as written. A decimal integer beyond 64 bits keeps every digit, as a
// json.Number. Duplicate keys, non-scalar keys, and numbers that JSON
// cannot carry (infinities, NaN) are errors. Hex, octal and binary integers
// beyond 64 bits are strings exactly as written. So are a decimal integer
// too long for float64 to parse (over about 309 digits) and a decimal float
// beyond float64's range, because yaml.v3 resolves each of them to a string.
func YAMLDocuments(content []byte) ([]any, error) {
	documents := []any{}
	preparer := yamlPreparer{marker: "\x00" + rand.Text() + ":", written: map[*yaml.Node]string{}}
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
		if err := preparer.prepareNode(&document); err != nil {
			return nil, inYAMLDocument(position, err)
		}
		var value any
		if err := document.Decode(&value); err != nil {
			return nil, inYAMLDocument(position, err)
		}
		documents = append(documents, preparer.restore(value))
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

// yamlPreparer readies a YAML tree for decoding into any. It also carries
// decimal integers beyond 64 bits through yaml.v3, which decodes a number
// only to an int64, a uint64 or a float64: such a node becomes a string
// holding marker and the integer, and restore turns those strings back
// into numbers.
type yamlPreparer struct {
	// marker is random, so no string in a document starts with it.
	marker string
	// written holds the original text of each node turned into a string.
	written map[*yaml.Node]string
}

// prepareNode rewrites the tree so that decoding it into any gives a
// value encoding/json can marshal without changing what the author wrote.
// Alias nodes are not followed: their targets are visited where they are
// anchored.
func (p yamlPreparer) prepareNode(node *yaml.Node) error {
	switch node.Kind {
	case yaml.ScalarNode:
		return p.prepareScalar(node)
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, err := p.stringKey(node.Content[i])
			if err != nil {
				return err
			}
			node.Content[i] = key
			if err := p.prepareNode(node.Content[i+1]); err != nil {
				return err
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range node.Content {
			if err := p.prepareNode(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p yamlPreparer) prepareScalar(node *yaml.Node) error {
	switch node.ShortTag() {
	case yamlTimestampTag:
		// yaml.v3 would decode this to a time.Time, which marshals as a
		// full RFC 3339 timestamp even when only a date was written.
		node.Tag = yamlStrTag
	case yamlIntTag:
		// Only an explicit !!int can hold an integer beyond 64 bits here,
		// and yaml.v3 refuses to decode it.
		literal := strings.ReplaceAll(node.Value, "_", "")
		if yamlIntegerLiteral.MatchString(literal) && !hasLeadingZero(literal) && !fitsIn64Bits(literal) {
			p.sendExactly(node, literal)
		}
	case yamlFloatTag:
		// yaml.v3 resolves a decimal integer it cannot parse as one to a
		// float: one that overflows 64 bits, or one with a leading zero
		// that is not octal, such as 089.
		explicitlyTagged := node.Style&yaml.TaggedStyle != 0
		literal := strings.ReplaceAll(node.Value, "_", "")
		if !explicitlyTagged && yamlIntegerLiteral.MatchString(literal) {
			if hasLeadingZero(literal) {
				return fmt.Errorf("line %d: %s has a leading zero but is not an octal number; quote it to send it as a string", node.Line, node.Value)
			}
			p.sendExactly(node, literal)
			return nil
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

// sendExactly turns an integer node into a marked string for restore.
func (p yamlPreparer) sendExactly(node *yaml.Node, literal string) {
	p.written[node] = node.Value
	node.Tag = yamlStrTag
	node.Value = p.marker + strings.TrimPrefix(literal, "+")
}

func hasLeadingZero(integer string) bool {
	return strings.HasPrefix(strings.TrimLeft(integer, "+-"), "0")
}

func fitsIn64Bits(integer string) bool {
	if _, err := strconv.ParseInt(integer, 10, 64); err == nil {
		return true
	}
	_, err := strconv.ParseUint(integer, 10, 64)
	return err == nil
}

// restore replaces, throughout a decoded value, each string prepareScalar
// made from an integer with that integer.
func (p yamlPreparer) restore(value any) any {
	switch value := value.(type) {
	case string:
		if integer, ok := strings.CutPrefix(value, p.marker); ok {
			return json.Number(integer)
		}
	case []any:
		for i, item := range value {
			value[i] = p.restore(item)
		}
	case map[string]any:
		for key, item := range value {
			value[key] = p.restore(item)
		}
	}
	return value
}

// stringKey returns the node to use as a mapping key in place of key, so
// that every mapping decodes to a map[string]any.
func (p yamlPreparer) stringKey(key *yaml.Node) (*yaml.Node, error) {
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
		if err := p.prepareScalar(key); err != nil {
			return nil, err
		}
	}
	written, isBigInteger := p.written[target]
	if !isBigInteger {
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
