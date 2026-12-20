//go:build !windows && !darwin

package secret

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/eggoor/muster/internal/config"
)

type secretToolStore struct {
	specs    map[string]config.SecretSpec
	run      runner
	username func() string
}

func newOSStore(specs map[string]config.SecretSpec, run runner, lookPath lookPather, username func() string) osStore {
	if lookPath == nil {
		return nil
	}
	if _, err := lookPath("secret-tool"); err != nil {
		return nil
	}
	return &secretToolStore{specs: specs, run: run, username: username}
}

func (s *secretToolStore) service(name string) string {
	return secretToolService(s.spec(name), name)
}

func (s *secretToolStore) spec(name string) config.SecretSpec {
	if s.specs == nil {
		return config.SecretSpec{}
	}
	return s.specs[name]
}

func (s *secretToolStore) user() string {
	if s.username != nil {
		if v := strings.TrimSpace(s.username()); v != "" {
			return v
		}
	}
	return "user"
}

func (s *secretToolStore) get(name string) (string, error) {
	out, err := s.run(context.Background(), "secret-tool", []string{
		"lookup",
		"service", s.service(name),
		"account", s.user(),
	}, nil)
	if err != nil {
		if isSecretToolNotFound(err) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return "", err
	}
	// secret-tool prints the secret; trim a single trailing newline.
	return strings.TrimRight(string(out), "\n"), nil
}

func (s *secretToolStore) set(name string, value []byte) error {
	_, err := s.run(context.Background(), "secret-tool", []string{
		"store",
		"--label=muster:" + name,
		"service", s.service(name),
		"account", s.user(),
	}, bytes.NewReader(value))
	return err
}

func (s *secretToolStore) where(name string) string {
	return "secret-tool service " + s.service(name)
}

func isSecretToolNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// secret-tool typically exits 1 when not found; our sanitized error keeps
	// only the exit status. Treat exit status 1 as not found for lookup? That
	// would be ambiguous. Prefer explicit "not found" text when available.
	// But our sanitizer drops stderr. The real command's exit code 1 is the
	// common case for "not found".
	return strings.Contains(msg, "could not be found") || strings.Contains(msg, "not found") || strings.Contains(msg, "exit status 1")
}
