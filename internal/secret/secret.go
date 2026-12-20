package secret

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/eggoor/muster/internal/config"
)

// ErrNotFound is returned when a named secret is not available from any source.
var ErrNotFound = errors.New("secret not found")

var nameRE = regexp.MustCompile(`^[a-z0-9._-]+$`)

// Store resolves and stores named secrets.
type Store interface {
	// Get returns the secret value. It returns ErrNotFound when absent.
	Get(name string) (string, error)
	// Set stores the secret value.
	Set(name string, value []byte) error
	// Where describes the source of the secret without revealing the value.
	// It returns ErrNotFound when absent.
	Where(name string) (string, error)
}

// runner executes a command and returns its stdout. It must not include the
// secret value in any returned error.
type runner func(ctx context.Context, name string, args []string, stdin io.Reader) (stdout []byte, err error)

type lookPather func(string) (string, error)

type osStore interface {
	get(name string) (string, error)
	set(name string, value []byte) error
	where(name string) string
}

// chainStore is the default Store: env -> OS store -> file.
type chainStore struct {
	specs         map[string]config.SecretSpec
	userConfigDir string
	env           func(string) string
	os            osStore
}

func (c *chainStore) spec(name string) config.SecretSpec {
	if c.specs == nil {
		return config.SecretSpec{}
	}
	return c.specs[name]
}

// New builds the default secret store chain.
func New(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) Store {
	if specs == nil {
		specs = map[string]config.SecretSpec{}
	}
	if env == nil {
		env = func(string) string { return "" }
	}
	return &chainStore{
		specs:         specs,
		userConfigDir: userConfigDir,
		env:           env,
		os:            newOSStore(specs, realRun, exec.LookPath, currentUsername),
	}
}

func realRun(ctx context.Context, name string, args []string, stdin io.Reader) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = stdin
	// When stdin is a terminal file, connect stdout/stderr to the real terminal
	// so interactive commands (e.g. macOS security -w prompt) work as specified.
	if f, ok := stdin.(*os.File); ok && isTerminal(f) {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, sanitizeCmdErr(name, err)
		}
		return nil, nil
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, sanitizeCmdErr(name, err)
	}
	return out, nil
}

// sanitizeCmdErr returns an error that does not include command output, which
// might contain secret values.
func sanitizeCmdErr(name string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		lower := strings.ToLower(string(ee.Stderr))
		if strings.Contains(lower, "could not be found") || strings.Contains(lower, "no matching") || strings.Contains(lower, "not found") {
			return fmt.Errorf("%s: %w (exit status %d)", name, ErrNotFound, ee.ExitCode())
		}
		return fmt.Errorf("%s: exit status %d", name, ee.ExitCode())
	}
	return fmt.Errorf("%s: %v", name, err)
}

func validateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid secret name %q", name)
	}
	return nil
}

func envName(name string) string {
	upper := strings.ToUpper(name)
	upper = strings.ReplaceAll(upper, ".", "_")
	upper = strings.ReplaceAll(upper, "-", "_")
	return "MUSTER_SECRET_" + upper
}

func (c *chainStore) envKeys(name string) []string {
	var keys []string
	spec := c.spec(name)
	if k := strings.TrimSpace(spec.Env); k != "" {
		keys = append(keys, k)
	}
	keys = append(keys, envName(name))
	return keys
}

func (c *chainStore) getEnv(name string) (string, string, bool) {
	for _, k := range c.envKeys(name) {
		if c.env == nil {
			return "", "", false
		}
		v := c.env(k)
		if v != "" {
			return v, k, true
		}
	}
	return "", "", false
}

func (c *chainStore) Get(name string) (string, error) {
	if err := validateName(name); err != nil {
		return "", err
	}
	if v, _, ok := c.getEnv(name); ok {
		return v, nil
	}
	if c.os != nil {
		v, err := c.os.get(name)
		if err == nil {
			return v, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", err
		}
	}
	return c.fileGet(name)
}

func (c *chainStore) Set(name string, value []byte) error {
	if err := validateName(name); err != nil {
		return err
	}
	if c.os != nil {
		return c.os.set(name, value)
	}
	return c.fileSet(name, value)
}

