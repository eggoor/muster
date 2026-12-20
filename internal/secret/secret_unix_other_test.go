//go:build !windows && !darwin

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

func TestSecretToolGetUsesLookup(t *testing.T) {
	r := &fakeRunner{out: []byte("hunter2\n")}
	s := &secretToolStore{
		specs:    map[string]config.SecretSpec{"openrouter": {Service: "opencode-openrouter"}},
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
	c := r.calls[0]
	want := []string{"lookup", "service", "opencode-openrouter", "account", "alice"}
	if strings.Join(c.args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v, want %v", c.args, want)
	}
}

func TestSecretToolDefaultService(t *testing.T) {
	r := &fakeRunner{out: []byte("v\n")}
	s := &secretToolStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "bob" }}
	_, err := s.get("mykey")
	if err != nil {
		t.Fatal(err)
	}
	c := r.calls[0]
	want := []string{"lookup", "service", "muster:mykey", "account", "bob"}
	if strings.Join(c.args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v, want %v", c.args, want)
	}
}

func TestSecretToolNotFound(t *testing.T) {
	r := &fakeRunner{err: errors.New("secret-tool: exit status 1")}
	s := &secretToolStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "u" }}
	_, err := s.get("missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestSecretToolSetWritesValueToStdin(t *testing.T) {
	const secretValue = "s3cr3t-value"
	r := &fakeRunner{}
	s := &secretToolStore{specs: map[string]config.SecretSpec{}, run: r.run, username: func() string { return "alice" }}
	if err := s.set("mykey", []byte(secretValue)); err != nil {
		t.Fatalf("set: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d", len(r.calls))
	}
	c := r.calls[0]
	if c.name != "secret-tool" {
		t.Fatalf("name = %q", c.name)
	}
	want := []string{"store", "--label=muster:mykey", "service", "muster:mykey", "account", "alice"}
	if strings.Join(c.args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %v, want %v", c.args, want)
	}
	// critical: value must not appear in argv
	for _, a := range c.args {
		if strings.Contains(a, secretValue) {
			t.Fatalf("argv contains secret value: %v", c.args)
		}
	}
	// value must be on stdin
	if string(c.stdin) != secretValue {
		t.Fatalf("stdin = %q, want secret value", string(c.stdin))
	}
}
