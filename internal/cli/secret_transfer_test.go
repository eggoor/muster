package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/secret/bundle"
)

func writePassphraseFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertNoSecretValues(t *testing.T, values []string, outputs ...string) {
	t.Helper()
	for _, v := range values {
		if v == "" {
			continue
		}
		for _, out := range outputs {
			if strings.Contains(out, v) {
				t.Fatalf("secret value leaked in output: out=%q", out)
			}
		}
	}
}

func TestSecretExport(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{
		Schema: 1,
		Providers: []config.Provider{
			{ID: "p-beta", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "beta",
			}},
			{ID: "ag", Kind: "agent", Capabilities: []string{"code"}, Command: []string{"agentbin", "{prompt}"},
				Env: map[string]string{
					"AGENT_TOKEN": "secret:agent-tok",
					"EMPTY_REF":   "secret:",
					"PLAIN":       "plain-value",
				}},
		},
		Secrets: map[string]config.SecretSpec{
			"alpha":       {Env: "TRANSFER_EXPORT_ALPHA"},
			"missing-cfg": {},
		},
	})

	const (
		alphaVal = "alpha-secret-value-1"
		betaVal  = "beta-secret-value-2"
		agentVal = "agent-secret-value-3"
		pass     = "correct horse battery"
	)
	allValues := []string{alphaVal, betaVal, agentVal}

	store := &fakeSecretStore{
		values: map[string]string{
			"alpha":     alphaVal,
			"beta":      betaVal,
			"agent-tok": agentVal,
			"empty":     "",
		},
		where: map[string]string{},
	}
	d := baseDeps(now)
	var active secret.Store = store
	d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
		return active
	}
	withDeps(t, d)

	passFile := writePassphraseFile(t, root, "pass.txt", pass+"\n")
	base := []string{"--config-dir", configDir, "--state-dir", stateDir}

	t.Run("selected names", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "selected.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", passFile, dest, "alpha", "beta")...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		for _, w := range []string{
			"exported alpha from fake store alpha",
			"exported beta from fake store beta",
			fmt.Sprintf("wrote %s (2 secrets)", dest),
		} {
			if !strings.Contains(out, w) {
				t.Fatalf("out missing %q:\n%s", w, out)
			}
		}
		if strings.Contains(out, "agent-tok") {
			t.Fatalf("selected export unexpectedly included agent-tok:\n%s", out)
		}
		assertNoSecretValues(t, allValues, out, errOut)
		data, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := bundle.Decrypt([]byte(pass), data)
		if err != nil {
			t.Fatalf("decrypt exported file: %v", err)
		}
		got := map[string]string{}
		for _, e := range entries {
			got[e.Name] = string(e.Value)
			zeroBytes(e.Value)
		}
		want := map[string]string{"alpha": alphaVal, "beta": betaVal}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("decrypted entries=%v want=%v", got, want)
		}
	})

	t.Run("duplicate names are exported once", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "dedup.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", passFile, dest, "beta", "alpha", "beta")...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		if strings.Count(out, "exported beta") != 1 {
			t.Fatalf("duplicate name reported more than once:\n%s", out)
		}
		if !strings.Contains(out, fmt.Sprintf("wrote %s (2 secrets)", dest)) {
			t.Fatalf("out=%q", out)
		}
	})

	t.Run("all json includes agent env reference and reports missing", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "all.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"--json", "secret", "export", "--all", "--passphrase-file", passFile, dest)...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var res secretExportResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		if res.File != dest || res.DryRun {
			t.Fatalf("res=%+v", res)
		}
		wantItems := []secretExportItem{
			{Name: "agent-tok", Source: "fake store agent-tok", Status: "exported"},
			{Name: "alpha", Source: "fake store alpha", Status: "exported"},
			{Name: "beta", Source: "fake store beta", Status: "exported"},
			{Name: "missing-cfg", Source: "", Status: "missing"},
		}
		if !reflect.DeepEqual(res.Items, wantItems) {
			t.Fatalf("items=%+v want=%+v", res.Items, wantItems)
		}
		if !reflect.DeepEqual(res.Missing, []string{"missing-cfg"}) {
			t.Fatalf("missing=%v", res.Missing)
		}
		assertNoSecretValues(t, allValues, out, errOut)
		data, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := bundle.Decrypt([]byte(pass), data)
		if err != nil {
			t.Fatalf("decrypt exported file: %v", err)
		}
		got := map[string]string{}
		for _, e := range entries {
			got[e.Name] = string(e.Value)
			zeroBytes(e.Value)
		}
		want := map[string]string{"agent-tok": agentVal, "alpha": alphaVal, "beta": betaVal}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("decrypted entries=%v want=%v", got, want)
		}
	})

	t.Run("dry run needs no passphrase and writes no file", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "dry.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--dry-run", "--all", dest)...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		for _, w := range []string{
			"would export agent-tok from fake store agent-tok",
			"missing missing-cfg",
			fmt.Sprintf("would write %s (3 secrets)", dest),
		} {
			if !strings.Contains(out, w) {
				t.Fatalf("out missing %q:\n%s", w, out)
			}
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("dry-run created destination: %v", err)
		}
		assertNoSecretValues(t, allValues, out, errOut)
	})

	t.Run("missing explicit name fails without writing", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "missing.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", passFile, dest, "no-such-secret")...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(errOut, "no-such-secret") {
			t.Fatalf("stderr missing secret name: %q", errOut)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("failed export created destination: %v", err)
		}
		assertNoSecretValues(t, allValues, out, errOut)
	})

	t.Run("empty explicit name fails without writing", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "empty.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", passFile, dest, "empty")...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(errOut, "empty") {
			t.Fatalf("stderr missing secret name: %q", errOut)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("failed export created destination: %v", err)
		}
	})

	t.Run("all missing fails", func(t *testing.T) {
		active = &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
		defer func() { active = store }()
		dest := filepath.Join(root, "none.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--all", "--passphrase-file", passFile, dest)...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(errOut, "no secrets to export") {
			t.Fatalf("stderr=%q", errOut)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("failed export created destination: %v", err)
		}
	})

	t.Run("existing destination refused then forced with stdin passphrase", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "force.bundle")
		if err := os.WriteFile(dest, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", passFile, dest, "alpha")...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(errOut, "already exists") {
			t.Fatalf("stderr=%q", errOut)
		}
		if b, err := os.ReadFile(dest); err != nil || string(b) != "original" {
			t.Fatalf("refused export changed destination: %q %v", b, err)
		}

		args := append(append([]string{}, base...),
			"secret", "export", "--force", "--passphrase-file", "-", dest, "alpha")
		code, out, errOut = runCLIWithInput(t, pass+"\r\n", args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		if !strings.Contains(out, "wrote "+dest) {
			t.Fatalf("out=%q", out)
		}
		assertNoSecretValues(t, allValues, out, errOut)
		data, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) == "original" {
			t.Fatal("force did not overwrite destination")
		}
		if strings.Contains(string(data), alphaVal) {
			t.Fatal("exported bundle contains plaintext secret value")
		}
		entries, err := bundle.Decrypt([]byte(pass), data)
		if err != nil {
			t.Fatalf("decrypt force export: %v", err)
		}
		if len(entries) != 1 || entries[0].Name != "alpha" || string(entries[0].Value) != alphaVal {
			t.Fatalf("unexpected entries: %+v", entries)
		}
		for _, e := range entries {
			zeroBytes(e.Value)
		}
	})

	t.Run("empty passphrase rejected", func(t *testing.T) {
		active = store
		emptyFile := writePassphraseFile(t, root, "empty.txt", "\n")
		dest := filepath.Join(root, "empty.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", emptyFile, dest, "alpha")...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(strings.ToLower(errOut), "passphrase") {
			t.Fatalf("stderr=%q", errOut)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("empty passphrase created destination: %v", err)
		}
	})

	t.Run("one character passphrase accepted", func(t *testing.T) {
		active = store
		shortFile := writePassphraseFile(t, root, "short.txt", "x\n")
		dest := filepath.Join(root, "short.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", shortFile, dest, "alpha")...)
		if code != exitOK {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitOK, out, errOut)
		}
		data, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bundle.Decrypt([]byte("x"), data); err != nil {
			t.Fatalf("Decrypt: %v", err)
		}
	})

	t.Run("nonterminal requires passphrase file", func(t *testing.T) {
		active = store
		dest := filepath.Join(root, "nopass.bundle")
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", dest, "alpha")...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(strings.ToLower(errOut), "passphrase") {
			t.Fatalf("stderr=%q", errOut)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("failed export created destination: %v", err)
		}
	})

	t.Run("refuses dash and directory destinations", func(t *testing.T) {
		active = store
		code, out, errOut := runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--passphrase-file", passFile, "-", "alpha")...)
		if code != exitError {
			t.Fatalf("dash exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		dirDest := filepath.Join(root, "dir-dest")
		if err := os.MkdirAll(dirDest, 0o700); err != nil {
			t.Fatal(err)
		}
		code, out, errOut = runCLI(t, append(append([]string{}, base...),
			"secret", "export", "--force", "--passphrase-file", passFile, dirDest, "alpha")...)
		if code != exitError {
			t.Fatalf("dir exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
	})

	t.Run("usage validation", func(t *testing.T) {
		tests := []struct {
			name string
			args []string
		}{
			{name: "no args", args: []string{"secret", "export"}},
			{name: "file only", args: []string{"secret", "export", "out.bundle"}},
			{name: "all with names", args: []string{"secret", "export", "--all", "out.bundle", "alpha"}},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				args := append(append([]string{}, base...), tc.args...)
				code, out, errOut := runCLI(t, args...)
				if code != exitUsage {
					t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitUsage, out, errOut)
				}
				if !strings.Contains(errOut, "usage: muster secret export") {
					t.Fatalf("stderr=%q", errOut)
				}
			})
		}
	})
}

