package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/agent"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/secret"
)

func TestRunAgentNoChangeStatus(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		runAgent   func(workdir, logPath string) (agent.Result, error)
		wantStatus string
		wantReason string
		wantExit   int
	}{
		{
			name: "agent changes workspace reports ok",
			runAgent: func(workdir, logPath string) (agent.Result, error) {
				if err := os.WriteFile(filepath.Join(workdir, "hello.txt"), []byte("changed\n"), 0o644); err != nil {
					return agent.Result{}, err
				}
				_ = os.WriteFile(logPath, []byte("ok\n"), 0o600)
				return agent.Result{ExitCode: 0, Duration: 10 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindOK}}, nil
			},
			wantStatus: "ok",
			wantReason: "",
			wantExit:   exitOK,
		},
		{
			name: "agent exits 0 without changes reports no_change",
			runAgent: func(workdir, logPath string) (agent.Result, error) {
				_ = os.WriteFile(logPath, []byte("did nothing\n"), 0o600)
				return agent.Result{ExitCode: 0, Duration: 10 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindOK}}, nil
			},
			wantStatus: "no_change",
			wantReason: "agent finished without changing the workspace",
			wantExit:   exitOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDeps(now)
			d.runAgent = func(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (agent.Result, error) {
				return tt.runAgent(workdir, logPath)
			}
			withDeps(t, d)

			root := t.TempDir()
			configDir := filepath.Join(root, "config")
			stateDir := filepath.Join(root, "state")
			repo := filepath.Join(root, "repo")
			if err := os.MkdirAll(repo, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("original\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			brief := filepath.Join(root, "brief.md")
			if err := os.WriteFile(brief, []byte("do it\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
				{ID: "a", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Command: []string{"fake-agent"}},
			}})

			code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir,
				"run", "--provider", "a", "--kind", "agent", "--repo", repo, "--brief", brief)
			if code != tt.wantExit {
				t.Fatalf("exit=%d want=%d out=%s err=%s", code, tt.wantExit, out, errOut)
			}

			var r runJSONResult
			if err := json.Unmarshal([]byte(out), &r); err != nil {
				t.Fatalf("json: %v out=%s", err, out)
			}
			if r.Status != tt.wantStatus {
				t.Fatalf("status=%q want=%q result=%+v err=%s", r.Status, tt.wantStatus, r, errOut)
			}
			if r.Reason != tt.wantReason {
				t.Fatalf("reason=%q want=%q result=%+v", r.Reason, tt.wantReason, r)
			}
			if r.ExitCode != tt.wantExit {
				t.Fatalf("exit_code=%d want=%d result=%+v", r.ExitCode, tt.wantExit, r)
			}

			meta, err := loadJobMeta(r.JobDir)
			if err != nil {
				t.Fatalf("loadJobMeta: %v", err)
			}
			if meta.Status != tt.wantStatus {
				t.Fatalf("job.json status=%q want=%q", meta.Status, tt.wantStatus)
			}
		})
	}
}
