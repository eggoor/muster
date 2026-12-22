package bundle

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

var testPassphrase = []byte("correct horse battery staple")

func fixedSalt() []byte {
	salt := make([]byte, saltSize)
	for i := range salt {
		salt[i] = byte(i)
	}
	return salt
}

func fixedNonce() []byte {
	nonce := make([]byte, nonceSize)
	for i := range nonce {
		nonce[i] = byte(0x80 + i)
	}
	return nonce
}

func mustEncryptWith(t *testing.T, passphrase []byte, entries []Entry) []byte {
	t.Helper()
	data, err := encryptWith(passphrase, entries, MinIterations, fixedSalt(), fixedNonce())
	if err != nil {
		t.Fatalf("encryptWith failed: %v", err)
	}
	return data
}

func mustDecode(t *testing.T, value string) []byte {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		t.Fatalf("bad base64 in test fixture: %v", err)
	}
	return decoded
}

func entriesEqual(a, b []Entry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || !bytes.Equal(a[i].Value, b[i].Value) {
			return false
		}
	}
	return true
}

func TestRoundTrip(t *testing.T) {
	allBytes := make([]byte, 256)
	for i := range allBytes {
		allBytes[i] = byte(i)
	}

	tests := []struct {
		name       string
		passphrase []byte
		entries    []Entry
		want       []Entry
	}{
		{
			name:       "single string",
			passphrase: testPassphrase,
			entries:    []Entry{{Name: "api.token", Value: []byte("s3cr3t-value")}},
			want:       []Entry{{Name: "api.token", Value: []byte("s3cr3t-value")}},
		},
		{
			name:       "binary value",
			passphrase: testPassphrase,
			entries:    []Entry{{Name: "binary", Value: []byte{0x00, 0x01, 0x02, 0xff, 0xfe, '\n', 0x00}}},
			want:       []Entry{{Name: "binary", Value: []byte{0x00, 0x01, 0x02, 0xff, 0xfe, '\n', 0x00}}},
		},
		{
			name:       "all byte values",
			passphrase: testPassphrase,
			entries:    []Entry{{Name: "bytes.0-255", Value: allBytes}},
			want:       []Entry{{Name: "bytes.0-255", Value: allBytes}},
		},
		{
			name:       "multiple entries sorted",
			passphrase: testPassphrase,
			entries: []Entry{
				{Name: "zeta.secret", Value: []byte("last")},
				{Name: "alpha.secret", Value: []byte("first")},
				{Name: ".middle_1-2", Value: []byte("middle")},
			},
			want: []Entry{
				{Name: ".middle_1-2", Value: []byte("middle")},
				{Name: "alpha.secret", Value: []byte("first")},
				{Name: "zeta.secret", Value: []byte("last")},
			},
		},
		{
			name:       "unicode value and emoji passphrase",
			passphrase: []byte(strings.Repeat("\U0001f510", MinPassphraseLen)),
			entries:    []Entry{{Name: "unicode", Value: []byte("h\u00e9llo \U0001f510")}},
			want:       []Entry{{Name: "unicode", Value: []byte("h\u00e9llo \U0001f510")}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data := mustEncryptWith(t, test.passphrase, test.entries)
			got, err := Decrypt(test.passphrase, data)
			if err != nil {
				t.Fatalf("Decrypt failed: %v", err)
			}
			if !entriesEqual(got, test.want) {
				t.Fatalf("entries mismatch:\ngot  %#v\nwant %#v", got, test.want)
			}
		})
	}
}

func TestProductionDefaults(t *testing.T) {
	entries := []Entry{
		{Name: "z.token", Value: []byte("production-value-z")},
		{Name: "a.key", Value: []byte("production-value-a")},
	}
	data, err := Encrypt(testPassphrase, entries)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if len(data) > MaxFileBytes {
		t.Fatalf("Encrypt output is %d bytes, exceeds MaxFileBytes", len(data))
	}

	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("output is not valid JSON: %v", err)
	}
	if env.Format != Format || env.Version != Version {
		t.Fatalf("unexpected envelope header: %#v", env)
	}
	if env.KDF.Name != kdfName || env.KDF.Iterations != DefaultIterations {
		t.Fatalf("unexpected KDF parameters: %#v", env.KDF)
	}
	if env.Cipher.Name != cipherName {
		t.Fatalf("unexpected cipher: %#v", env.Cipher)
	}
	if got := len(mustDecode(t, env.KDF.Salt)); got != saltSize {
		t.Fatalf("salt length = %d, want %d", got, saltSize)
	}
	if got := len(mustDecode(t, env.Cipher.Nonce)); got != nonceSize {
		t.Fatalf("nonce length = %d, want %d", got, nonceSize)
	}
	if got := len(mustDecode(t, env.Ciphertext)); got < gcmTagSize {
		t.Fatalf("ciphertext length = %d, want at least %d", got, gcmTagSize)
	}

	out := string(data)
	for _, forbidden := range []string{
		string(testPassphrase),
		"z.token",
		"a.key",
		"production-value-z",
		"production-value-a",
		base64.StdEncoding.EncodeToString([]byte("production-value-z")),
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("Encrypt output contains plaintext %q", forbidden)
		}
	}

	got, err := Decrypt(testPassphrase, data)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	want := []Entry{
		{Name: "a.key", Value: []byte("production-value-a")},
		{Name: "z.token", Value: []byte("production-value-z")},
	}
	if !entriesEqual(got, want) {
		t.Fatalf("entries mismatch:\ngot  %#v\nwant %#v", got, want)
	}
}

