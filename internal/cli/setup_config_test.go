package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
)

func setupTestDirs(t *testing.T) (configDir, stateDir, path string) {
	t.Helper()
	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	d.lookPath = func(name string) (string, error) { return "", os.ErrNotExist }
	withDeps(t, d)
	root := t.TempDir()
	configDir = filepath.Join(root, "config")
	return configDir, filepath.Join(root, "state"), filepath.Join(configDir, "providers.json")
}

func builtinIDs(t *testing.T) []string {
	t.Helper()
	f, err := builtinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return providerIDs(f.Providers)
}

func fileIDs(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f config.File
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return providerIDs(f.Providers)
}

func TestSetupWithoutConfigWritesCatalog(t *testing.T) {
	configDir, stateDir, path := setupTestDirs(t)
	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != exitOK {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, "wrote "+path+": the built-in catalog") || strings.Contains(out, "Merge, overwrite or skip?") {
		t.Fatalf("out=%q", out)
	}
	if got, want := strings.Join(fileIDs(t, path), ","), strings.Join(builtinIDs(t), ","); got != want {
		t.Fatalf("ids=%s\nwant %s", got, want)
	}
}

const userConfig = `{
  "schema": 1,
  "providers": [
    {"id": "mine", "kind": "api", "capabilities": ["text"], "my_note": "keep me",
     "api": {"base_url": "http://localhost:1", "model": "m"}},
    {"id": "openrouter", "kind": "api", "capabilities": ["text"],
     "api": {"base_url": "http://localhost:2", "model": "mine/model", "secret": "openrouter"}},
    {"id": "codex", "remove": true}
  ],
  "secrets": {"orcarouter": {"keychain_service": "my-orca-key"}}
}
`

