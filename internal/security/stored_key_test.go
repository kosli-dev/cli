package security

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
)

// readAsUTF16 is what go-keyring 0.2.9 returns on Windows for a credential
// blob it takes for UTF-16LE text.
func readAsUTF16(blob []byte) string {
	units := make([]uint16, len(blob)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(blob[2*i:])
	}
	return string(utf16.Decode(units))
}

func TestStoredAESKey(t *testing.T) {
	// Not valid UTF-8, and valid UTF-16: the kind of key Windows reads as text.
	rawKey := bytes.Repeat([]byte{0x80, 0x81, 0xe9, 0x00}, 8)
	// As rawKey, with a surrogate pair in it.
	rawKeyWithPair := append([]byte{0x3d, 0xd8, 0x11, 0xdd}, rawKey[4:]...)

	t.Run("an encoded key decodes to the same bytes", func(t *testing.T) {
		key, err := GenerateRandomAESKey()
		require.NoError(t, err)

		decoded, err := DecodeAESKey(EncodeAESKey(key))

		require.NoError(t, err)
		require.Equal(t, key, decoded)
	})

	t.Run("an encoded key is prefixed ASCII text", func(t *testing.T) {
		encoded := EncodeAESKey(rawKey)

		require.True(t, strings.HasPrefix(encoded, "kosli-aes256:"))
		for _, char := range encoded {
			require.Less(t, char, rune(0x80))
			require.Greater(t, char, rune(0x20))
		}
	})

	t.Run("a key stored as raw bytes decodes to those bytes", func(t *testing.T) {
		decoded, err := DecodeAESKey(string(rawKey))

		require.NoError(t, err)
		require.Equal(t, rawKey, decoded)
	})

	for name, key := range map[string][]byte{
		"a raw key read as UTF-16 decodes to the stored bytes":                       rawKey,
		"a raw key with a surrogate pair read as UTF-16 decodes to the stored bytes": rawKeyWithPair,
	} {
		t.Run(name, func(t *testing.T) {
			read := readAsUTF16(key)
			require.NotEqual(t, string(key), read)

			decoded, err := DecodeAESKey(read)

			require.NoError(t, err)
			require.Equal(t, key, decoded)
		})
	}

	t.Run("an encoded key of the wrong length is refused", func(t *testing.T) {
		_, err := DecodeAESKey(EncodeAESKey(rawKey[:16]))

		require.Error(t, err)
	})

	for name, entry := range map[string]string{
		"an entry that is not a key is refused":     "not-a-key",
		"an encoded key that is not base64 refused": "kosli-aes256:!!!not-base64!!!",
		"an empty entry is refused":                 "",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeAESKey(entry)

			require.Error(t, err)
			if entry != "" {
				require.NotContains(t, err.Error(), strings.TrimPrefix(entry, "kosli-aes256:"))
			}
		})
	}
}
