// Package bundle encrypts and decrypts portable secret bundles.
package bundle

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"unicode/utf8"
)

const (
	Format            = "muster-secret-bundle"
	Version           = 1
	DefaultIterations = 600000
	MinIterations     = 100000
	MaxIterations     = 5000000
	MaxFileBytes      = 16 << 20
	MaxPlaintextBytes = 8 << 20
	MaxEntries        = 4096
	MaxValueBytes     = 1 << 20
	MinPassphraseLen  = 12
)

var (
	ErrDecrypt        = errors.New("cannot decrypt secret bundle: wrong passphrase or corrupted file")
	ErrUnsupported    = errors.New("unsupported secret bundle format")
	ErrInvalid        = errors.New("invalid secret bundle")
	ErrWeakPassphrase = errors.New("passphrase must be at least 12 characters")
)

const (
	kdfName       = "pbkdf2-hmac-sha256"
	cipherName    = "aes-256-gcm"
	innerSchema   = 1
	saltSize      = 16
	nonceSize     = 12
	keySize       = 32
	gcmTagSize    = 16
	aadDomain     = "muster-secret-bundle-aad-v1"
	maxEncodedLen = (MaxValueBytes + 2) / 3 * 4
)

var nameRE = regexp.MustCompile(`^[a-z0-9._-]+$`)

// Entry is a single named secret value.
type Entry struct {
	Name  string
	Value []byte
}

