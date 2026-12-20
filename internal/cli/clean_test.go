package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/workspace"
)

func TestBareCleanKeepsUnfinishedJobs(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	withDeps(t, baseDeps(now))

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	jobsDir := filepath.Join(stateDir, "jobs")
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noGit := false

	writeJob := func(id string, meta jobMeta, workspaceChange string) {
		t.Helper()
		dir := filepath.Join(jobsDir, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if workspaceChange != "-" {
			if _, err := workspace.Create(repo, dir, workspace.Options{UseGit: &noGit}); err != nil {
				t.Fatal(err)
			}
			if workspaceChange != "" {
				if err := os.WriteFile(filepath.Join(dir, "work", "f.txt"), []byte(workspaceChange), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		if meta.ID == "" {
			return // no job.json
		}
		b, _ := json.Marshal(meta)
		if err := os.WriteFile(filepath.Join(dir, "job.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	created := now.Add(-time.Hour).Format(time.RFC3339)
	stale := now.Add(-48 * time.Hour).Format(time.RFC3339)
	agentJob := func(id, status, at string) jobMeta {
		return jobMeta{ID: id, Kind: "agent", Repo: repo, Status: status, CreatedAt: at}
	}

	writeJob("taken", agentJob("taken", "taken", created), "y\n")
	writeJob("api", jobMeta{ID: "api", Kind: "api", Status: "ok", CreatedAt: created}, "-")
	writeJob("failed-empty", agentJob("failed-empty", "failed", created), "")
	writeJob("no-provider", agentJob("no-provider", "no-provider", created), "-")
	writeJob("stale-running", agentJob("stale-running", "running", stale), "")
	writeJob("ok-changes", agentJob("ok-changes", "ok", created), "y\n")
	writeJob("partial-changes", agentJob("partial-changes", "partial", created), "y\n")
	writeJob("running", agentJob("running", "running", created), "")
	writeJob("no-meta", jobMeta{}, "-")

	code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "clean")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	var res struct {
		Removed []string    `json:"removed"`
		Kept    []cleanKept `json:"kept"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	wantRemoved := map[string]bool{"taken": true, "api": true, "failed-empty": true, "no-provider": true, "stale-running": true}
	wantKept := map[string]string{"ok-changes": "1 change not taken", "partial-changes": "1 change not taken", "running": "running", "no-meta": "cannot read job.json"}
	if len(res.Removed) != len(wantRemoved) {
		t.Fatalf("removed=%v", res.Removed)
	}
	for _, id := range res.Removed {
		if !wantRemoved[id] {
			t.Fatalf("removed %s; removed=%v", id, res.Removed)
		}
		if _, err := os.Stat(filepath.Join(jobsDir, id)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists", id)
		}
	}
	if len(res.Kept) != len(wantKept) {
		t.Fatalf("kept=%v", res.Kept)
	}
	for _, k := range res.Kept {
		if !strings.HasPrefix(k.Reason, wantKept[k.ID]) {
			t.Fatalf("kept %s reason %q, want prefix %q", k.ID, k.Reason, wantKept[k.ID])
		}
		if _, err := os.Stat(filepath.Join(jobsDir, k.ID)); err != nil {
			t.Fatalf("%s was removed: %v", k.ID, err)
		}
	}

	// Human output names the kept jobs; naming a job still removes it.
	_, out, _ = runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "clean")
	if !strings.Contains(out, "kept ok-changes: 1 change not taken; muster take ok-changes, or muster clean ok-changes") {
		t.Fatalf("out=%q", out)
	}
	if code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "clean", "ok-changes"); code != exitOK {
		t.Fatalf("clean JOB exit=%d out=%s err=%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(jobsDir, "ok-changes")); !os.IsNotExist(err) {
		t.Fatalf("ok-changes still exists")
	}
}
