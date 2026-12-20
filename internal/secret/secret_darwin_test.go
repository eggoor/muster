//go:build darwin

package secret

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/config"
)

type fakeRunner struct {
	calls []runCall
	out   []byte
	err   error
}

type runCall struct {
	name  string
	args  []string
	stdin []byte
}

func (f *fakeRunner) run(_ context.Context, name string, args []string, stdin io.Reader) ([]byte, error) {
	var b []byte
	if stdin != nil {
		b, _ = io.ReadAll(stdin)
	}
	f.calls = append(f.calls, runCall{name: name, args: append([]string(nil), args...), stdin: b})
	return f.out, f.err
}

func TestDarwinGetUsesSecurity(t *testing.T) {
	r := &fakeRunner{out: []byte("hunter2\n")}
	s := &darwinStore{
		specs:    map[string]config.SecretSpec{"openrouter": {KeychainService: "opencode-openrouter"}},
		run:      r.run,
		username: func() string { return "alice" },
	}
	v, err := s.get("openrouter")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if v != "hunter2" {
		t.Fatalf("got %q", v)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d", len(r.calls))
	}
	c := r.calls[0]
	if c.name != "security" {
		t.Fatalf("name = %q", c.name)
	}
	want := []string{"find-generic-password", "-s", "opencode-openrouter", "-a", "alice", "-w"}
	if strings.Join(c.args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v, want %v", c.args, want)
	}
}

func TestDarwinGetDefaultService(t *testing.T) {
	r := &fakeRunner{out: []byte("v\n")}
	s := &darwinStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "bob" }}
	_, err := s.get("mykey")
	if err != nil {
		t.Fatal(err)
	}
	c := r.calls[0]
	// service defaults to name
	want := []string{"find-generic-password", "-s", "mykey", "-a", "bob", "-w"}
	if strings.Join(c.args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v, want %v", c.args, want)
	}
}

func TestDarwinNotFoundExit44(t *testing.T) {
	r := &fakeRunner{err: errors.New("security: exit status 44")}
	s := &darwinStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "u" }}
	_, err := s.get("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestDarwinNotFoundCouldNotBeFound(t *testing.T) {
	r := &fakeRunner{err: errors.New("security: could not be found in the keychain")}
	s := &darwinStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "u" }}
	_, err := s.get("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestDarwinSetNeverPassesValueInArgv(t *testing.T) {
	const secretValue = "s3cr3t-value"
	r := &fakeRunner{}
	s := &darwinStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "alice" }}
	if err := s.set("mykey", []byte(secretValue)); err != nil {
		t.Fatalf("set: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d", len(r.calls))
	}
	c := r.calls[0]
	want := []string{"add-generic-password", "-U", "-s", "mykey", "-a", "alice", "-w"}
	if strings.Join(c.args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v, want %v", c.args, want)
	}
	// critical: value must not appear anywhere in argv
	for _, a := range c.args {
		if strings.Contains(a, secretValue) {
			t.Fatalf("argv contains secret value: %v", c.args)
		}
	}
	if strings.Contains(c.name, secretValue) {
		t.Fatalf("command name contains secret value: %q", c.name)
	}
}

func TestDarwinGetArgvNoValue(t *testing.T) {
	r := &fakeRunner{out: []byte("ok\n")}
	s := &darwinStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "alice" }}
	_, _ = s.get("mykey")
	c := r.calls[0]
	for _, a := range c.args {
		if a == "ok" {
			t.Fatalf("argv should not contain secret: %v", c.args)
		}
	}
}