type kdfParams struct {
	Name       string `json:"name"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
}

type cipherParams struct {
	Name  string `json:"name"`
	Nonce string `json:"nonce"`
}

type envelope struct {
	Format     string       `json:"format"`
	Version    int          `json:"version"`
	KDF        kdfParams    `json:"kdf"`
	Cipher     cipherParams `json:"cipher"`
	Ciphertext string       `json:"ciphertext"`
}

type innerEnvelope struct {
	Schema  int          `json:"schema"`
	Entries []innerEntry `json:"entries"`
}

type innerEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Encrypt validates inputs, encrypts with production defaults and returns the envelope JSON.
func Encrypt(passphrase []byte, entries []Entry) ([]byte, error) {
	if err := validatePassphrase(passphrase); err != nil {
		return nil, err
	}
	normalized, err := normalizeEntries(entries)
	if err != nil {
		return nil, err
	}

	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("secret bundle: cannot read random source: %w", err)
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("secret bundle: cannot read random source: %w", err)
	}

	return seal(passphrase, normalized, DefaultIterations, salt, nonce)
}

// Decrypt authenticates/decrypts/validates and returns entries sorted by Name.
func Decrypt(passphrase, data []byte) ([]Entry, error) {
	if err := validatePassphrase(passphrase); err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, ErrInvalid
	}

	var env envelope
	if err := decodeStrictJSON(data, &env); err != nil {
		return nil, ErrInvalid
	}
	if env.Format != Format || env.Version != Version || env.KDF.Name != kdfName || env.Cipher.Name != cipherName {
		return nil, ErrUnsupported
	}
	if env.KDF.Iterations < MinIterations || env.KDF.Iterations > MaxIterations {
		return nil, ErrInvalid
	}

	salt, err := decodeBase64(env.KDF.Salt)
	if err != nil || len(salt) != saltSize {
		return nil, ErrInvalid
	}
	nonce, err := decodeBase64(env.Cipher.Nonce)
	if err != nil || len(nonce) != nonceSize {
		return nil, ErrInvalid
	}
	ciphertext, err := decodeBase64(env.Ciphertext)
	if err != nil || len(ciphertext) < gcmTagSize {
		return nil, ErrInvalid
	}

	key, err := deriveKey(passphrase, salt, env.KDF.Iterations)
	if err != nil {
		return nil, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalid
	}

	aad := additionalData(env.Format, env.Version, env.KDF.Name, env.KDF.Iterations, salt, env.Cipher.Name, nonce)
	plaintext, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}

	return decodePlaintext(plaintext)
}

// encryptWith encrypts using explicit KDF parameters. It is used by Encrypt and
// by tests to exercise the format with lower iteration counts or fixed values.
func encryptWith(passphrase []byte, entries []Entry, iterations int, salt, nonce []byte) ([]byte, error) {
	if err := validatePassphrase(passphrase); err != nil {
		return nil, err
	}
	normalized, err := normalizeEntries(entries)
	if err != nil {
		return nil, err
	}
	if iterations < MinIterations || iterations > MaxIterations {
		return nil, ErrInvalid
	}
	if len(salt) != saltSize || len(nonce) != nonceSize {
		return nil, ErrInvalid
	}
	return seal(passphrase, normalized, iterations, salt, nonce)
}

func validatePassphrase(passphrase []byte) error {
	if utf8.RuneCount(passphrase) < MinPassphraseLen {
		return fmt.Errorf("secret bundle: %w", ErrWeakPassphrase)
	}
	return nil
}

func normalizeEntries(entries []Entry) ([]Entry, error) {
	if len(entries) < 1 || len(entries) > MaxEntries {
		return nil, ErrInvalid
	}
	seen := make(map[string]struct{}, len(entries))
	total := 0
	out := make([]Entry, len(entries))
	for i, entry := range entries {
		if !nameRE.MatchString(entry.Name) {
			return nil, ErrInvalid
		}
		if _, ok := seen[entry.Name]; ok {
			return nil, ErrInvalid
		}
		seen[entry.Name] = struct{}{}

		if len(entry.Value) == 0 || len(entry.Value) > MaxValueBytes {
			return nil, ErrInvalid
		}
		if len(entry.Value) > MaxPlaintextBytes-total {
			return nil, ErrInvalid
		}
		total += len(entry.Value)

		value := make([]byte, len(entry.Value))
		copy(value, entry.Value)
		out[i] = Entry{Name: entry.Name, Value: value}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func seal(passphrase []byte, entries []Entry, iterations int, salt, nonce []byte) ([]byte, error) {
	inner := innerEnvelope{
		Schema:  innerSchema,
		Entries: make([]innerEntry, len(entries)),
	}
	for i, entry := range entries {
		inner.Entries[i] = innerEntry{
			Name:  entry.Name,
			Value: base64.StdEncoding.EncodeToString(entry.Value),
		}
	}
	plaintext, err := json.Marshal(inner)
	if err != nil {
		return nil, ErrInvalid
	}

	out, err := sealPlaintext(passphrase, plaintext, iterations, salt, nonce)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxFileBytes {
		return nil, ErrInvalid
	}
	return out, nil
}

// sealPlaintext wraps already-serialized plaintext in an encrypted envelope.
// Tests use it to construct envelopes with malformed inner payloads.
func sealPlaintext(passphrase, plaintext []byte, iterations int, salt, nonce []byte) ([]byte, error) {
	key, err := deriveKey(passphrase, salt, iterations)
	if err != nil {
		return nil, ErrInvalid
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalid
	}

	aad := additionalData(Format, Version, kdfName, iterations, salt, cipherName, nonce)
	ciphertext := gcm.Seal(nil, nonce, plaintext, aad)

	env := envelope{
		Format:  Format,
		Version: Version,
		KDF: kdfParams{
			Name:       kdfName,
			Iterations: iterations,
			Salt:       base64.StdEncoding.EncodeToString(salt),
		},
		Cipher: cipherParams{
			Name:  cipherName,
			Nonce: base64.StdEncoding.EncodeToString(nonce),
		},
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	out, err := json.Marshal(env)
	if err != nil {
		return nil, ErrInvalid
	}
	return out, nil
}

func deriveKey(passphrase, salt []byte, iterations int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, string(passphrase), salt, iterations, keySize)
}

func decodePlaintext(plaintext []byte) ([]Entry, error) {
	var inner innerEnvelope
	if err := decodeStrictJSON(plaintext, &inner); err != nil {
		return nil, ErrInvalid
	}
	if inner.Schema != innerSchema {
		return nil, ErrInvalid
	}
	if len(inner.Entries) < 1 || len(inner.Entries) > MaxEntries {
		return nil, ErrInvalid
	}

	entries := make([]Entry, 0, len(inner.Entries))
	for _, item := range inner.Entries {
		if len(item.Value) > maxEncodedLen {
			return nil, ErrInvalid
		}
		value, err := decodeBase64(item.Value)
		if err != nil {
			return nil, ErrInvalid
		}
		entries = append(entries, Entry{Name: item.Name, Value: value})
	}
	return normalizeEntries(entries)
}

func decodeStrictJSON(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}

func decodeBase64(s string) ([]byte, error) {
	decoded, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, ErrInvalid
	}
	if base64.StdEncoding.EncodeToString(decoded) != s {
		return nil, ErrInvalid
	}
	return decoded, nil
}

func additionalData(format string, version int, kdf string, iterations int, salt []byte, cipherAlg string, nonce []byte) []byte {
	aad := make([]byte, 0, 256)
	aad = appendAADField(aad, aadDomain)
	aad = appendAADField(aad, format)
	aad = appendAADField(aad, strconv.Itoa(version))
	aad = appendAADField(aad, kdf)
	aad = appendAADField(aad, strconv.Itoa(iterations))
	aad = appendAADField(aad, base64.StdEncoding.EncodeToString(salt))
	aad = appendAADField(aad, cipherAlg)
	aad = appendAADField(aad, base64.StdEncoding.EncodeToString(nonce))
	return aad
}

func appendAADField(dst []byte, field string) []byte {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(field)))
	dst = append(dst, length[:]...)
	return append(dst, field...)
}
