package secret

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/config"
)

type fakeOSStore struct {
	name    string
	values  map[string]string
	setArgs []struct {
		name  string
		value []byte
	}
	setErr error
	getErr map[string]error
}

func (f *fakeOSStore) get(name string) (string, error) {
	if err := f.getErr[name]; err != nil {
		return "", err
	}
	v, ok := f.values[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (f *fakeOSStore) set(name string, value []byte) error {
	f.setArgs = append(f.setArgs, struct {
		name  string
		value []byte
	}{name: name, value: append([]byte(nil), value...)})
	return f.setErr
}

func (f *fakeOSStore) where(name string) string {
	if f.name != "" {
		return f.name + " " + name
	}
	return "fake store " + name
}

func TestValidateName(t *testing.T) {
	valid := []string{"a", "abc", "a-b", "a_b", "a.b", "openrouter", "my.secret-1"}
	for _, n := range valid {
		if err := validateName(n); err != nil {
			t.Errorf("validateName(%q) unexpected error: %v", n, err)
		}
	}
	invalid := []string{"", "A", "has space", "slash/name", "UPPER", "name!", "a/b", "白", " leading", "trailing "}
	for _, n := range invalid {
		if err := validateName(n); err == nil {
			t.Errorf("validateName(%q) expected error", n)
		}
	}
}

func TestEnvNameMapping(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{"openrouter", "MUSTER_SECRET_OPENROUTER"},
		{"my-secret", "MUSTER_SECRET_MY_SECRET"},
		{"my.secret", "MUSTER_SECRET_MY_SECRET"},
		{"a-b.c_d", "MUSTER_SECRET_A_B_C_D"},
	}
	for _, tt := range tests {
		if got := envName(tt.name); got != tt.want {
			t.Errorf("envName(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestChainOrderEnvOverridesAll(t *testing.T) {
	dir := t.TempDir()
	// file has value too
	secDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secDir, "token"), []byte("file-val\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	osStore := &fakeOSStore{values: map[string]string{"token": "os-val"}}
	s := &chainStore{
		specs:         map[string]config.SecretSpec{},
		userConfigDir: dir,
		env: func(k string) string {
			if k == "MUSTER_SECRET_TOKEN" {
				return "env-val"
			}
			return ""
		},
		os: osStore,
	}
	v, err := s.Get("token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "env-val" {
		t.Fatalf("got %q, want env-val", v)
	}
	w, err := s.Where("token")
	if err != nil {
		t.Fatalf("Where: %v", err)
	}
	if w != "environment variable MUSTER_SECRET_TOKEN" {
		t.Fatalf("Where: %q", w)
	}
}

func TestChainOrderSpecEnvFirst(t *testing.T) {
	dir := t.TempDir()
	s := &chainStore{
		specs: map[string]config.SecretSpec{
			"token": {Env: "CUSTOM_TOKEN"},
		},
		userConfigDir: dir,
		env: func(k string) string {
			switch k {
			case "CUSTOM_TOKEN":
				return "custom-val"
			case "MUSTER_SECRET_TOKEN":
				return "default-val"
			}
			return ""
		},
		os: &fakeOSStore{values: map[string]string{}},
	}
	v, err := s.Get("token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "custom-val" {
		t.Fatalf("got %q, want custom-val", v)
	}
	w, err := s.Where("token")
	if err != nil {
		t.Fatalf("Where: %v", err)
	}
	if w != "environment variable CUSTOM_TOKEN" {
		t.Fatalf("Where: %q", w)
	}
}

func TestChainOrderOSBeforeFile(t *testing.T) {
	dir := t.TempDir()
	secDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secDir, "token"), []byte("file-val\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &chainStore{
		specs:         map[string]config.SecretSpec{},
		userConfigDir: dir,
		env:           func(string) string { return "" },
		os:            &fakeOSStore{name: "fakeOS", values: map[string]string{"token": "os-val"}},
	}
	v, err := s.Get("token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "os-val" {
		t.Fatalf("got %q, want os-val", v)
	}
	w, err := s.Where("token")
	if err != nil {
		t.Fatalf("Where: %v", err)
	}
	if w != "fakeOS token" {
		t.Fatalf("Where: %q", w)
	}
}

func TestChainFallsBackToFile(t *testing.T) {
	dir := t.TempDir()
	secDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secDir, "token"), []byte("file-val\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &chainStore{
		specs:         map[string]config.SecretSpec{},
		userConfigDir: dir,
		env:           func(string) string { return "" },
		os:            &fakeOSStore{values: map[string]string{}},
	}
	v, err := s.Get("token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "file-val" {
		t.Fatalf("got %q, want file-val", v)
	}
}

func TestNotFoundEverywhere(t *testing.T) {
	dir := t.TempDir()
	s := &chainStore{
		specs:         map[string]config.SecretSpec{},
		userConfigDir: dir,
		env:           func(string) string { return "" },
		os:            &fakeOSStore{values: map[string]string{}},
	}
	_, err := s.Get("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get err = %v, want ErrNotFound", err)
	}
	_, err = s.Where("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Where err = %v, want ErrNotFound", err)
	}
}