func TestRandomizedOutput(t *testing.T) {
	entries := []Entry{{Name: "alpha", Value: []byte("same-value")}}
	data1, err := Encrypt(testPassphrase, entries)
	if err != nil {
		t.Fatalf("first Encrypt failed: %v", err)
	}
	data2, err := Encrypt(testPassphrase, entries)
	if err != nil {
		t.Fatalf("second Encrypt failed: %v", err)
	}
	if bytes.Equal(data1, data2) {
		t.Fatal("two encryptions produced identical output")
	}

	var env1, env2 envelope
	if err := json.Unmarshal(data1, &env1); err != nil {
		t.Fatalf("first output is not valid JSON: %v", err)
	}
	if err := json.Unmarshal(data2, &env2); err != nil {
		t.Fatalf("second output is not valid JSON: %v", err)
	}
	if env1.KDF.Salt == env2.KDF.Salt {
		t.Fatal("two encryptions reused the same salt")
	}
	if env1.Cipher.Nonce == env2.Cipher.Nonce {
		t.Fatal("two encryptions reused the same nonce")
	}
	if env1.Ciphertext == env2.Ciphertext {
		t.Fatal("two encryptions produced the same ciphertext")
	}
}

func TestSortingCopyingAndInputNotMutated(t *testing.T) {
	entries := []Entry{
		{Name: "zeta", Value: []byte("z")},
		{Name: "alpha", Value: []byte("a")},
	}
	originalValue := entries[0].Value
	data := mustEncryptWith(t, testPassphrase, entries)

	if entries[0].Name != "zeta" || entries[1].Name != "alpha" {
		t.Fatalf("encryptWith reordered caller slice: %#v", entries)
	}
	if &entries[0].Value[0] != &originalValue[0] || entries[0].Value[0] != 'z' {
		t.Fatalf("encryptWith mutated caller value: %#v", entries[0].Value)
	}
	entries[0].Value[0] = 'X'

	got, err := Decrypt(testPassphrase, data)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	want := []Entry{
		{Name: "alpha", Value: []byte("a")},
		{Name: "zeta", Value: []byte("z")},
	}
	if !entriesEqual(got, want) {
		t.Fatalf("entries mismatch:\ngot  %#v\nwant %#v", got, want)
	}

	norm, err := normalizeEntries([]Entry{
		{Name: "zeta", Value: []byte("z")},
		{Name: "alpha", Value: []byte("a")},
	})
	if err != nil {
		t.Fatalf("normalizeEntries failed: %v", err)
	}
	if norm[0].Name != "alpha" || norm[1].Name != "zeta" {
		t.Fatalf("normalizeEntries did not sort: %#v", norm)
	}
	norm[0].Value[0] = 'Q'
	if string(entries[1].Value) != "a" {
		t.Fatalf("normalizeEntries did not copy value: %q", entries[1].Value)
	}
}

func TestWrongPassphrase(t *testing.T) {
	data := mustEncryptWith(t, testPassphrase, []Entry{{Name: "alpha", Value: []byte("secret-value")}})
	for _, wrong := range [][]byte{
		[]byte("different horse battery staple"),
		[]byte("Correct horse battery staple"),
		[]byte(strings.Repeat("x", MinPassphraseLen)),
	} {
		_, err := Decrypt(wrong, data)
		if !errors.Is(err, ErrDecrypt) {
			t.Fatalf("Decrypt with wrong passphrase: got %v, want ErrDecrypt", err)
		}
		if err != ErrDecrypt {
			t.Fatalf("Decrypt error detail leaked: %v", err)
		}
	}
}

