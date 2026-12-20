package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/setup"
)

func TestListColumnsAligned(t *testing.T) {
	withDeps(t, baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)))
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "a", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 1, API: &config.APISpec{BaseURL: "http://x", Model: "m"}},
		{ID: "a-much-longer-id", Kind: "api", Capabilities: []string{"text", "review"}, Cost: "paid", DataPolicy: "trains", Order: 2, API: &config.APISpec{BaseURL: "http://x", Model: "m"}},
	}})
	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", filepath.Join(root, "state"), "list")
	if code != exitOK {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines=%q", lines)
	}
	if strings.Contains(out, "\t") {
		t.Fatalf("output still has tabs: %q", out)
	}
	for _, col := range []string{"kind=", "cost=", "availability="} {
		if i, j := strings.Index(lines[0], col), strings.Index(lines[1], col); i != j || i < 0 {
			t.Fatalf("%s at %d and %d:\n%s", col, i, j, out)
		}
	}
}

func TestSetupKeepsInvalidConfig(t *testing.T) {
	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	d.lookPath = func(name string) (string, error) {
		if name == "opencode" {
			return "/usr/bin/opencode", nil
		}
		return "", os.ErrNotExist
	}
	withDeps(t, d)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(configDir, "providers.json")
	broken := []byte("{\"schema\": 1, \"providers\": [{\"id\": \"mine\",}]}\n")
	if err := os.WriteFile(path, broken, 0o600); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", filepath.Join(root, "state"), "setup", "--none")
	if code != exitError {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
	}
	if !strings.Contains(errOut, path) || !strings.Contains(errOut, "Fix the file") {
		t.Fatalf("stderr=%q", errOut)
	}
	if strings.Contains(out, "Detected CLIs") {
		t.Fatalf("setup went on: out=%q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(broken) {
		t.Fatalf("config changed: %q, %v", got, err)
	}
}

func TestPrintSetupReportNPMLine(t *testing.T) {
	tests := []struct {
		name   string
		report setup.Report
		want   string
	}{
		{
			name:   "npm found",
			report: setup.Report{Managers: map[string]bool{"npm": true}},
			want:   "  npm     found\n",
		},
		{
			name: "npm found but global folder read-only",
			report: setup.Report{
				Managers:          map[string]bool{"npm": true},
				NPMGlobalDir:      "/usr/local/lib/node_modules",
				NPMGlobalReadOnly: true,
			},
			want: "  npm     found, but /usr/local/lib/node_modules is not writable\n",
		},
		{
			name:   "npm missing",
			report: setup.Report{Managers: map[string]bool{}},
			want:   "  npm     missing\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			printSetupReport(&b, tt.report)
			if !strings.Contains(b.String(), tt.want) {
				t.Fatalf("report = %q, want line %q", b.String(), tt.want)
			}
		})
	}
}

func TestPrintSetupReportCLIThatDoesNotRun(t *testing.T) {
	report := setup.Report{
		CLIs: []setup.CLIStatus{
			{ID: "opencode", Installed: true, Version: "opencode v2.2.0", Path: "/usr/local/bin/opencode"},
			{ID: "copilot", Installed: true, Path: "/usr/local/bin/copilot", RunErr: "copilot --version: signal: abort trap"},
		},
		Managers: map[string]bool{},
	}
	var b strings.Builder
	printSetupReport(&b, report)
	for _, want := range []string{
		"  opencode  installed  opencode v2.2.0  /usr/local/bin/opencode\n",
		"  copilot   installed  /usr/local/bin/copilot\n    does not run: copilot --version: signal: abort trap\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("report = %q, want %q", b.String(), want)
		}
	}
}
