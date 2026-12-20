//go:build !windows

package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
)

// TestRunAgentFallbackOnRealProcessOutput runs real processes through
// agent.Run: the first agent prints a usage-limit message with a retry hint
// and exits non-zero, the second edits a file. The limit must be read from
// the output, the provider disabled until the hinted time, and the change
// must come from the second agent.
func TestRunAgentFallbackOnRealProcessOutput(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	withDeps(t, baseDeps(now))

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(root, "brief.md")
	if err := os.WriteFile(brief, []byte("edit a.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "tired", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Order: 1,
			Command: []string{"/bin/sh", "-c", "echo 'Error: usage limit reached, try again in 2 hours' >&2; exit 1"}},
		{ID: "fresh", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Order: 2,
			Command: []string{"/bin/sh", "-c", "echo new > a.txt"}},
	}})

	code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir,
		"run", "--auto", "--kind", "agent", "--cap", "code", "--repo", repo, "--brief", brief)
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	r := decodeRun(t, out)
	if r.Provider != "fresh" {
		t.Fatalf("run = %+v", r)
	}
	// agent.Run reads the retry hint against the real clock, not the CLI's.
	ps := disabledTill(t, stateDir, "tired", now)
	want := time.Now().Add(2 * time.Hour)
	if ps.DisabledTill == nil || ps.DisabledTill.Sub(want).Abs() > time.Minute {
		t.Fatalf("tired disabled_till = %v, want about %v", ps.DisabledTill, want)
	}
	if ps.Reason == "" {
		t.Fatal("tired has no disable reason")
	}
	if b, err := os.ReadFile(filepath.Join(repo, "a.txt")); err != nil || string(b) != "old\n" {
		t.Fatalf("source changed before take: %q %v", b, err)
	}
}
