package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/catalog"
	"github.com/eggoor/muster/internal/config"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, err bytes.Buffer
	code := Main(args, strings.NewReader(""), &out, &err)
	return code, out.String(), err.String()
}

func TestVersion(t *testing.T) {
	code, out, _ := run(t, "version")
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	if strings.TrimSpace(out) != "dev" {
		t.Fatalf("out=%q", out)
	}
}

func TestVersionJSON(t *testing.T) {
	code, out, _ := run(t, "--json", "version")
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	var v map[string]string
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if v["version"] != "dev" {
		t.Fatalf("version=%q", v["version"])
	}
}

func TestPaths(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSTER_HOST_CONFIG_DIR", filepath.Join(dir, "host"))
	code, out, _ := run(t, "--config-dir", filepath.Join(dir, "user"), "--state-dir", filepath.Join(dir, "state"), "paths")
	if code != 0 {
		t.Fatalf("exit=%d out=%s", code, out)
	}
	if !strings.Contains(out, "host_config: "+filepath.Join(dir, "host")) {
		t.Fatalf("out=%q", out)
	}
	if !strings.Contains(out, "user_config: "+filepath.Join(dir, "user")) {
		t.Fatalf("out=%q", out)
	}
	if !strings.Contains(out, "state: "+filepath.Join(dir, "state")) {
		t.Fatalf("out=%q", out)
	}
}

func TestPathsJSONAfterCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSTER_HOST_CONFIG_DIR", filepath.Join(dir, "host"))
	code, out, _ := run(t, "paths", "--json", "--config-dir", filepath.Join(dir, "user"), "--state-dir", filepath.Join(dir, "state"))
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	var v map[string]string
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if v["host_config"] != filepath.Join(dir, "host") {
		t.Fatalf("host_config=%q", v["host_config"])
	}
	if v["user_config"] != filepath.Join(dir, "user") {
		t.Fatalf("user_config=%q", v["user_config"])
	}
	if v["state"] != filepath.Join(dir, "state") {
		t.Fatalf("state=%q", v["state"])
	}
}

func TestSetupAndList(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSTER_HOST_CONFIG_DIR", filepath.Join(dir, "host"))
	configDir := filepath.Join(dir, "user")
	stateDir := filepath.Join(dir, "state")
	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	withDeps(t, d)

	code, out, errOut := run(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != 0 {
		t.Fatalf("setup exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "wrote "+filepath.Join(configDir, "providers.json")) {
		t.Fatalf("setup out=%q", out)
	}
	// file exists
	b, err := os.ReadFile(filepath.Join(configDir, "providers.json"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(b), "opencode-iceman") {
		t.Fatalf("config missing opencode-iceman: %s", string(b))
	}
	if !strings.Contains(string(b), "openrouter") {
		t.Fatalf("config missing openrouter: %s", string(b))
	}

	// a second run asks; no answer merges, and nothing is missing
	code, out, errOut = run(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != 0 {
		t.Fatalf("second setup exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "Merge, overwrite or skip?") || !strings.Contains(out, "already has every built-in provider") {
		t.Fatalf("second setup out=%q", out)
	}

	// list
	code, out, errOut = run(t, "--config-dir", configDir, "--state-dir", stateDir, "list")
	if code != 0 {
		t.Fatalf("list exit=%d stderr=%s", code, errOut)
	}
	if !strings.Contains(out, "opencode-iceman") || !strings.Contains(out, "openrouter") {
		t.Fatalf("list out=%q", out)
	}
	if !strings.Contains(out, "kind=agent") || !strings.Contains(out, "kind=api") {
		t.Fatalf("list out=%q", out)
	}
	if !strings.Contains(out, "availability=available") {
		t.Fatalf("list out=%q", out)
	}
}

func TestListJSON(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSTER_HOST_CONFIG_DIR", filepath.Join(dir, "host"))
	configDir := filepath.Join(dir, "user")
	stateDir := filepath.Join(dir, "state")
	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	withDeps(t, d)

	code, _, _ := run(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != 0 {
		t.Fatalf("setup exit=%d", code)
	}

	code, out, errOut := run(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "list")
	if code != 0 {
		t.Fatalf("list exit=%d stderr=%s", code, errOut)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if want := len(catalog.All()) + len(config.Example().Providers); len(items) != want {
		t.Fatalf("len=%d items=%v", len(items), items)
	}
	if items[0]["id"] != "opencode-iceman" {
		t.Fatalf("first id=%v", items[0]["id"])
	}
	if items[0]["availability"] != "available" {
		t.Fatalf("availability=%v", items[0]["availability"])
	}
}

func TestListEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSTER_HOST_CONFIG_DIR", filepath.Join(dir, "empty-host"))
	code, out, _ := run(t, "--config-dir", filepath.Join(dir, "empty-user"), "--state-dir", filepath.Join(dir, "state"), "list")
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	if !strings.Contains(out, "no providers configured") {
		t.Fatalf("out=%q", out)
	}
}

func TestNotImplemented(t *testing.T) {
	// Commands are now implemented; they should not report "not implemented yet".
	for _, cmd := range []string{"check", "run", "jobs", "show", "diff", "take", "clean", "secret", "setup"} {
		t.Run(cmd, func(t *testing.T) {
			_, _, errOut := run(t, cmd)
			if strings.Contains(errOut, "not implemented yet") {
				t.Fatalf("stderr=%q", errOut)
			}
		})
	}
}

func TestUnknownCommand(t *testing.T) {
	code, _, errOut := run(t, "bogus")
	if code != 2 {
		t.Fatalf("exit=%d", code)
	}
	if !strings.Contains(errOut, "unknown command") {
		t.Fatalf("stderr=%q", errOut)
	}
}

func TestUnknownFlag(t *testing.T) {
	code, _, errOut := run(t, "--bogus", "list")
	if code != 2 {
		t.Fatalf("exit=%d", code)
	}
	if !strings.Contains(errOut, "unknown flag") {
		t.Fatalf("stderr=%q", errOut)
	}
}

func TestHelp(t *testing.T) {
	code, out, _ := run(t, "help")
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	for _, name := range []string{"version", "paths", "list", "run", "check", "setup"} {
		if !strings.Contains(out, name) {
			t.Fatalf("help missing %s: %s", name, out)
		}
	}
}

func TestGlobalFlagsBeforeOrAfter(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MUSTER_HOST_CONFIG_DIR", filepath.Join(dir, "host"))
	configDir := filepath.Join(dir, "user")
	stateDir := filepath.Join(dir, "state")

	code, _, _ := run(t, "setup", "--none", "--config-dir", configDir, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("setup exit=%d", code)
	}
	// json after command
	code, out, _ := run(t, "list", "--json", "--config-dir", configDir, "--state-dir", stateDir)
	if code != 0 {
		t.Fatalf("list exit=%d", code)
	}
	if !strings.HasPrefix(strings.TrimSpace(out), "[") {
		t.Fatalf("expected JSON array, got %q", out)
	}
}

func TestAskYesNoEOFPrintsNewline(t *testing.T) {
	var out bytes.Buffer
	yes, err := askYesNo(strings.NewReader(""), &out, "Install? [y/N] ")
	if err != nil {
		t.Fatal(err)
	}
	if yes {
		t.Fatal("expected no on EOF")
	}
	if got := out.String(); got != "Install? [y/N] \n" {
		t.Fatalf("out=%q", got)
	}
}