func writeUserConfig(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(userConfig), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSetupMergeKeepsUserEntries(t *testing.T) {
	configDir, stateDir, path := setupTestDirs(t)
	writeUserConfig(t, path)

	code, out, errOut := runCLIWithInput(t, "m\n", "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != exitOK {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(out, path+" already exists.") || !strings.Contains(out, "Merge, overwrite or skip? [M/o/s]") {
		t.Fatalf("no question: out=%q", out)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Providers []map[string]any          `json:"providers"`
		Secrets   map[string]map[string]any `json:"secrets"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, p := range f.Providers {
		id, _ := p["id"].(string)
		if byID[id] != nil {
			t.Fatalf("duplicate id %s", id)
		}
		byID[id] = p
	}
	if byID["mine"]["my_note"] != "keep me" {
		t.Fatalf("unknown field lost: %v", byID["mine"])
	}
	if api, _ := byID["openrouter"]["api"].(map[string]any); api["model"] != "mine/model" {
		t.Fatalf("user openrouter replaced: %v", byID["openrouter"])
	}
	if byID["codex"]["remove"] != true {
		t.Fatalf("remove marker replaced: %v", byID["codex"])
	}
	if f.Secrets["orcarouter"]["keychain_service"] != "my-orca-key" {
		t.Fatalf("secrets lost: %v", f.Secrets)
	}
	for _, id := range builtinIDs(t) {
		if byID[id] == nil {
			t.Fatalf("built-in %s not merged", id)
		}
	}
	added := len(builtinIDs(t)) - 2 // openrouter and codex were already there
	if !strings.Contains(out, "added "+itoa(added)+" built-in providers to "+path) {
		t.Fatalf("out=%q", out)
	}

	// Merging again adds nothing and leaves the file as it is.
	code, out, _ = runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none", "--merge")
	if code != exitOK || !strings.Contains(out, "already has every built-in provider") || strings.Contains(out, "Merge, overwrite or skip?") {
		t.Fatalf("second merge: exit=%d out=%q", code, out)
	}
	if after, _ := os.ReadFile(path); string(after) != string(b) {
		t.Fatalf("file changed by an empty merge")
	}
}

func TestSetupOverwriteKeepsBackup(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		args        []string
	}{
		{"answer o", "o\n", nil},
		{"flag", "", []string{"--overwrite"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configDir, stateDir, path := setupTestDirs(t)
			writeUserConfig(t, path)
			args := append([]string{"--config-dir", configDir, "--state-dir", stateDir, "setup", "--none"}, tc.args...)
			code, out, errOut := runCLIWithInput(t, tc.input, args...)
			if code != exitOK {
				t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
			}
			backup := path + ".bak-20261219-120000"
			if !strings.Contains(out, "saved the old config as "+backup) {
				t.Fatalf("out=%q", out)
			}
			if b, err := os.ReadFile(backup); err != nil || string(b) != userConfig {
				t.Fatalf("backup=%q err=%v", b, err)
			}
			if got, want := strings.Join(fileIDs(t, path), ","), strings.Join(builtinIDs(t), ","); got != want {
				t.Fatalf("ids=%s\nwant %s", got, want)
			}
			// Same second: the backup name is taken, so nothing is touched.
			code, _, errOut = runCLIWithInput(t, tc.input, args...)
			if code != exitError || !strings.Contains(errOut, "already exists") {
				t.Fatalf("second overwrite: exit=%d err=%q", code, errOut)
			}
		})
	}
}

func TestSetupConfigDryRunAndFlags(t *testing.T) {
	configDir, stateDir, path := setupTestDirs(t)
	base := []string{"--config-dir", configDir, "--state-dir", stateDir, "setup", "--none"}

	code, out, _ := runCLI(t, append(base, "--dry-run")...)
	if code != exitOK || !strings.Contains(out, "would write "+path) {
		t.Fatalf("dry run, no config: exit=%d out=%q", code, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the config")
	}

	writeUserConfig(t, path)
	code, out, _ = runCLI(t, append(base, "--dry-run")...)
	if code != exitOK || !strings.Contains(out, "setup would ask whether to merge") || strings.Contains(out, "Merge, overwrite or skip?") {
		t.Fatalf("dry run, config: exit=%d out=%q", code, out)
	}
	if b, _ := os.ReadFile(path); string(b) != userConfig {
		t.Fatalf("dry run changed the config")
	}

	if code, _, errOut := runCLI(t, append(base, "--merge", "--overwrite")...); code != exitUsage || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("both flags: exit=%d err=%q", code, errOut)
	}

	// An unknown answer merges.
	code, out, _ = runCLIWithInput(t, "x\n", base...)
	if code != exitOK || !strings.Contains(out, "Not m, o or s; merging") {
		t.Fatalf("unknown answer: exit=%d out=%q", code, out)
	}
}

func TestSetupSkipLeavesConfig(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		flags      []string
		haveConfig bool
		wantOut    []string
		wantNotOut []string
		wantFile   string // "user" = unchanged user config, "builtin" = built-in catalog
	}{
		{
			name: "answer s", input: "s\n", haveConfig: true,
			wantOut:  []string{"Merge, overwrite or skip? [M/o/s]", "  s  skip: leave it as it is", "left %s as it is"},
			wantFile: "user",
		},
		{
			name: "answer skip", input: "skip\n", haveConfig: true,
			wantOut:  []string{"left %s as it is"},
			wantFile: "user",
		},
		{
			name: "flag skips without asking", flags: []string{"--skip-config"}, haveConfig: true,
			wantOut:    []string{"left %s as it is"},
			wantNotOut: []string{"Merge, overwrite or skip?"},
			wantFile:   "user",
		},
		{
			name: "flag with dry run", flags: []string{"--skip-config", "--dry-run"}, haveConfig: true,
			wantOut:    []string{"left %s as it is"},
			wantNotOut: []string{"Merge, overwrite or skip?", "would ask"},
			wantFile:   "user",
		},
		{
			name: "flag without a config still creates it", flags: []string{"--skip-config"},
			wantOut:  []string{"wrote %s: the built-in catalog"},
			wantFile: "builtin",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir, stateDir, path := setupTestDirs(t)
			if tt.haveConfig {
				writeUserConfig(t, path)
			}
			args := append([]string{"--config-dir", configDir, "--state-dir", stateDir, "setup", "--none"}, tt.flags...)
			code, out, errOut := runCLIWithInput(t, tt.input, args...)
			if code != exitOK {
				t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
			}
			for _, w := range tt.wantOut {
				if w = strings.ReplaceAll(w, "%s", path); !strings.Contains(out, w) {
					t.Fatalf("out lacks %q: %q", w, out)
				}
			}
			for _, w := range tt.wantNotOut {
				if strings.Contains(out, w) {
					t.Fatalf("out has %q: %q", w, out)
				}
			}
			switch tt.wantFile {
			case "user":
				if b, _ := os.ReadFile(path); string(b) != userConfig {
					t.Fatalf("config changed:\n%s", b)
				}
				if m, _ := filepath.Glob(path + ".bak-*"); len(m) != 0 {
					t.Fatalf("backup made: %v", m)
				}
			case "builtin":
				if got, want := strings.Join(fileIDs(t, path), ","), strings.Join(builtinIDs(t), ","); got != want {
					t.Fatalf("ids = %s, want %s", got, want)
				}
			}
		})
	}
}

func TestSetupConfigFlagsExclusive(t *testing.T) {
	for _, flags := range [][]string{
		{"--merge", "--overwrite"},
		{"--merge", "--skip-config"},
		{"--overwrite", "--skip-config"},
		{"--merge", "--overwrite", "--skip-config"},
	} {
		configDir, stateDir, _ := setupTestDirs(t)
		args := append([]string{"--config-dir", configDir, "--state-dir", stateDir, "setup", "--none"}, flags...)
		if code, _, errOut := runCLI(t, args...); code != exitUsage || !strings.Contains(errOut, "--merge, --overwrite and --skip-config are mutually exclusive") {
			t.Fatalf("%v: exit=%d err=%q", flags, code, errOut)
		}
	}
}

func TestSetupJSONKeepsStdoutJSON(t *testing.T) {
	configDir, stateDir, path := setupTestDirs(t)
	writeUserConfig(t, path)
	code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != exitOK {
		t.Fatalf("exit=%d err=%q", code, errOut)
	}
	var res struct {
		Config setupConfigResult `json:"config"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if res.Config.Action != "merged" || res.Config.Path != path {
		t.Fatalf("config=%+v", res.Config)
	}
	if !strings.Contains(errOut, "Merge, overwrite or skip?") {
		t.Fatalf("question not on stderr: %q", errOut)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestBuiltinCount(t *testing.T) {
	if got := builtinCount(1); got != "1 built-in provider" {
		t.Fatalf("got %q", got)
	}
	if got := builtinCount(64); got != "64 built-in providers" {
		t.Fatalf("got %q", got)
	}
}

func TestCheckAgentNamesFoundProgram(t *testing.T) {
	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	d.lookPath = func(name string) (string, error) {
		if name == "here" {
			return "/opt/bin/here", nil
		}
		return "", os.ErrNotExist
	}
	withDeps(t, d)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "a-found", Kind: "agent", Capabilities: []string{"code"}, Command: []string{"here", "{prompt}"}},
		{ID: "b-gone", Kind: "agent", Capabilities: []string{"code"}, Command: []string{"gone", "{prompt}"}},
	}})
	_, out, _ := runCLI(t, "--config-dir", configDir, "--state-dir", filepath.Join(root, "state"), "check", "-v")
	for _, want := range []string{"here found at /opt/bin/here", "gone not found on PATH"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
}

func TestCheckExitIgnoresUnsetKeysUnlessNamed(t *testing.T) {
	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	d.lookPath = func(name string) (string, error) {
		if name == "here" {
			return "/opt/bin/here", nil
		}
		return "", os.ErrNotExist
	}
	withDeps(t, d)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	agent := config.Provider{ID: "agent", Kind: "agent", Capabilities: []string{"code"}, Command: []string{"here", "{prompt}"}}
	keyless := config.Provider{ID: "nokey", Kind: "api", Capabilities: []string{"text"},
		API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "nokey"}}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{agent, keyless}})
	args := []string{"--config-dir", configDir, "--state-dir", filepath.Join(root, "state"), "check"}

	code, out, errOut := runCLI(t, args...)
	if code != exitOK || !strings.Contains(out, "missing-secret") {
		t.Fatalf("all: exit=%d out=%q err=%q", code, out, errOut)
	}
	if code, out, _ := runCLI(t, append(args, "nokey")...); code != exitError {
		t.Fatalf("named: exit=%d out=%q", code, out)
	}

	// Anything else still fails a plain check.
	agent.Command = []string{"gone", "{prompt}"}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{agent, keyless}})
	if code, out, _ := runCLI(t, args...); code != exitError {
		t.Fatalf("missing program: exit=%d out=%q", code, out)
	}
}
