package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"

	keyring "github.com/zalando/go-keyring"
)

const CredentialsStoreService = "KosliCLIService"

// aesKeySize is the length in bytes of an AES-256 key.
const aesKeySize = 32

// storedKeyPrefix marks a key stored as base64 text. A credentials store is
// free to read a secret as text and decode it again, so only text is sure to
// come back as it was stored.
const storedKeyPrefix = "kosli-aes256:"

// ErrUnreadableKey reports that a credentials store entry does not hold an
// encryption key. It says nothing of the entry, which may be a secret.
var ErrUnreadableKey = errors.New("the stored encryption key cannot be read")

func GenerateRandomAESKey() ([]byte, error) {
	key := make([]byte, aesKeySize)
	_, err := rand.Read(key)
	if err != nil {
		return nil, err
	}
	return key, nil
}

// EncodeAESKey returns key as the text it is kept as in the credentials store.
func EncodeAESKey(key []byte) string {
	return storedKeyPrefix + base64.StdEncoding.EncodeToString(key)
}

// DecodeAESKey returns the key a credentials store entry holds. It also reads
// an entry holding the key's raw bytes, which is how the CLI stored a key
// before it stored text.
func DecodeAESKey(stored string) ([]byte, error) {
	if encoded, ok := strings.CutPrefix(stored, storedKeyPrefix); ok {
		key, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(key) != aesKeySize {
			return nil, ErrUnreadableKey
		}
		return key, nil
	}
	if len(stored) == aesKeySize {
		return []byte(stored), nil
	}
	// On Windows, go-keyring from v0.2.9 returns raw bytes that are valid
	// UTF-16LE as the text they spell. Encoding the text restores the bytes.
	key := make([]byte, 0, aesKeySize)
	for _, unit := range utf16.Encode([]rune(stored)) {
		key = binary.LittleEndian.AppendUint16(key, unit)
	}
	if len(key) != aesKeySize {
		return nil, ErrUnreadableKey
	}
	return key, nil
}

func AESEncrypt(input string, key []byte) ([]byte, error) {
	inputBytes := []byte(input)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	ciphertext := make([]byte, aes.BlockSize+len(inputBytes))
	iv := ciphertext[:aes.BlockSize]
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return nil, err
	}

	stream := cipher.NewCTR(block, iv)
	stream.XORKeyStream(ciphertext[aes.BlockSize:], inputBytes)

	return ciphertext, nil
}

func AESDecrypt(ciphertext, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	if len(ciphertext) < aes.BlockSize {
		return nil, fmt.Errorf("ciphertext too short")
	}
	iv := ciphertext[:aes.BlockSize]
	ciphertext = ciphertext[aes.BlockSize:]

	stream := cipher.NewCTR(block, iv)
	stream.XORKeyStream(ciphertext, ciphertext)

	return ciphertext, nil
}

func GetSecretFromCredentialsStore(secretName string) (string, error) {
	secret, err := keyring.Get(CredentialsStoreService, secretName)
	if err != nil {
		return "", err
	}
	return secret, nil
}

func SetSecretInCredentialsStore(secretName, secretValue string) error {
	return keyring.Set(CredentialsStoreService, secretName, secretValue)
}

func DeleteSecretFromCredentialsStore(secretName string) error {
	return keyring.Delete(CredentialsStoreService, secretName)
}
