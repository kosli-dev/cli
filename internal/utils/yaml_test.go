package utils

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func yamlToJSON(t *testing.T, in string) string {
	t.Helper()
	docs, err := YAMLDocuments([]byte(in))
	require.NoError(t, err)
	out, err := json.Marshal(docs)
	require.NoError(t, err)
	return string(out)
}

// This table is the scalar conversion contract documented for users.
func TestYAMLDocumentsScalars(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		json string
	}{
		{`d: 2026-12-01`, `[{"d":"2026-12-01"}]`},
		{`t: 2026-12-01T10:00:00Z`, `[{"t":"2026-12-01T10:00:00Z"}]`},
		{`t: !!timestamp 2026-12-01`, `[{"t":"2026-12-01"}]`},
		{`v: 1.10`, `[{"v":1.1}]`},
		{`v: "1.10"`, `[{"v":"1.10"}]`},
		{`c: NO`, `[{"c":"NO"}]`},
		{`e: yes`, `[{"e":"yes"}]`},
		{`e: no`, `[{"e":"no"}]`},
		{`e: on`, `[{"e":"on"}]`},
		{`e: off`, `[{"e":"off"}]`},
		{`b: true`, `[{"b":true}]`},
		{`n: ~`, `[{"n":null}]`},
		{`i: 12345678901234567890`, `[{"i":12345678901234567890}]`},
		{`i: -9223372036854775808`, `[{"i":-9223372036854775808}]`},
		{`i: 123456789012345678901234567890`, `[{"i":123456789012345678901234567890}]`},
		{`i: -9223372036854775809`, `[{"i":-9223372036854775809}]`},
		{`i: +123456789012345678901234567890`, `[{"i":123456789012345678901234567890}]`},
		{`i: 123_456_789_012_345_678_901_234_567_890`, `[{"i":123456789012345678901234567890}]`},
		{`i: "123456789012345678901234567890"`, `[{"i":"123456789012345678901234567890"}]`},
		{`f: 123456789012345678901234567890.0`, `[{"f":1.2345678901234568e+29}]`},
		{`f: !!float 123456789012345678901234567890`, `[{"f":1.2345678901234568e+29}]`},
		{`i: !!int 123456789012345678901234567890`, `[{"i":123456789012345678901234567890}]`},
		{`i: !!int -9223372036854775809`, `[{"i":-9223372036854775809}]`},
		{`i: !!int 18446744073709551615`, `[{"i":18446744073709551615}]`},
		{`i: !!int +1_000`, `[{"i":1000}]`},
		{`i: !!int 017`, `[{"i":15}]`},
		{`i: !!int 0xFFFFFFFFFFFFFFFFFF`, `[{"i":4722366482869645213695}]`},
		{`i: !!int -0x1_0000_0000_0000_0000`, `[{"i":-18446744073709551616}]`},
		{`i: !!int 0o7777777777777777777777777`, `[{"i":37778931862957161709567}]`},
		{`i: !!int 0777777777777777777777`, `[{"i":9223372036854775807}]`},
		{`i: !!int 07777777777777777777777777`, `[{"i":37778931862957161709567}]`},
		{`i: !!int 0b` + strings.Repeat("1", 70), `[{"i":1180591620717411303423}]`},
		{`i: !!int 0x1F`, `[{"i":31}]`},
		{`v: 1.0`, `[{"v":1}]`},
		{`o: 0123`, `[{"o":83}]`},
		{`o: "0123"`, `[{"o":"0123"}]`},
		{`f: !!float 5`, `[{"f":5}]`},
	} {
		t.Run(tc.yaml, func(t *testing.T) {
			require.Equal(t, tc.json, yamlToJSON(t, tc.yaml))
		})
	}
}