func TestNotFoundNoOSStore(t *testing.T) {
	dir := t.TempDir()
	s := &chainStore{
		specs:         map[string]config.SecretSpec{},
		userConfigDir: dir,
		env:           func(string) string { return "" },
		os:            nil,
	}
	_, err := s.Get("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get err = %v, want ErrNotFound", err)
	}
}

func TestInvalidNameRejected(t *testing.T) {
	dir := t.TempDir()
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }}
	for _, name := range []string{"", "BAD", "has space", "../x", "a/b"} {
		if _, err := s.Get(name); err == nil {
			t.Errorf("Get(%q) expected error", name)
		}
		if err := s.Set(name, []byte("v")); err == nil {
			t.Errorf("Set(%q) expected error", name)
		}
		if _, err := s.Where(name); err == nil {
			t.Errorf("Where(%q) expected error", name)
		}
	}
}

func TestFilePermissionRefusalAndAcceptance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file permission bits not enforced on windows")
	}
	dir := t.TempDir()
	secDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(secDir, "token")
	if err := os.WriteFile(path, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }}
	_, err := s.Get("token")
	if err == nil {
		t.Fatal("expected permission error")
	}
	if !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("error should tell user to chmod 600: %v", err)
	}
	// fix perms
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := s.Get("token")
	if err != nil {
		t.Fatalf("Get after chmod: %v", err)
	}
	if v != "secret" {
		t.Fatalf("got %q", v)
	}
}

func TestFileSetCreates0600(t *testing.T) {
	dir := t.TempDir()
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }, os: nil}
	if err := s.Set("mysecret", []byte("value")); err != nil {
		t.Fatalf("Set: %v", err)
	}
	path := filepath.Join(dir, "secrets", "mysecret")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("perm = %04o, want 0600", perm)
		}
		dirInfo, err := os.Stat(filepath.Join(dir, "secrets"))
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("dir perm = %04o, want 0700", perm)
		}
	}
	v, err := s.Get("mysecret")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "value" {
		t.Fatalf("got %q", v)
	}
}

func TestFileGetTrimsNewline(t *testing.T) {
	dir := t.TempDir()
	secDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secDir, "token"), []byte("abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }}
	v, err := s.Get("token")
	if err != nil {
		t.Fatal(err)
	}
	if v != "abc" {
		t.Fatalf("got %q", v)
	}
}