func TestTamperedEnvelope(t *testing.T) {
	baseData := mustEncryptWith(t, testPassphrase, []Entry{
		{Name: "alpha", Value: []byte("alpha-secret-value")},
		{Name: "beta", Value: []byte("beta-secret-value")},
	})
	var baseEnv envelope
	if err := json.Unmarshal(baseData, &baseEnv); err != nil {
		t.Fatalf("cannot parse test envelope: %v", err)
	}
	baseSalt := mustDecode(t, baseEnv.KDF.Salt)
	baseNonce := mustDecode(t, baseEnv.Cipher.Nonce)
	baseCT := mustDecode(t, baseEnv.Ciphertext)

	flip := func(src []byte, index int) []byte {
		out := append([]byte(nil), src...)
		out[index] ^= 0xff
		return out
	}
	b64 := base64.StdEncoding.EncodeToString

	tests := []struct {
		name   string
		mutate func(*envelope)
		want   error
	}{
		{
			name: "ciphertext bit flip",
			mutate: func(env *envelope) {
				env.Ciphertext = b64(flip(baseCT, 0))
			},
			want: ErrDecrypt,
		},
		{
			name: "ciphertext truncated by one byte",
			mutate: func(env *envelope) {
				env.Ciphertext = b64(baseCT[:len(baseCT)-1])
			},
			want: ErrDecrypt,
		},
		{
			name: "nonce bit flip",
			mutate: func(env *envelope) {
				env.Cipher.Nonce = b64(flip(baseNonce, len(baseNonce)-1))
			},
			want: ErrDecrypt,
		},
		{
			name: "salt bit flip",
			mutate: func(env *envelope) {
				env.KDF.Salt = b64(flip(baseSalt, 0))
			},
			want: ErrDecrypt,
		},
		{
			name: "iterations changed within range",
			mutate: func(env *envelope) {
				env.KDF.Iterations = MinIterations + 1
			},
			want: ErrDecrypt,
		},
		{
			name: "iterations below minimum",
			mutate: func(env *envelope) {
				env.KDF.Iterations = MinIterations - 1
			},
			want: ErrInvalid,
		},
		{
			name: "iterations zero",
			mutate: func(env *envelope) {
				env.KDF.Iterations = 0
			},
			want: ErrInvalid,
		},
		{
			name: "iterations negative",
			mutate: func(env *envelope) {
				env.KDF.Iterations = -1
			},
			want: ErrInvalid,
		},
		{
			name: "iterations above maximum",
			mutate: func(env *envelope) {
				env.KDF.Iterations = MaxIterations + 1
			},
			want: ErrInvalid,
		},
		{
			name: "format changed",
			mutate: func(env *envelope) {
				env.Format = "other-bundle"
			},
			want: ErrUnsupported,
		},
		{
			name: "format empty",
			mutate: func(env *envelope) {
				env.Format = ""
			},
			want: ErrUnsupported,
		},
		{
			name: "version changed",
			mutate: func(env *envelope) {
				env.Version = Version + 1
			},
			want: ErrUnsupported,
		},
		{
			name: "version zero",
			mutate: func(env *envelope) {
				env.Version = 0
			},
			want: ErrUnsupported,
		},
		{
			name: "kdf unsupported",
			mutate: func(env *envelope) {
				env.KDF.Name = "scrypt"
			},
			want: ErrUnsupported,
		},
		{
			name: "kdf empty",
			mutate: func(env *envelope) {
				env.KDF.Name = ""
			},
			want: ErrUnsupported,
		},
		{
			name: "cipher unsupported",
			mutate: func(env *envelope) {
				env.Cipher.Name = "chacha20-poly1305"
			},
			want: ErrUnsupported,
		},
		{
			name: "cipher empty",
			mutate: func(env *envelope) {
				env.Cipher.Name = ""
			},
			want: ErrUnsupported,
		},
		{
			name: "salt invalid base64",
			mutate: func(env *envelope) {
				env.KDF.Salt = "!!!not-base64!!!"
			},
			want: ErrInvalid,
		},
		{
			name: "salt empty",
			mutate: func(env *envelope) {
				env.KDF.Salt = ""
			},
			want: ErrInvalid,
		},
		{
			name: "salt too short",
			mutate: func(env *envelope) {
				env.KDF.Salt = b64(make([]byte, saltSize-1))
			},
			want: ErrInvalid,
		},
		{
			name: "salt too long",
			mutate: func(env *envelope) {
				env.KDF.Salt = b64(make([]byte, saltSize+1))
			},
			want: ErrInvalid,
		},
		{
			name: "nonce invalid base64",
			mutate: func(env *envelope) {
				env.Cipher.Nonce = "***"
			},
			want: ErrInvalid,
		},
		{
			name: "nonce too short",
			mutate: func(env *envelope) {
				env.Cipher.Nonce = b64(make([]byte, nonceSize-1))
			},
			want: ErrInvalid,
		},
		{
			name: "nonce too long",
			mutate: func(env *envelope) {
				env.Cipher.Nonce = b64(make([]byte, nonceSize+1))
			},
			want: ErrInvalid,
		},
		{
			name: "ciphertext invalid base64",
			mutate: func(env *envelope) {
				env.Ciphertext = "***"
			},
			want: ErrInvalid,
		},
		{
			name: "ciphertext empty",
			mutate: func(env *envelope) {
				env.Ciphertext = ""
			},
			want: ErrInvalid,
		},
		{
			name: "ciphertext shorter than tag",
			mutate: func(env *envelope) {
				env.Ciphertext = b64(make([]byte, gcmTagSize-1))
			},
			want: ErrInvalid,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := baseEnv
			test.mutate(&env)
			data, err := json.Marshal(env)
			if err != nil {
				t.Fatalf("cannot marshal mutated envelope: %v", err)
			}
			_, err = Decrypt(testPassphrase, data)
			if !errors.Is(err, test.want) {
				t.Fatalf("Decrypt error = %v, want %v", err, test.want)
			}
			for _, forbidden := range []string{string(testPassphrase), "alpha-secret-value", "beta-secret-value"} {
				if err != nil && strings.Contains(err.Error(), forbidden) {
					t.Fatalf("error contains secret %q: %v", forbidden, err)
				}
			}
		})
	}
}

