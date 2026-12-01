package main

import (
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
			wantErr:  "data.yaml contains no YAML documents",
		},
		{
			name:     "invalid YAML names the file",
			filename: "data.yaml",
			content:  "a: 1\na: 2\n",
			wantErr:  "data.yaml does not contain valid YAML: ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeAttestationDataFile(t, tc.filename, tc.content)
			data, err := LoadAttestationData(path)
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
		_, err := LoadAttestationData(filepath.Join(t.TempDir(), name))
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}