func TestSetUsesOSStoreWhenPresent(t *testing.T) {
	osStore := &fakeOSStore{values: map[string]string{}}
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: t.TempDir(), env: func(string) string { return "" }, os: osStore}
	if err := s.Set("name1", []byte("val")); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if len(osStore.setArgs) != 1 {
		t.Fatalf("setArgs = %d", len(osStore.setArgs))
	}
	if osStore.setArgs[0].name != "name1" || string(osStore.setArgs[0].value) != "val" {
		t.Fatalf("unexpected set args: %+v", osStore.setArgs[0])
	}
}

func TestSetFallsBackToFileWithoutOSStore(t *testing.T) {
	dir := t.TempDir()
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }, os: nil}
	if err := s.Set("name1", []byte("val")); err != nil {
		t.Fatalf("Set: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "secrets", "name1"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "val" {
		t.Fatalf("file content %q", string(b))
	}
}

func TestNoValueLeakInErrors(t *testing.T) {
	const secretValue = "s3cr3t-value"

	t.Run("file permission error", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("permission bits not enforced on windows")
		}
		dir := t.TempDir()
		secDir := filepath.Join(dir, "secrets")
		if err := os.MkdirAll(secDir, 0o700); err != nil {
			t.Fatal(err)
		}
		// file contains the secret but has bad perms; error must not contain the secret
		if err := os.WriteFile(filepath.Join(secDir, "leaky"), []byte(secretValue), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }}
		_, err := s.Get("leaky")
		if err == nil {
			t.Fatal("expected error")
		}
		if strings.Contains(err.Error(), secretValue) {
			t.Fatalf("error contains secret value: %v", err)
		}
	})

	t.Run("command error", func(t *testing.T) {
		// Simulate a command failure whose stderr contains the secret; sanitizer must strip it.
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/c", "echo bad "+secretValue+" 1>&2 & exit 7")
		} else {
			cmd = exec.Command("sh", "-c", "echo bad "+secretValue+" 1>&2; exit 7")
		}
		_, err := cmd.Output()
		if err == nil {
			t.Fatal("expected error")
		}
		sanitized := sanitizeCmdErr("mycmd", err)
		if strings.Contains(sanitized.Error(), secretValue) {
			t.Fatalf("sanitized error contains secret: %v", sanitized)
		}
		if !strings.Contains(sanitized.Error(), "exit status 7") {
			t.Fatalf("sanitized error lost exit code: %v", sanitized)
		}
	})

	t.Run("command not found error", func(t *testing.T) {
		// A not-found message in stderr should be classified as ErrNotFound but not leak value.
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/c", "echo could not be found "+secretValue+" 1>&2 & exit 1")
		} else {
			cmd = exec.Command("sh", "-c", "echo could not be found "+secretValue+" 1>&2; exit 1")
		}
		_, err := cmd.Output()
		if err == nil {
			t.Fatal("expected error")
		}
		sanitized := sanitizeCmdErr("mycmd", err)
		if strings.Contains(sanitized.Error(), secretValue) {
			t.Fatalf("sanitized error contains secret: %v", sanitized)
		}
		if !errors.Is(sanitized, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got: %v", sanitized)
		}
	})

	t.Run("os store command-shaped error", func(t *testing.T) {
		// Simulate a store backend returning an error that went through sanitization.
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/c", "echo "+secretValue+" 1>&2 & exit 1")
		} else {
			cmd = exec.Command("sh", "-c", "echo "+secretValue+" 1>&2; exit 1")
		}
		_, cmdErr := cmd.Output()
		if cmdErr == nil {
			t.Fatal("expected error")
		}
		sanitized := sanitizeCmdErr("tool", cmdErr)
		osStore := &fakeOSStore{values: map[string]string{}, getErr: map[string]error{"k": sanitized}}
		s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: t.TempDir(), env: func(string) string { return "" }, os: osStore}
		_, err := s.Get("k")
		if err == nil {
			t.Fatal("expected error")
		}
		if strings.Contains(err.Error(), secretValue) {
			t.Fatalf("error contains secret: %v", err)
		}
	})
}

func TestReadHiddenNonTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	go func() {
		_, _ = w.Write([]byte("hello\n"))
		_ = w.Close()
	}()
	got, err := ReadHidden(r, nil, "prompt: ")
	if err != nil {
		t.Fatalf("ReadHidden: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("got %q", string(got))
	}
}

func TestReadHiddenCRLF(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	go func() {
		_, _ = w.Write([]byte("hello\r\n"))
		_ = w.Close()
	}()
	got, err := ReadHidden(r, nil, "")
	if err != nil {
		t.Fatalf("ReadHidden: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("got %q", string(got))
	}
}

func TestDefaultChainEnvMapping(t *testing.T) {
	// Use New() with a fake env to test the real constructor's env behavior.
	s := New(nil, t.TempDir(), func(k string) string {
		if k == "MUSTER_SECRET_OPENROUTER" {
			return "tok"
		}
		return ""
	})
	v, err := s.Get("openrouter")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if v != "tok" {
		t.Fatalf("got %q", v)
	}
}

func TestWhereFileSource(t *testing.T) {
	dir := t.TempDir()
	secDir := filepath.Join(dir, "secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(secDir, "token")
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &chainStore{specs: map[string]config.SecretSpec{}, userConfigDir: dir, env: func(string) string { return "" }, os: nil}
	w, err := s.Where("token")
	if err != nil {
		t.Fatal(err)
	}
	if w != "file "+path {
		t.Fatalf("Where = %q", w)
	}
}

func TestWindowsTargetHelper(t *testing.T) {
	if got := windowsTarget(config.SecretSpec{}, "openrouter"); got != "muster:openrouter" {
		t.Fatalf("got %q", got)
	}
	if got := windowsTarget(config.SecretSpec{Target: "custom-target"}, "openrouter"); got != "custom-target" {
		t.Fatalf("got %q", got)
	}
}

func TestKeychainServiceHelper(t *testing.T) {
	if got := keychainService(config.SecretSpec{}, "openrouter"); got != "openrouter" {
		t.Fatalf("got %q", got)
	}
	if got := keychainService(config.SecretSpec{KeychainService: "svc"}, "openrouter"); got != "svc" {
		t.Fatalf("got %q", got)
	}
}

func TestSecretToolServiceHelper(t *testing.T) {
	if got := secretToolService(config.SecretSpec{}, "openrouter"); got != "muster:openrouter" {
		t.Fatalf("got %q", got)
	}
	if got := secretToolService(config.SecretSpec{Service: "svc"}, "openrouter"); got != "svc" {
		t.Fatalf("got %q", got)
	}
}

func TestUTF16Helpers(t *testing.T) {
	// round trip
	encoded := utf16Encode("hello")
	if len(encoded) != 6 { // h e l l o \0
		t.Fatalf("len = %d", len(encoded))
	}
	if encoded[5] != 0 {
		t.Fatalf("not null terminated: %v", encoded)
	}
	decoded := utf16Decode(encoded)
	if decoded != "hello" {
		t.Fatalf("decoded = %q", decoded)
	}
	// with embedded null terminator decoding stops
	decoded2 := utf16Decode([]uint16{'a', 'b', 0, 'c'})
	if decoded2 != "ab" {
		t.Fatalf("decoded2 = %q", decoded2)
	}
	// empty
	empty := utf16Encode("")
	if len(empty) != 1 || empty[0] != 0 {
		t.Fatalf("empty = %v", empty)
	}
	if got := utf16Decode(empty); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestUTF16Ptr(t *testing.T) {
	if p := utf16Ptr(nil); p != nil {
		t.Fatal("expected nil")
	}
	if p := utf16Ptr([]uint16{}); p != nil {
		t.Fatal("expected nil")
	}
	s := []uint16{1, 0}
	p := utf16Ptr(s)
	if p == nil || *p != 1 {
		t.Fatalf("bad ptr: %v", p)
	}
}