func TestInvalidOuterJSON(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	baseEnv := envelope{
		Format:  Format,
		Version: Version,
		KDF: kdfParams{
			Name:       kdfName,
			Iterations: MinIterations,
			Salt:       b64(make([]byte, saltSize)),
		},
		Cipher: cipherParams{
			Name:  cipherName,
			Nonce: b64(make([]byte, nonceSize)),
		},
		Ciphertext: b64(make([]byte, gcmTagSize)),
	}
	baseJSON, err := json.Marshal(baseEnv)
	if err != nil {
		t.Fatalf("cannot marshal base envelope: %v", err)
	}
	baseString := string(baseJSON)

	mapJSON := func(mutate func(map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal(baseJSON, &m); err != nil {
			t.Fatalf("cannot unmarshal base map: %v", err)
		}
		mutate(m)
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("cannot marshal mutated map: %v", err)
		}
		return data
	}

	tests := []struct {
		name string
		data func() []byte
		want error
	}{
		{name: "nil input", data: func() []byte { return nil }, want: ErrInvalid},
		{name: "empty input", data: func() []byte { return []byte{} }, want: ErrInvalid},
		{name: "whitespace only", data: func() []byte { return []byte(" \n\t ") }, want: ErrInvalid},
		{name: "not JSON", data: func() []byte { return []byte("not json") }, want: ErrInvalid},
		{name: "JSON array", data: func() []byte { return []byte("[]") }, want: ErrInvalid},
		{name: "JSON string", data: func() []byte { return []byte(`"hello"`) }, want: ErrInvalid},
		{name: "JSON number", data: func() []byte { return []byte("42") }, want: ErrInvalid},
		{name: "JSON null", data: func() []byte { return []byte("null") }, want: ErrInvalid},
		{
			name: "truncated JSON",
			data: func() []byte { return []byte(baseString[:len(baseString)-1]) },
			want: ErrInvalid,
		},
		{
			name: "trailing JSON object",
			data: func() []byte { return []byte(baseString + "{}") },
			want: ErrInvalid,
		},
		{
			name: "trailing garbage",
			data: func() []byte { return []byte(baseString + " x") },
			want: ErrInvalid,
		},
		{
			name: "trailing whitespace accepted",
			data: func() []byte { return []byte(baseString + " \n\t") },
			want: ErrDecrypt,
		},
		{
			name: "unknown outer field",
			data: func() []byte {
				return []byte(strings.TrimSuffix(baseString, "}") + `,"unknown":1}`)
			},
			want: ErrInvalid,
		},
		{
			name: "unknown kdf field",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"kdf":{`, `"kdf":{"unknown":1,`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "unknown cipher field",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"cipher":{`, `"cipher":{"unknown":1,`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "missing format",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m, "format") })
			},
			want: ErrUnsupported,
		},
		{
			name: "missing version",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m, "version") })
			},
			want: ErrUnsupported,
		},
		{
			name: "missing kdf",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m, "kdf") })
			},
			want: ErrUnsupported,
		},
		{
			name: "missing cipher",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m, "cipher") })
			},
			want: ErrUnsupported,
		},
		{
			name: "missing ciphertext",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m, "ciphertext") })
			},
			want: ErrInvalid,
		},
		{
			name: "missing kdf name",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m["kdf"].(map[string]any), "name") })
			},
			want: ErrUnsupported,
		},
		{
			name: "missing kdf iterations",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m["kdf"].(map[string]any), "iterations") })
			},
			want: ErrInvalid,
		},
		{
			name: "missing kdf salt",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m["kdf"].(map[string]any), "salt") })
			},
			want: ErrInvalid,
		},
		{
			name: "missing cipher name",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m["cipher"].(map[string]any), "name") })
			},
			want: ErrUnsupported,
		},
		{
			name: "missing cipher nonce",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { delete(m["cipher"].(map[string]any), "nonce") })
			},
			want: ErrInvalid,
		},
		{
			name: "wrong format",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { m["format"] = "something-else" })
			},
			want: ErrUnsupported,
		},
		{
			name: "unsupported version",
			data: func() []byte {
				return mapJSON(func(m map[string]any) { m["version"] = 2 })
			},
			want: ErrUnsupported,
		},
		{
			name: "version wrong type",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"version":1`, `"version":"1"`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "iterations fractional",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"iterations":100000`, `"iterations":100000.5`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "iterations wrong type",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"iterations":100000`, `"iterations":"100000"`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "iterations overflow",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"iterations":100000`, `"iterations":1000000000000000000000`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "iterations null",
			data: func() []byte {
				return []byte(strings.Replace(baseString, `"iterations":100000`, `"iterations":null`, 1))
			},
			want: ErrInvalid,
		},
		{
			name: "file too large",
			data: func() []byte { return make([]byte, MaxFileBytes+1) },
			want: ErrInvalid,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Decrypt(testPassphrase, test.data())
			if !errors.Is(err, test.want) {
				t.Fatalf("Decrypt error = %v, want %v", err, test.want)
			}
			if err != nil && strings.Contains(err.Error(), string(testPassphrase)) {
				t.Fatalf("error contains passphrase: %v", err)
			}
		})
	}
}