func TestAcquirePassphrase(t *testing.T) {
	root := t.TempDir()
	long := strings.Repeat("a", 10000)
	longFile := writePassphraseFile(t, root, "long.txt", long)
	spacedFile := writePassphraseFile(t, root, "spaced.txt", "  spaced pass  \r\n")
	emptyFile := writePassphraseFile(t, root, "empty.txt", "\n")
	missing := filepath.Join(root, "missing.txt")
	dir := filepath.Join(root, "dir")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		file      string
		stdin     string
		want      string
		wantErr   bool
		wantInErr string
	}{
		{name: "file preserves spaces and strips trailing CRLF", file: spacedFile, want: "  spaced pass  "},
		{name: "stdin preserves spaces and strips trailing CRLF", file: "-", stdin: "stdin passphrase \r\n", want: "stdin passphrase "},
		{name: "long file", file: longFile, want: long},
		{name: "long stdin", file: "-", stdin: long + "\n", want: long},
		{name: "one character", file: "-", stdin: "x\n", want: "x"},
		{name: "blank stdin line", file: "-", stdin: "\n", wantErr: true, wantInErr: "empty"},
		{name: "empty file", file: emptyFile, wantErr: true, wantInErr: "empty"},
		{name: "missing file", file: missing, wantErr: true},
		{name: "directory", file: dir, wantErr: true},
		{name: "empty stdin", file: "-", stdin: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var errBuf bytes.Buffer
			got, err := acquirePassphrase(tc.file, false, strings.NewReader(tc.stdin), &errBuf)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				if tc.wantInErr != "" && !strings.Contains(err.Error(), tc.wantInErr) {
					t.Fatalf("err=%q want contains %q", err, tc.wantInErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			zeroBytes(got)
		})
	}
}

func TestAcquirePassphraseFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("group/other permission bits are not enforced on Windows")
	}
	root := t.TempDir()
	p := filepath.Join(root, "pass.txt")
	if err := os.WriteFile(p, []byte("correct horse battery\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := acquirePassphrase(p, false, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("expected permission error for 0644 passphrase file")
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := acquirePassphrase(p, false, strings.NewReader(""), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("unexpected error with 0600: %v", err)
	}
	if string(got) != "correct horse battery" {
		t.Fatalf("got %q", got)
	}
	zeroBytes(got)
}

type envShadowStore struct {
	*fakeSecretStore
	envNames map[string]string
}

func (s *envShadowStore) Where(name string) (string, error) {
	if k, ok := s.envNames[name]; ok {
		return "environment variable " + k, nil
	}
	return s.fakeSecretStore.Where(name)
}

type failingSetStore struct {
	*fakeSecretStore
	failName string
}

func (s *failingSetStore) Set(name string, value []byte) error {
	if name == s.failName {
		return fmt.Errorf("store rejected value for %s: %q", name, string(value))
	}
	return s.fakeSecretStore.Set(name, value)
}

func TestSecretImportBundle(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{
		Schema: 1,
		Providers: []config.Provider{
			{ID: "p1", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "alpha",
			}},
			{ID: "p2", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "beta",
			}},
			{ID: "p3", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "gamma",
			}},
		},
	})
	const (
		alphaVal = "alpha-secret-value-1"
		betaVal  = "beta-secret-value-2"
		gammaVal = "gamma-secret-value-3"
		pass     = "correct horse battery"
	)
	secretValues := []string{alphaVal, betaVal, gammaVal, "existing-alpha", "existing-beta", "preexisting-val"}
	passFile := writePassphraseFile(t, root, "pass.txt", pass+"\n")
	base := []string{"--config-dir", configDir, "--state-dir", stateDir}

	store1 := &fakeSecretStore{
		values: map[string]string{"alpha": alphaVal, "beta": betaVal, "gamma": gammaVal},
		where:  map[string]string{},
	}
	d := baseDeps(now)
	var active secret.Store = store1
	d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
		return active
	}
	withDeps(t, d)

	fixture := filepath.Join(root, "fixture.bundle")
	code, out, errOut := runCLI(t, append(append([]string{}, base...),
		"secret", "export", "--passphrase-file", passFile, fixture, "alpha", "beta", "gamma")...)
	if code != exitOK {
		t.Fatalf("export fixture exit=%d out=%q err=%q", code, out, errOut)
	}
	assertNoSecretValues(t, secretValues, out, errOut)

	t.Run("source validation", func(t *testing.T) {
		tests := []struct {
			name string
			args []string
		}{
			{name: "no source", args: []string{"secret", "import"}},
			{name: "from-env and file", args: []string{"secret", "import", "--from-env", "--file", fixture}},
			{name: "dotenv and file", args: []string{"secret", "import", "--dotenv", "x.env", "--file", fixture}},
			{name: "file with positional", args: []string{"secret", "import", "--file", fixture, "extra"}},
			{name: "from-env and path", args: []string{"secret", "import", "--from-env", "--dotenv", "x.env"}},
			{name: "from-env overwrite", args: []string{"secret", "import", "--from-env", "--overwrite"}},
			{name: "dotenv overwrite", args: []string{"secret", "import", "--dotenv", "x.env", "--overwrite"}},
			{name: "from-env passphrase-file", args: []string{"secret", "import", "--from-env", "--passphrase-file", passFile}},
			{name: "dotenv passphrase-file", args: []string{"secret", "import", "--dotenv", "x.env", "--passphrase-file", passFile}},
			{name: "overwrite alone", args: []string{"secret", "import", "--overwrite"}},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				args := append(append([]string{}, base...), tc.args...)
				code, out, errOut := runCLI(t, args...)
				if code != exitUsage {
					t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitUsage, out, errOut)
				}
				if !strings.Contains(errOut, "usage: muster secret import") {
					t.Fatalf("stderr=%q", errOut)
				}
			})
		}
	})

	t.Run("roundtrip into second store on fresh host", func(t *testing.T) {
		store2 := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
		active = store2
		defer func() { active = store1 }()
		freshBase := []string{
			"--config-dir", filepath.Join(root, "fresh-config"),
			"--state-dir", filepath.Join(root, "fresh-state"),
		}
		args := append(append([]string{}, freshBase...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile)
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems := []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "imported"},
			{Name: "beta", Source: "file " + fixture, Status: "imported"},
			{Name: "gamma", Source: "file " + fixture, Status: "imported"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}
		wantStored := map[string]string{"alpha": alphaVal, "beta": betaVal, "gamma": gammaVal}
		if !reflect.DeepEqual(store2.values, wantStored) {
			t.Fatalf("stored=%v want=%v", store2.values, wantStored)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("default skips existing and notes env shadow", func(t *testing.T) {
		st := &envShadowStore{
			fakeSecretStore: &fakeSecretStore{
				values: map[string]string{"alpha": "existing-alpha", "beta": "existing-beta"},
				where:  map[string]string{},
			},
			envNames: map[string]string{"alpha": "TRANSFER_ALPHA_ENV"},
		}
		active = st
		defer func() { active = store1 }()
		args := append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile)
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems := []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "skipped"},
			{Name: "beta", Source: "file " + fixture, Status: "skipped"},
			{Name: "gamma", Source: "file " + fixture, Status: "imported"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}
		if !strings.Contains(errOut, "alpha") || !strings.Contains(errOut, "environment variable still takes precedence") {
			t.Fatalf("stderr missing env note: %q", errOut)
		}
		wantStored := map[string]string{
			"alpha": "existing-alpha",
			"beta":  "existing-beta",
			"gamma": gammaVal,
		}
		if !reflect.DeepEqual(st.values, wantStored) {
			t.Fatalf("stored=%v want=%v", st.values, wantStored)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("overwrite replaces existing and still notes env shadow", func(t *testing.T) {
		st := &envShadowStore{
			fakeSecretStore: &fakeSecretStore{
				values: map[string]string{"alpha": "existing-alpha"},
				where:  map[string]string{},
			},
			envNames: map[string]string{"alpha": "TRANSFER_ALPHA_ENV"},
		}
		active = st
		defer func() { active = store1 }()
		args := append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile, "--overwrite")
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems := []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "overwritten"},
			{Name: "beta", Source: "file " + fixture, Status: "imported"},
			{Name: "gamma", Source: "file " + fixture, Status: "imported"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}
		if !strings.Contains(errOut, "alpha") || !strings.Contains(errOut, "environment variable still takes precedence") {
			t.Fatalf("stderr missing env note: %q", errOut)
		}
		wantStored := map[string]string{"alpha": alphaVal, "beta": betaVal, "gamma": gammaVal}
		if !reflect.DeepEqual(st.values, wantStored) {
			t.Fatalf("stored=%v want=%v", st.values, wantStored)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("dry run reports statuses and writes nothing", func(t *testing.T) {
		st := &fakeSecretStore{
			values: map[string]string{"alpha": "existing-alpha"},
			where:  map[string]string{},
		}
		active = st
		defer func() { active = store1 }()

		args := append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile, "--dry-run")
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems := []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "skipped"},
			{Name: "beta", Source: "file " + fixture, Status: "would-import"},
			{Name: "gamma", Source: "file " + fixture, Status: "would-import"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}

		args = append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile, "--dry-run", "--overwrite")
		code, out, errOut = runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		items = nil
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems = []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "would-overwrite"},
			{Name: "beta", Source: "file " + fixture, Status: "would-import"},
			{Name: "gamma", Source: "file " + fixture, Status: "would-import"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}
		if !reflect.DeepEqual(st.values, map[string]string{"alpha": "existing-alpha"}) {
			t.Fatalf("dry-run changed store: %v", st.values)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("wrong passphrase changes nothing", func(t *testing.T) {
		wrongFile := writePassphraseFile(t, root, "wrong.txt", "wrong-password-123\n")
		st := &fakeSecretStore{values: map[string]string{"preexisting": "preexisting-val"}, where: map[string]string{}}
		active = st
		defer func() { active = store1 }()
		args := append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", wrongFile)
		code, out, errOut := runCLI(t, args...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		if !strings.Contains(strings.ToLower(errOut), "passphrase") {
			t.Fatalf("stderr=%q", errOut)
		}
		if !reflect.DeepEqual(st.values, map[string]string{"preexisting": "preexisting-val"}) {
			t.Fatalf("wrong passphrase changed store: %v", st.values)
		}
		if strings.TrimSpace(out) != "" {
			t.Fatalf("stdout on decrypt failure: %q", out)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("tampered and truncated files change nothing", func(t *testing.T) {
		raw, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		truncated := append([]byte(nil), raw[:len(raw)/2]...)
		tampered := append([]byte(nil), raw...)
		marker := []byte(`"ciphertext":"`)
		idx := bytes.Index(tampered, marker)
		if idx < 0 {
			t.Fatal("fixture missing ciphertext")
		}
		pos := idx + len(marker)
		if tampered[pos] == 'A' {
			tampered[pos] = 'B'
		} else {
			tampered[pos] = 'A'
		}
		truncFile := filepath.Join(root, "truncated.bundle")
		tamperFile := filepath.Join(root, "tampered.bundle")
		if err := os.WriteFile(truncFile, truncated, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tamperFile, tampered, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			file string
		}{
			{name: "truncated", file: truncFile},
			{name: "tampered", file: tamperFile},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
				active = st
				defer func() { active = store1 }()
				args := append(append([]string{}, base...),
					"secret", "import", "--file", tc.file, "--passphrase-file", passFile)
				code, out, errOut := runCLI(t, args...)
				if code != exitError {
					t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
				}
				if len(st.values) != 0 {
					t.Fatalf("bad bundle changed store: %v", st.values)
				}
				if strings.TrimSpace(errOut) == "" {
					t.Fatal("expected error message")
				}
				assertNoSecretValues(t, secretValues, out, errOut)
			})
		}
	})

	t.Run("write failure marks failed and remaining not-attempted", func(t *testing.T) {
		st := &failingSetStore{
			fakeSecretStore: &fakeSecretStore{values: map[string]string{}, where: map[string]string{}},
			failName:        "beta",
		}
		active = st
		defer func() { active = store1 }()
		args := append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile)
		code, out, errOut := runCLI(t, args...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems := []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "imported"},
			{Name: "beta", Source: "file " + fixture, Status: "failed"},
			{Name: "gamma", Source: "file " + fixture, Status: "not-attempted"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}
		if !strings.Contains(errOut, "beta") {
			t.Fatalf("stderr=%q", errOut)
		}
		if !reflect.DeepEqual(st.values, map[string]string{"alpha": alphaVal}) {
			t.Fatalf("stored=%v", st.values)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("write failure keeps skipped entries skipped", func(t *testing.T) {
		st := &failingSetStore{
			fakeSecretStore: &fakeSecretStore{
				values: map[string]string{"gamma": "preexisting-val"},
				where:  map[string]string{},
			},
			failName: "beta",
		}
		active = st
		defer func() { active = store1 }()
		args := append(append([]string{}, base...),
			"--json", "secret", "import", "--file", fixture, "--passphrase-file", passFile)
		code, out, errOut := runCLI(t, args...)
		if code != exitError {
			t.Fatalf("exit=%d want=%d out=%q err=%q", code, exitError, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		wantItems := []secretImportItem{
			{Name: "alpha", Source: "file " + fixture, Status: "imported"},
			{Name: "beta", Source: "file " + fixture, Status: "failed"},
			{Name: "gamma", Source: "file " + fixture, Status: "skipped"},
		}
		if !reflect.DeepEqual(items, wantItems) {
			t.Fatalf("items=%+v want=%+v", items, wantItems)
		}
		wantStored := map[string]string{"alpha": alphaVal, "gamma": "preexisting-val"}
		if !reflect.DeepEqual(st.values, wantStored) {
			t.Fatalf("stored=%v want=%v", st.values, wantStored)
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})

	t.Run("human table output", func(t *testing.T) {
		st := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
		active = st
		defer func() { active = store1 }()
		args := append(append([]string{}, base...),
			"secret", "import", "--file", fixture, "--passphrase-file", passFile)
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		for _, w := range []string{"alpha", "file " + fixture, "imported"} {
			if !strings.Contains(out, w) {
				t.Fatalf("out missing %q:\n%s", w, out)
			}
		}
		assertNoSecretValues(t, secretValues, out, errOut)
	})
}

func TestSecretImportExistingModes(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{
		Schema: 1,
		Providers: []config.Provider{
			{ID: "p1", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{
				BaseURL: "http://127.0.0.1:1", Model: "m", Secret: "alpha",
			}},
		},
		Secrets: map[string]config.SecretSpec{
			"alpha": {Env: "MUSTER_TRANSFER_ALPHA_ENV"},
		},
	})
	base := []string{"--config-dir", configDir, "--state-dir", stateDir}
	dotenvPath := filepath.Join(root, ".env")
	if err := os.WriteFile(dotenvPath, []byte("MUSTER_TRANSFER_ALPHA_ENV=dotenv-val\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("from-env still works", func(t *testing.T) {
		t.Setenv("MUSTER_TRANSFER_ALPHA_ENV", "env-val")
		st := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
		d := baseDeps(now)
		d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
			return st
		}
		withDeps(t, d)
		args := append(append([]string{}, base...), "--json", "secret", "import", "--from-env")
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		want := []secretImportItem{{Name: "alpha", Source: "env MUSTER_TRANSFER_ALPHA_ENV", Status: "imported"}}
		if !reflect.DeepEqual(items, want) {
			t.Fatalf("items=%+v want=%+v", items, want)
		}
		if st.values["alpha"] != "env-val" {
			t.Fatalf("stored=%v", st.values)
		}
	})

	t.Run("dotenv still works", func(t *testing.T) {
		t.Setenv("MUSTER_TRANSFER_ALPHA_ENV", "")
		st := &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
		d := baseDeps(now)
		d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
			return st
		}
		withDeps(t, d)
		args := append(append([]string{}, base...), "--json", "secret", "import", "--dotenv", dotenvPath)
		code, out, errOut := runCLI(t, args...)
		if code != exitOK {
			t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
		}
		var items []secretImportItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, out)
		}
		want := []secretImportItem{{Name: "alpha", Source: "dotenv MUSTER_TRANSFER_ALPHA_ENV", Status: "imported"}}
		if !reflect.DeepEqual(items, want) {
			t.Fatalf("items=%+v want=%+v", items, want)
		}
		if st.values["alpha"] != "dotenv-val" {
			t.Fatalf("stored=%v", st.values)
		}
	})
}
