//go:build darwin

package secret

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/eggoor/muster/internal/config"
)

type darwinStore struct {
	specs    map[string]config.SecretSpec
	run      runner
	username func() string
	stdin    *os.File
}

func newOSStore(specs map[string]config.SecretSpec, run runner, _ lookPather, username func() string) osStore {
	return &darwinStore{specs: specs, run: run, username: username, stdin: os.Stdin}
}

func (s *darwinStore) service(name string) string {
	return keychainService(s.spec(name), name)
}

func (s *darwinStore) spec(name string) config.SecretSpec {
	if s.specs == nil {
		return config.SecretSpec{}
	}
	return s.specs[name]
}

func (s *darwinStore) user() string {
	if s.username != nil {
		if v := strings.TrimSpace(s.username()); v != "" {
			return v
		}
	}
	return "user"
}

func (s *darwinStore) get(name string) (string, error) {
	out, err := s.run(context.Background(), "security", []string{
		"find-generic-password",
		"-s", s.service(name),
		"-a", s.user(),
		"-w",
	}, nil)
	if err != nil {
		if isDarwinNotFound(err) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return "", err
	}
	// security -w prints the password followed by a newline.
	return strings.TrimRight(string(out), "\r\n"), nil
}

func (s *darwinStore) set(name string, _ []byte) error {
	// Value is not passed via argv. security prompts on the terminal itself.
	// Connect stdin/stdout/stderr to the real terminal.
	in := s.stdin
	if in == nil {
		in = os.Stdin
	}
	_, err := s.run(context.Background(), "security", []string{
		"add-generic-password",
		"-U",
		"-s", s.service(name),
		"-a", s.user(),
		"-w",
	}, in)
	return err
}

func (s *darwinStore) where(name string) string {
	return "macOS Keychain service " + s.service(name)
}

func isDarwinNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	// realRun sanitizes to "security: exit status 44"; also accept the
	// literal "could not be found" if a runner preserves it.
	return strings.Contains(msg, "exit status 44") || strings.Contains(strings.ToLower(msg), "could not be found")
}