func TestYAMLDocumentsStructure(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		json string
	}{
		{"aliases resolve", "a: &x [1, 2]\nb: *x", `[{"a":[1,2],"b":[1,2]}]`},
		{"merge keys resolve", "base: &b {x: 1, y: 1}\nc:\n  <<: *b\n  y: 2", `[{"base":{"x":1,"y":1},"c":{"x":1,"y":2}}]`},
		{"a quoted << is an ordinary key", `{"<<": 1}`, `[{"\u003c\u003c":1}]`},
		{"scalar keys become strings as written", "1: a\n1.10: b\ntrue: c\n~: d\n2026-12-01: e\n0123: f", `[{"0123":"f","1":"a","1.10":"b","2026-12-01":"e","true":"c","~":"d"}]`},
		{"an aliased scalar key becomes a string", "a: &k 1\n*k : b", `[{"1":"b","a":1}]`},
		{"an anchored date key stays as written where its alias is a value", "&d 2026-01-01: x\nb: *d", `[{"2026-01-01":"x","b":"2026-01-01"}]`},
		{"an anchored number key keeps its type where its alias is a value", "&k 1: x\nb: *k", `[{"1":"x","b":1}]`},
		{"a leading-zero key that is not octal is a string as written", "089: x\n.inf: y", `[{".inf":"y","089":"x"}]`},
		{"integers in other bases that overflow 64 bits are strings as written", "h: 0x1FFFFFFFFFFFFFFFFFFF\ne: 1e400", `[{"e":"1e400","h":"0x1FFFFFFFFFFFFFFFFFFF"}]`},
		{"an aliased integer beyond 64 bits is sent exactly", "a: &x 123456789012345678901234567890\nb: [*x, *x]", `[{"a":123456789012345678901234567890,"b":[123456789012345678901234567890,123456789012345678901234567890]}]`},
		{"an aliased integer beyond 64 bits is a string key as written", "a: &k +123456789012345678901234567890\n*k : b", `[{"+123456789012345678901234567890":"b","a":123456789012345678901234567890}]`},
		{"an anchored integer key beyond 64 bits stays as written where its alias is a value", "&k +123456789012345678901234567890: x\nb: *k", `[{"+123456789012345678901234567890":"x","b":123456789012345678901234567890}]`},
		{"a merged integer beyond 64 bits is sent exactly", "base: &b {x: 123456789012345678901234567890}\nc:\n  <<: *b", `[{"base":{"x":123456789012345678901234567890},"c":{"x":123456789012345678901234567890}}]`},
		{"integers beyond 64 bits are sent exactly in every document", "123456789012345678901234567890\n---\n- 123456789012345678901234567891", `[123456789012345678901234567890,[123456789012345678901234567891]]`},
		{"a decimal integer beyond float64 is a string as written", "i: 1" + strings.Repeat("0", 400), `[{"i":"1` + strings.Repeat("0", 400) + `"}]`},
		{"nested keys become strings", "a:\n  - 1: x", `[{"a":[{"1":"x"}]}]`},
		{"a top-level list is one document", "- a\n- b", `[["a","b"]]`},
		{"a top-level scalar is one document", "hello", `["hello"]`},
		{"several documents keep file order", "a: 1\n---\nb: 2\n---\n- c", `[{"a":1},{"b":2},["c"]]`},
		{"empty and null documents are dropped", "---\na: 1\n---\n---\n~\n---\nnull\n---\n# comment\n---\nb: 2\n", `[{"a":1},{"b":2}]`},
		{"empty input has no documents", "", `[]`},
		{"only separators has no documents", "---\n---\n", `[]`},
		{"only comments has no documents", "# nothing\n", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.json, yamlToJSON(t, tc.yaml))
		})
	}
}

func TestYAMLDocumentsNoDocumentsIsEmptyNotNil(t *testing.T) {
	docs, err := YAMLDocuments(nil)
	require.NoError(t, err)
	require.NotNil(t, docs)
	require.Empty(t, docs)
}

func TestYAMLDocumentsErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{"duplicate keys", "a: 1\na: 2", `line 2: mapping key "a" already defined at line 1`},
		{"keys that collide once they are strings", "1: a\n\"1\": b", `line 2: mapping key "1" already defined at line 1`},
		{"a list as a key", "[a, b]: c", "line 1: a mapping key must be a scalar, found a sequence"},
		{"a mapping as a key", "x:\n  {a: b}: c", "line 2: a mapping key must be a scalar, found a mapping"},
		{"an alias to a list as a key", "a: &k [1]\n*k : b", "line 2: a mapping key must be a scalar, found a sequence"},
		{"a tagged integer that is not one", "i: !!int abc", "cannot decode !!str `abc` as a !!int"},
		{"a tagged integer that is a decimal", "i: !!int 1.5", "cannot decode !!float `1.5` as a !!int"},
		{"a tagged leading-zero integer that is not octal", "i: !!int 089", "cannot decode !!float `089` as a !!int"},
		{"a leading-zero number that is not octal", "o: 089", "line 1: 089 has a leading zero but is not an octal number; quote it to send it as a string"},
		{"a negative leading-zero number that is not octal", "o: -01890", "line 1: -01890 has a leading zero but is not an octal number; quote it to send it as a string"},
		{"an anchored key whose alias is a value JSON cannot carry", "&k .inf: x\nb: *k", "line 1: .inf has no JSON representation; quote it to send it as a string"},
		{"infinity", "f: .inf", "line 1: .inf has no JSON representation; quote it to send it as a string"},
		{"negative infinity in a list", "- 1\n- -.Inf", "line 2: -.Inf has no JSON representation; quote it to send it as a string"},
		{"not a number", "f: .nan", "line 1: .nan has no JSON representation; quote it to send it as a string"},
		{"invalid yaml", "a: [1, 2", "yaml: "},
		{"an error in a later document names the document", "a: 1\n---\nb: 1\nb: 2", "document 2: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := YAMLDocuments([]byte(tc.yaml))
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