func (c *chainStore) Where(name string) (string, error) {
	if err := validateName(name); err != nil {
		return "", err
	}
	if _, k, ok := c.getEnv(name); ok {
		return "environment variable " + k, nil
	}
	if c.os != nil {
		v, err := c.os.get(name)
		if err == nil {
			_ = v
			return c.os.where(name), nil
		}
		if !errors.Is(err, ErrNotFound) {
			return "", err
		}
	}
	path, err := c.secretFile(name)
	if err != nil {
		return "", err
	}
	ok, err := fileExists(path)
	if err != nil {
		return "", err
	}
	if ok {
		return "file " + path, nil
	}
	return "", fmt.Errorf("%w: %s", ErrNotFound, name)
}

func (c *chainStore) secretFile(name string) (string, error) {
	if strings.TrimSpace(c.userConfigDir) == "" {
		return "", errors.New("secret file location is not configured")
	}
	return filepath.Join(c.userConfigDir, "secrets", name), nil
}

func (c *chainStore) fileGet(name string) (string, error) {
	path, err := c.secretFile(name)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return "", fmt.Errorf("stat secret file: %w", err)
	}
	if err := checkFilePerms(path, info); err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return "", fmt.Errorf("read secret file: %w", err)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func (c *chainStore) fileSet(name string, value []byte) error {
	path, err := c.secretFile(name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create secrets directory: %w", err)
	}
	// Ensure directory perms are strict (best effort on existing dir).
	_ = os.Chmod(dir, 0o700)
	f, err := os.CreateTemp(dir, ".tmp-secret-*")
	if err != nil {
		return fmt.Errorf("create secret file: %w", err)
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod secret file: %w", err)
	}
	if _, err := f.Write(value); err != nil {
		return fmt.Errorf("write secret file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync secret file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close secret file: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("store secret file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod secret file: %w", err)
	}
	ok = true
	return nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func checkFilePerms(path string, info os.FileInfo) error {
	// On Unix, refuse group/other access. On Windows, mode bits are not
	// meaningful in the same way; skip.
	if runtime.GOOS == "windows" {
		return nil
	}
	perm := info.Mode().Perm()
	if perm&0o077 != 0 {
		return fmt.Errorf("secret file %s has permissions %04o; run: chmod 600 %s", path, perm, path)
	}
	return nil
}

func currentUsername() string {
	// Fallbacks per task: os/user.Current().Username, strip DOMAIN\ prefix on
	// Windows, fallback $USER/$USERNAME.
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		name := u.Username
		if i := strings.LastIndexAny(name, `\`); i >= 0 {
			name = name[i+1:]
		}
		if name != "" {
			return name
		}
	}
	for _, k := range []string{"USER", "USERNAME"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return "user"
}

// ReadHidden reads a secret value from in. If in is a terminal, echo is
// disabled and prompt is written to out before reading. The returned value has
// trailing CR/LF stripped.
func ReadHidden(in *os.File, out io.Writer, prompt string) ([]byte, error) {
	if in == nil {
		return nil, errors.New("input is nil")
	}
	if isTerminal(in) {
		if prompt != "" && out != nil {
			if _, err := io.WriteString(out, prompt); err != nil {
				return nil, err
			}
		}
		restore, err := disableEcho(in)
		if err != nil {
			return nil, err
		}
		defer func() {
			_ = restore()
			if out != nil {
				_, _ = io.WriteString(out, "\n")
			}
		}()
		line, err := readLine(in)
		return line, err
	}
	// Not a terminal: read one line without prompting.
	return readLine(in)
}

func readLine(r io.Reader) ([]byte, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return nil, io.EOF
	}
	line = bytes.TrimRight(line, "\r\n")
	return line, nil
}

// keychainService returns the macOS keychain service name for a secret.
func keychainService(spec config.SecretSpec, name string) string {
	if v := strings.TrimSpace(spec.KeychainService); v != "" {
		return v
	}
	return name
}

// secretToolService returns the secret-tool service name for a secret.
func secretToolService(spec config.SecretSpec, name string) string {
	if v := strings.TrimSpace(spec.Service); v != "" {
		return v
	}
	return "muster:" + name
}

// windowsTarget returns the Windows credential target name for a secret.
func windowsTarget(spec config.SecretSpec, name string) string {
	if v := strings.TrimSpace(spec.Target); v != "" {
		return v
	}
	return "muster:" + name
}
