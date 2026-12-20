package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/paths"
)

// TestMain points muster's host, user and state directories at a temporary
// directory, so that a test which forgets --config-dir or --state-dir can
// never read or change the real configuration, secrets setup or jobs.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "muster-cli-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for name, sub := range map[string]string{
		"MUSTER_HOST_CONFIG_DIR": "host",
		"MUSTER_CONFIG_DIR":      "config",
		"MUSTER_STATE_DIR":       "state",
	} {
		if err := os.Setenv(name, filepath.Join(dir, sub)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestDefaultDirsAreIsolated(t *testing.T) {
	dirs, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Clean(os.TempDir()) + string(filepath.Separator)
	for _, d := range []string{dirs.HostConfig, dirs.UserConfig, dirs.State} {
		if !strings.HasPrefix(d, tmp) {
			t.Fatalf("directory %s is outside the temporary directory %s", d, tmp)
		}
	}
}