func TestDecryptInvalidInnerPayload(t *testing.T) {
	const marker = "TOPSECRETMARKER"

	tests := []struct {
		name string
		raw  string
	}{
		{name: "malformed JSON", raw: `{"schema":1`},
		{
			name: "trailing JSON",
			raw:  `{"schema":1,"entries":[{"name":"a","value":"QQ=="}]}{}`,
		},
		{
			name: "unknown top-level field",
			raw:  `{"schema":1,"entries":[{"name":"a","value":"QQ=="}],"` + marker + `":1}`,
		},
		{
			name: "unknown entry field",
			raw:  `{"schema":1,"entries":[{"name":"` + marker + `","value":"QQ==","` + marker + `":1}]}`,
		},
		{
			name: "wrong schema",
			raw:  `{"schema":2,"entries":[{"name":"a","value":"QQ=="}]}`,
		},
		{
			name: "missing entries",
			raw:  `{"schema":1}`,
		},
		{
			name: "empty entries",
			raw:  `{"schema":1,"entries":[]}`,
		},
		{
			name: "duplicate names",
			raw:  `{"schema":1,"entries":[{"name":"` + marker + `","value":"QQ=="},{"name":"` + marker + `","value":"Qg=="}]}`,
		},
		{
			name: "invalid name",
			raw:  `{"schema":1,"entries":[{"name":"` + marker + `","value":"QQ=="}]}`,
		},
		{
			name: "empty value",
			raw:  `{"schema":1,"entries":[{"name":"a","value":""}]}`,
		},
		{
			name: "invalid base64 value",
			raw:  `{"schema":1,"entries":[{"name":"a","value":"` + marker + `!!!"}]}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := sealPlaintext(testPassphrase, []byte(test.raw), MinIterations, fixedSalt(), fixedNonce())
			if err != nil {
				t.Fatalf("sealPlaintext failed: %v", err)
			}
			_, err = Decrypt(testPassphrase, data)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Decrypt error = %v, want ErrInvalid", err)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatalf("error contains inner payload marker: %v", err)
			}
			if strings.Contains(err.Error(), string(testPassphrase)) {
				t.Fatalf("error contains passphrase: %v", err)
			}
		})
	}
}

func TestDecodePlaintextInvalid(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	validEntry := innerEntry{Name: "alpha", Value: b64([]byte("value"))}

	makeEntries := func(n int) []innerEntry {
		entries := make([]innerEntry, n)
		for i := range entries {
			entries[i] = innerEntry{Name: fmt.Sprintf("key.%04d", i), Value: "eA=="}
		}
		return entries
	}
	encodeInner := func(inner innerEnvelope) []byte {
		data, err := json.Marshal(inner)
		if err != nil {
			t.Fatalf("cannot marshal inner envelope: %v", err)
		}
		return data
	}

	oversizedValue := encodeInner(innerEnvelope{
		Schema: innerSchema,
		Entries: []innerEntry{{
			Name:  "alpha",
			Value: b64(make([]byte, MaxValueBytes+1)),
		}},
	})

	tests := []struct {
		name string
		raw  []byte
	}{
		{name: "nil", raw: nil},
		{name: "malformed", raw: []byte(`{"schema":1`)},
		{name: "trailing JSON", raw: []byte(`{"schema":1,"entries":[{"name":"alpha","value":"QQ=="}]}{}`)},
		{name: "unknown top field", raw: []byte(`{"schema":1,"entries":[{"name":"alpha","value":"QQ=="}],"extra":1}`)},
		{name: "unknown entry field", raw: []byte(`{"schema":1,"entries":[{"name":"alpha","value":"QQ==","extra":1}]}`)},
		{name: "wrong schema zero", raw: encodeInner(innerEnvelope{Schema: 0, Entries: []innerEntry{validEntry}})},
		{name: "wrong schema two", raw: encodeInner(innerEnvelope{Schema: 2, Entries: []innerEntry{validEntry}})},
		{name: "nil entries", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: nil})},
		{name: "empty entries", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{}})},
		{name: "too many entries", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: makeEntries(MaxEntries + 1)})},
		{name: "invalid name uppercase", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "Alpha", Value: "QQ=="}}})},
		{name: "invalid name space", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "al pha", Value: "QQ=="}}})},
		{name: "invalid name empty", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "", Value: "QQ=="}}})},
		{name: "duplicate names", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{validEntry, validEntry}})},
		{name: "empty value", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "alpha", Value: ""}}})},
		{name: "invalid base64 value", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "alpha", Value: "!!!"}}})},
		{name: "noncanonical base64 value", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "alpha", Value: "eB=="}}})},
		{name: "whitespace base64 value", raw: encodeInner(innerEnvelope{Schema: innerSchema, Entries: []innerEntry{{Name: "alpha", Value: "eA==\n"}}})},
		{name: "oversized value", raw: oversizedValue},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := decodePlaintext(test.raw)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("decodePlaintext error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestValidationBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		entries func() []Entry
		wantErr error
	}{
		{
			name:    "no entries",
			entries: func() []Entry { return nil },
			wantErr: ErrInvalid,
		},
		{
			name:    "one entry",
			entries: func() []Entry { return []Entry{{Name: "a", Value: []byte{1}}} },
		},
		{
			name: "max entries",
			entries: func() []Entry {
				entries := make([]Entry, MaxEntries)
				for i := range entries {
					entries[i] = Entry{Name: fmt.Sprintf("k%04d", i), Value: []byte{1}}
				}
				return entries
			},
		},
		{
			name: "too many entries",
			entries: func() []Entry {
				entries := make([]Entry, MaxEntries+1)
				for i := range entries {
					entries[i] = Entry{Name: fmt.Sprintf("k%04d", i), Value: []byte{1}}
				}
				return entries
			},
			wantErr: ErrInvalid,
		},
		{
			name:    "value at max size",
			entries: func() []Entry { return []Entry{{Name: "a", Value: make([]byte, MaxValueBytes)}} },
		},
		{
			name:    "value over max size",
			entries: func() []Entry { return []Entry{{Name: "a", Value: make([]byte, MaxValueBytes+1)}} },
			wantErr: ErrInvalid,
		},
		{
			name: "total at max size",
			entries: func() []Entry {
				value := make([]byte, MaxValueBytes)
				entries := make([]Entry, MaxPlaintextBytes/MaxValueBytes)
				for i := range entries {
					entries[i] = Entry{Name: fmt.Sprintf("s%d", i), Value: value}
				}
				return entries
			},
		},
		{
			name: "total over max size",
			entries: func() []Entry {
				value := make([]byte, MaxValueBytes)
				entries := make([]Entry, 0, MaxPlaintextBytes/MaxValueBytes+1)
				for i := 0; i < MaxPlaintextBytes/MaxValueBytes; i++ {
					entries = append(entries, Entry{Name: fmt.Sprintf("s%d", i), Value: value})
				}
				entries = append(entries, Entry{Name: "extra", Value: []byte{1}})
				return entries
			},
			wantErr: ErrInvalid,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := normalizeEntries(test.entries())
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("normalizeEntries error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

func TestNameRules(t *testing.T) {
	valid := []string{
		"a", "0", "-", "_", ".", "..",
		"abc123", "a.b_c-d", ".hidden", "0-9.a_z",
	}
	for _, name := range valid {
		t.Run("valid_"+name, func(t *testing.T) {
			if _, err := normalizeEntries([]Entry{{Name: name, Value: []byte("v")}}); err != nil {
				t.Fatalf("normalizeEntries rejected valid name %q: %v", name, err)
			}
		})
	}

	invalid := []string{
		"", "A", "Abc", "a b", "a/b", "a\\b", "a:b", "a@b", "a+b", "a=b",
		"a\nb", "a\tb", "caf\u00e9", "a\x00b",
	}
	for _, name := range invalid {
		t.Run("invalid_"+fmt.Sprintf("%q", name), func(t *testing.T) {
			if _, err := normalizeEntries([]Entry{{Name: name, Value: []byte("v")}}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("normalizeEntries accepted invalid name %q: %v", name, err)
			}
		})
	}
}

func TestPassphraseRules(t *testing.T) {
	tests := []struct {
		name       string
		passphrase []byte
		weak       bool
	}{
		{name: "nil", passphrase: nil, weak: true},
		{name: "empty", passphrase: []byte{}, weak: true},
		{name: "11 ASCII", passphrase: []byte("12345678901"), weak: true},
		{name: "4 emoji many bytes", passphrase: []byte(strings.Repeat("\U0001f510", 4)), weak: true},
		{name: "11 emoji", passphrase: []byte(strings.Repeat("\U0001f510", 11)), weak: true},
		{name: "11 invalid UTF-8 bytes", passphrase: bytes.Repeat([]byte{0xff}, 11), weak: true},
		{name: "12 ASCII", passphrase: []byte("123456789012"), weak: false},
		{name: "12 emoji", passphrase: []byte(strings.Repeat("\U0001f510", 12)), weak: false},
		{name: "11 ASCII plus accented", passphrase: []byte("12345678901\u00e9"), weak: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validatePassphrase(test.passphrase)
			if test.weak {
				if !errors.Is(err, ErrWeakPassphrase) {
					t.Fatalf("validatePassphrase error = %v, want ErrWeakPassphrase", err)
				}
				if test.passphrase != nil && len(test.passphrase) > 0 &&
					strings.Contains(err.Error(), string(test.passphrase)) {
					t.Fatalf("error contains passphrase: %v", err)
				}

				if _, err := Encrypt(test.passphrase, []Entry{{Name: "a", Value: []byte("v")}}); !errors.Is(err, ErrWeakPassphrase) {
					t.Fatalf("Encrypt error = %v, want ErrWeakPassphrase", err)
				}
				if _, err := Decrypt(test.passphrase, []byte("not json")); !errors.Is(err, ErrWeakPassphrase) {
					t.Fatalf("Decrypt error = %v, want ErrWeakPassphrase", err)
				}
			} else if err != nil {
				t.Fatalf("validatePassphrase rejected valid passphrase: %v", err)
			}
		})
	}
}

func TestEncryptInvalidEntries(t *testing.T) {
	const marker = "SECRETMARKER"
	bigValue := make([]byte, MaxValueBytes)
	totalOver := make([]Entry, 0, MaxPlaintextBytes/MaxValueBytes+1)
	for i := 0; i < MaxPlaintextBytes/MaxValueBytes; i++ {
		totalOver = append(totalOver, Entry{Name: fmt.Sprintf("s%d", i), Value: bigValue})
	}
	totalOver = append(totalOver, Entry{Name: "extra", Value: []byte{1}})

	tests := []struct {
		name    string
		entries func() []Entry
	}{
		{name: "nil entries", entries: func() []Entry { return nil }},
		{name: "empty entries", entries: func() []Entry { return []Entry{} }},
		{
			name: "too many entries",
			entries: func() []Entry {
				entries := make([]Entry, MaxEntries+1)
				for i := range entries {
					entries[i] = Entry{Name: fmt.Sprintf("k%d", i), Value: []byte{1}}
				}
				return entries
			},
		},
		{
			name:    "empty name",
			entries: func() []Entry { return []Entry{{Name: "", Value: []byte(marker)}} },
		},
		{
			name:    "uppercase name",
			entries: func() []Entry { return []Entry{{Name: "Bad" + marker, Value: []byte(marker)}} },
		},
		{
			name:    "space in name",
			entries: func() []Entry { return []Entry{{Name: "bad name", Value: []byte(marker)}} },
		},
		{
			name:    "slash in name",
			entries: func() []Entry { return []Entry{{Name: "bad/name", Value: []byte(marker)}} },
		},
		{
			name: "duplicate names",
			entries: func() []Entry {
				return []Entry{
					{Name: "dup" + marker, Value: []byte(marker)},
					{Name: "dup" + marker, Value: []byte(marker)},
				}
			},
		},
		{
			name:    "empty value",
			entries: func() []Entry { return []Entry{{Name: "alpha", Value: []byte{}}} },
		},
		{
			name:    "nil value",
			entries: func() []Entry { return []Entry{{Name: "alpha", Value: nil}} },
		},
		{
			name:    "oversized value",
			entries: func() []Entry { return []Entry{{Name: "alpha", Value: make([]byte, MaxValueBytes+1)}} },
		},
		{
			name:    "total plaintext over limit",
			entries: func() []Entry { return totalOver },
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			data, err := Encrypt(testPassphrase, test.entries())
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Encrypt error = %v, want ErrInvalid", err)
			}
			if data != nil {
				t.Fatalf("Encrypt returned data on error: %d bytes", len(data))
			}
			for _, forbidden := range []string{string(testPassphrase), marker} {
				if strings.Contains(err.Error(), forbidden) {
					t.Fatalf("error contains secret %q: %v", forbidden, err)
				}
			}
		})
	}
}

func TestFixedCompatibilityVector(t *testing.T) {
	const expected = `{"format":"muster-secret-bundle","version":1,"kdf":{"name":"pbkdf2-hmac-sha256","iterations":100000,"salt":"AAECAwQFBgcICQoLDA0ODw=="},"cipher":{"name":"aes-256-gcm","nonce":"gIGCg4SFhoeIiYqL"},"ciphertext":"UtHoF7Kq8BqsR9sTSYTvzRcWHPFP6da+HynggCC7mIviNWq6UmSdJJy3H0dz+FpS14igIpyimdp47+QsOvcROpf/kgTYn+CFojRehoF6YL2HhD34n1Mnos0nbBREW8kSb72dxYaRTek3r05JV4gvWCaf9iSsSiI8g5JKgaVB3ORK36nwmsO25KGfngUI6X4="}`
	entries := []Entry{
		{Name: "beta.value", Value: []byte{0x00, 0x01, 0x02, 0xfe, 0xff}},
		{Name: "alpha.value", Value: []byte("fixed-vector-secret")},
	}

	got, err := encryptWith(
		[]byte("vector-passphrase-123"),
		entries,
		MinIterations,
		fixedSalt(),
		fixedNonce(),
	)
	if err != nil {
		t.Fatalf("encryptWith failed: %v", err)
	}
	if string(got) != expected {
		t.Fatalf("compatibility vector mismatch:\ngot  %s\nwant %s", got, expected)
	}

	decrypted, err := Decrypt([]byte("vector-passphrase-123"), []byte(expected))
	if err != nil {
		t.Fatalf("Decrypt of compatibility vector failed: %v", err)
	}
	want := []Entry{
		{Name: "alpha.value", Value: []byte("fixed-vector-secret")},
		{Name: "beta.value", Value: []byte{0x00, 0x01, 0x02, 0xfe, 0xff}},
	}
	if !entriesEqual(decrypted, want) {
		t.Fatalf("compatibility vector entries mismatch:\ngot  %#v\nwant %#v", decrypted, want)
	}
}

func TestNoSecretsInOutputOrErrors(t *testing.T) {
	passphrase := []byte("super-secret-passphrase-xyz")
	secretName := "my.secret-token"
	secretValue := []byte("TOP-SECRET-VALUE-ALPHA-12345")
	entries := []Entry{{Name: secretName, Value: secretValue}}

	data, err := encryptWith(passphrase, entries, MinIterations, fixedSalt(), fixedNonce())
	if err != nil {
		t.Fatalf("encryptWith failed: %v", err)
	}
	out := string(data)
	for _, forbidden := range []string{
		string(passphrase),
		secretName,
		string(secretValue),
		base64.StdEncoding.EncodeToString(secretValue),
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("encrypted output contains plaintext %q", forbidden)
		}
	}

	const weakSecret = "weaksecret9"
	errorCases := []struct {
		name      string
		run       func() error
		forbidden []string
	}{
		{
			name: "weak passphrase encrypt",
			run: func() error {
				_, err := Encrypt([]byte(weakSecret), entries)
				return err
			},
			forbidden: []string{weakSecret, secretName, string(secretValue)},
		},
		{
			name: "weak passphrase decrypt",
			run: func() error {
				_, err := Decrypt([]byte(weakSecret), data)
				return err
			},
			forbidden: []string{weakSecret, secretName, string(secretValue)},
		},
		{
			name: "invalid name encrypt",
			run: func() error {
				_, err := Encrypt(passphrase, []Entry{{Name: "BAD_SECRET_NAME", Value: secretValue}})
				return err
			},
			forbidden: []string{"BAD_SECRET_NAME", string(secretValue), string(passphrase)},
		},
		{
			name: "duplicate name encrypt",
			run: func() error {
				_, err := Encrypt(passphrase, []Entry{
					{Name: secretName, Value: secretValue},
					{Name: secretName, Value: []byte("another-secret-value")},
				})
				return err
			},
			forbidden: []string{secretName, string(secretValue), "another-secret-value"},
		},
		{
			name: "oversized value encrypt",
			run: func() error {
				value := bytes.Repeat([]byte{0x42}, MaxValueBytes+1)
				_, err := Encrypt(passphrase, []Entry{{Name: secretName, Value: value}})
				return err
			},
			forbidden: []string{secretName, string(secretValue), string(passphrase)},
		},
		{
			name: "wrong passphrase decrypt",
			run: func() error {
				_, err := Decrypt([]byte("wrong-secret-passphrase-abc"), data)
				return err
			},
			forbidden: []string{
				"wrong-secret-passphrase-abc", string(passphrase), secretName, string(secretValue),
			},
		},
		{
			name: "corrupted ciphertext decrypt",
			run: func() error {
				corrupted := append([]byte(nil), data...)
				corrupted[len(corrupted)-3] = 'A'
				if corrupted[len(corrupted)-3] == data[len(data)-3] {
					corrupted[len(corrupted)-3] = 'B'
				}
				_, err := Decrypt(passphrase, corrupted)
				return err
			},
			forbidden: []string{string(passphrase), secretName, string(secretValue)},
		},
	}

	for _, test := range errorCases {
		t.Run(test.name, func(t *testing.T) {
			err := test.run()
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, forbidden := range test.forbidden {
				if strings.Contains(err.Error(), forbidden) {
					t.Fatalf("error contains secret %q: %v", forbidden, err)
				}
			}
		})
	}
}
