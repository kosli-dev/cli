package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeAttestationDataFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestLoadAttestationData(t *testing.T) {
	for _, tc := range []struct {
		name     string
		filename string
		content  string
		asList   bool
		wantJSON string
		wantErr  string
	}{
		{
			name:     "a .yaml file with one document is sent as that document",
			filename: "data.yaml",
			content:  "name: Jane\nborn: 1990-05-17\n",
			wantJSON: `{"born":"1990-05-17","name":"Jane"}`,
		},
		{
			name:     "YAML numbers beyond float64 precision are sent exactly",
			filename: "data.yaml",
			content:  "i: 123456789012345678901234567890\nf: 0.12345678901234567890\n",
			wantJSON: `{"f":0.12345678901234567890,"i":123456789012345678901234567890}`,
		},
		{
			name:     "a .yml file is YAML too",
			filename: "data.yml",
			content:  "- a\n- b\n",
			wantJSON: `["a","b"]`,
		},
		{
			name:     "the extension is matched case-insensitively",
			filename: "DATA.YAML",
			content:  "name: Jane\n",
			wantJSON: `{"name":"Jane"}`,
		},
		{
			name:     "a .json file takes the JSON path",
			filename: "data.json",
			content:  `{"name": "Jane", "age": 34}`,
			wantJSON: `{"age":34,"name":"Jane"}`,
		},
		{
			name:     "a file with no extension takes the JSON path",
			filename: "data",
			content:  `[1, 2]`,
			wantJSON: `[1,2]`,
		},
		{
			name:     "a JSON integer beyond 2^53 is sent exactly as written",
			filename: "data.json",
			content:  `{"i": 12345678901234567890}`,
			wantJSON: `{"i":12345678901234567890}`,
		},
		{
			name:     "YAML in a file without a YAML extension is not converted",
			filename: "data.txt",
			content:  "name: Jane\n",
			wantErr:  "data.txt does not contain a valid JSON",
		},
		{
			name:     "several YAML documents is an error that names the flag",
			filename: "data.yaml",
			content:  "a: 1\n---\nb: 2\n",
			wantErr:  "data.yaml contains 2 YAML documents. Use --attestation-data-as-list to send them as a list",
		},
		{
			name:     "empty documents are not counted",
			filename: "data.yaml",
			content:  "---\n---\na: 1\n---\n~\n",
			wantJSON: `{"a":1}`,
		},
		{
			name:     "an empty YAML file is an error",
			filename: "data.yaml",
			content:  "",
			wantErr:  "data.yaml contains no YAML documents. Use --attestation-data-as-list to send an empty list",
		},
		{
			name:     "invalid YAML names the file",
			filename: "data.yaml",
			content:  "a: 1\na: 2\n",
			wantErr:  "data.yaml does not contain valid YAML: ",
		},
		{
			name:     "as a list, one YAML document is a list of one",
			filename: "data.yaml",
			content:  "a: 1\n",
			asList:   true,
			wantJSON: `[{"a":1}]`,
		},
		{
			name:     "as a list, several YAML documents are one item each, in file order",
			filename: "data.yaml",
			content:  "b: 2\n---\na: 1\n---\n- x\n",
			asList:   true,
			wantJSON: `[{"b":2},{"a":1},["x"]]`,
		},
		{
			name:     "as a list, empty documents between real ones are dropped",
			filename: "data.yaml",
			content:  "---\n# Source: chart/templates/a.yaml\n---\na: 1\n---\n---\nnull\n---\nb: 2\n---\n",
			asList:   true,
			wantJSON: `[{"a":1},{"b":2}]`,
		},
		{
			name:     "as a list, an empty YAML file is an empty list",
			filename: "data.yaml",
			content:  "",
			asList:   true,
			wantJSON: `[]`,
		},
		{
			name:     "as a list, a top-level YAML sequence is one document and is not unpacked",
			filename: "data.yaml",
			content:  "- a\n- b\n",
			asList:   true,
			wantJSON: `[["a","b"]]`,
		},
		{
			name:     "as a list, a JSON object is wrapped in a list of one",
			filename: "data.json",
			content:  `{"name": "Jane"}`,
			asList:   true,
			wantJSON: `[{"name":"Jane"}]`,
		},
		{
			name:     "as a list, a top-level JSON array is one document and is not unpacked",
			filename: "data.json",
			content:  `[1, 2]`,
			asList:   true,
			wantJSON: `[[1,2]]`,
		},
		{
			name:     "as a list, an empty JSON file is still invalid JSON",
			filename: "data.json",
			content:  "",
			asList:   true,
			wantErr:  "data.json does not contain a valid JSON",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeAttestationDataFile(t, tc.filename, tc.content)
			data, err := LoadAttestationData(path, tc.asList)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			got, err := json.Marshal(data)
			require.NoError(t, err)
			require.Equal(t, tc.wantJSON, string(got))
		})
	}
}

func TestLoadAttestationDataMissingFile(t *testing.T) {
	for _, name := range []string{"missing.yaml", "missing.json"} {
		_, err := LoadAttestationData(filepath.Join(t.TempDir(), name), false)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}

// A published policy reads this exact shape: the documents of the catalog file
// as a root-level list, in file order.
func TestLoadAttestationDataBackstageCatalogAsList(t *testing.T) {
	data, err := LoadAttestationData("testdata/backstage-catalog-info.yaml", true)
	require.NoError(t, err)
	got, err := json.Marshal(data)
	require.NoError(t, err)

	want, err := os.ReadFile("testdata/backstage-catalog-info.expected.json")
	require.NoError(t, err)
	var compact bytes.Buffer
	require.NoError(t, json.Compact(&compact, want))

	// Compared as bytes rather than with JSONEq so that item order, and
	// anything wrapped around the list, fails the test.
	require.Equal(t, sortedKeysJSON(t, compact.Bytes()), string(got))
	require.Equal(t, byte('['), got[0])
}

// sortedKeysJSON re-encodes raw the way encoding/json encodes a decoded
// value: object keys sorted, array order kept.
func sortedKeysJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&value))
	out, err := json.Marshal(value)
	require.NoError(t, err)
	return string(out)
}
