package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDetect(t *testing.T) {
	ctx := context.Background()
	env := Env{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			switch name {
			case "opencode", "npm", "node":
				return "/usr/bin/" + name, nil
			default:
				return "", errors.New("not found")
			}
		},
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			if interactive {
				t.Fatalf("detect should not run interactive: %v", argv)
			}
			switch strings.Join(argv, " ") {
			case "opencode --version":
				return []byte("opencode 1.2.3\nextra\n"), nil
			case "node --version":
				return []byte("v22.1.0\n"), nil
			default:
				return nil, errors.New("unexpected command")
			}
		},
	}

	report := Detect(ctx, env)
	if !report.Managers["npm"] {
		t.Fatal("expected npm present")
	}
	if report.Managers["brew"] {
		t.Fatal("expected brew absent")
	}
	if report.NodeVersion != "v22.1.0" {
		t.Fatalf("node version = %q", report.NodeVersion)
	}

	var op, gem, cod CLIStatus
	for _, st := range report.CLIs {
		switch st.ID {
		case "opencode":
			op = st
		case "gemini":
			gem = st
		case "codex":
			cod = st
		}
	}
	if !op.Installed || op.Version != "opencode 1.2.3" {
		t.Fatalf("opencode status = %+v", op)
	}
	if gem.Installed {
		t.Fatalf("gemini should not be installed: %+v", gem)
	}
	if cod.Installed {
		t.Fatalf("codex should not be installed: %+v", cod)
	}
	if len(gem.Requires) != 1 || !gem.Requires[0].Met {
		t.Fatalf("gemini node prereq should be met: %+v", gem.Requires)
	}
}

func TestDetectVersionTrimsAndLimits(t *testing.T) {
	ctx := context.Background()
	long := strings.Repeat("x", 200)
	env := Env{
		GOOS: "darwin",
		LookPath: func(name string) (string, error) {
			if name == "codex" {
				return "/bin/codex", nil
			}
			return "", errors.New("not found")
		},
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			return []byte(long + "\nsecond"), nil
		},
	}
	report := Detect(ctx, env)
	for _, st := range report.CLIs {
		if st.ID == "codex" {
			if !st.Installed {
				t.Fatal("codex not installed")
			}
			if len(st.Version) != 80 {
				t.Fatalf("version len = %d, want 80", len(st.Version))
			}
			return
		}
	}
	t.Fatal("codex status not found")
}

func TestVersionSatisfies(t *testing.T) {
	tests := []struct {
		have string
		min  string
		want bool
	}{
		{"v22.1.0", "20", true},
		{"v20.0.0", "20", true},
		{"v19.9.9", "20", false},
		{"20.1", "20.0.0", true},
		{"20.0.1", "20.0.0", true},
		{"20.0.0", "20.0.1", false},
		{"v18.17.1", "22", false},
		{"10.0.0", "9.9.9", true},
		{"", "20", false},
		{"v22.0.0", "", true},
		{"garbage", "20", false},
		{"V21.0.0", "20", true},
		{"1.2.3-beta", "1.2.3", true},
		{"1.2.2", "1.2.3", false},
	}
	for _, tt := range tests {
		got := versionSatisfies(tt.have, tt.min)
		if got != tt.want {
			t.Errorf("versionSatisfies(%q,%q) = %v, want %v", tt.have, tt.min, got, tt.want)
		}
	}
}

func TestPlanRecipeChoice(t *testing.T) {
	allIDs := []string{"opencode", "codex", "gemini", "copilot"}
	baseReport := Report{
		CLIs: []CLIStatus{
			{ID: "opencode"},
			{ID: "codex"},
			{ID: "gemini", Requires: []RequirementStatus{{Executable: "node", MinVersion: "20", HaveVersion: "v22.0.0", Met: true}}},
			{ID: "copilot", Requires: []RequirementStatus{{Executable: "node", MinVersion: "22", HaveVersion: "v22.0.0", Met: true}}},
		},
		Managers:    map[string]bool{"npm": true, "brew": true, "winget": false, "scoop": false},
		NodeVersion: "v22.0.0",
	}

	tests := []struct {
		name    string
		goos    string
		report  Report
		sel     Selection
		want    map[string][]string // cli -> argv (nil means no argv)
		wantMsg map[string]string   // cli -> substring in message
	}{
		{
			name:   "linux prefers first matching recipe (npm present)",
			goos:   "linux",
			report: baseReport,
			sel:    Selection{All: true},
			want: map[string][]string{
				"opencode": {"npm", "install", "-g", "opencode-ai"},
				"codex":    {"npm", "install", "-g", "@openai/codex"},
				"gemini":   {"npm", "install", "-g", "@google/gemini-cli"},
				"copilot":  {"npm", "install", "-g", "@github/copilot"},
			},
		},
		{
			name: "darwin brew fallback when npm missing",
			goos: "darwin",
			report: Report{
				CLIs:        baseReport.CLIs,
				Managers:    map[string]bool{"npm": false, "brew": true, "winget": false, "scoop": false},
				NodeVersion: "",
			},
			sel: Selection{All: true},
			want: map[string][]string{
				"opencode": {"brew", "install", "anomalyco/tap/opencode"},
				"codex":    {"brew", "install", "--cask", "codex"},
				"gemini":   nil, // needs node for npm, no brew recipe
				"copilot":  {"brew", "install", "--cask", "copilot-cli"},
			},
			wantMsg: map[string]string{
				"gemini": "Node.js 20+",
			},
		},
		{
			name: "windows winget/scoop choice",
			goos: "windows",
			report: Report{
				CLIs:        baseReport.CLIs,
				Managers:    map[string]bool{"npm": false, "brew": false, "winget": true, "scoop": true},
				NodeVersion: "",
			},
			sel: Selection{All: true},
			want: map[string][]string{
				"opencode": {"scoop", "install", "extras/opencode"},
				"codex":    nil, // no windows recipe
				"gemini":   nil,
				"copilot":  {"winget", "install", "GitHub.Copilot"},
			},
			wantMsg: map[string]string{
				"codex": "npm not found",
			},
		},
		{
			name: "npm skipped when node too old",
			goos: "linux",
			report: Report{
				CLIs: []CLIStatus{
					{ID: "opencode"},
					{ID: "codex"},
					{ID: "gemini", Requires: []RequirementStatus{{Executable: "node", MinVersion: "20", HaveVersion: "v18.0.0", Met: false}}},
					{ID: "copilot", Requires: []RequirementStatus{{Executable: "node", MinVersion: "22", HaveVersion: "v18.0.0", Met: false}}},
				},
				Managers:    map[string]bool{"npm": true, "brew": false},
				NodeVersion: "v18.0.0",
			},
			sel: Selection{All: true},
			want: map[string][]string{
				"opencode": {"npm", "install", "-g", "opencode-ai"}, // no node req
				"codex":    {"npm", "install", "-g", "@openai/codex"},
				"gemini":   nil,
				"copilot":  nil,
			},
			wantMsg: map[string]string{
				"gemini":  "Node.js 20+ required",
				"copilot": "Node.js 22+ required",
			},
		},
		{
			name: "npm skipped when node missing",
			goos: "linux",
			report: Report{
				CLIs:        baseReport.CLIs,
				Managers:    map[string]bool{"npm": true, "brew": false},
				NodeVersion: "",
			},
			sel: Selection{Only: []string{"gemini"}},
			want: map[string][]string{
				"gemini": nil,
			},
			wantMsg: map[string]string{
				"gemini": "install Node.js 20+ first",
			},
		},
		{
			name:   "selection none returns nil",
			goos:   "linux",
			report: baseReport,
			sel:    Selection{None: true},
			want:   map[string][]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := Env{GOOS: tt.goos}
			steps := Plan(tt.report, env, tt.sel)
			if tt.sel.None {
				if len(steps) != 0 {
					t.Fatalf("expected no steps, got %v", steps)
				}
				return
			}
			got := map[string][]string{}
			for _, s := range steps {
				got[s.CLI] = append([]string(nil), s.Argv...)
			}
			// Only check requested IDs.
			for id, wantArgv := range tt.want {
				gotArgv, ok := got[id]
				if !ok {
					t.Fatalf("missing step for %s; steps=%v", id, steps)
				}
				if !reflect.DeepEqual(gotArgv, wantArgv) {
					t.Fatalf("step %s argv = %v, want %v", id, gotArgv, wantArgv)
				}
				if msgSub := tt.wantMsg[id]; msgSub != "" {
					// find step
					var msg string
					for _, s := range steps {
						if s.CLI == id {
							msg = s.Message
						}
					}
					if !strings.Contains(msg, msgSub) {
						t.Fatalf("step %s message = %q, want substring %q", id, msg, msgSub)
					}
				}
			}
			_ = allIDs
		})
	}
}

func TestPlanSkipsInstalled(t *testing.T) {
	report := Report{
		CLIs: []CLIStatus{
			{ID: "opencode", Installed: true},
			{ID: "codex", Installed: false},
			{ID: "gemini", Installed: false},
			{ID: "copilot", Installed: false},
		},
		Managers:    map[string]bool{"npm": true},
		NodeVersion: "v22.0.0",
	}
	steps := Plan(report, Env{GOOS: "linux"}, Selection{All: true})
	for _, s := range steps {
		if s.CLI == "opencode" {
			t.Fatalf("installed cli should not be planned: %+v", s)
		}
	}
}

func TestExecuteDryRunRunsNothing(t *testing.T) {
	var ran []string
	env := Env{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			ran = append(ran, strings.Join(argv, " "))
			return nil, nil
		},
		Out: &strings.Builder{},
		Now: func() time.Time { return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC) },
	}
	steps := []Step{{CLI: "opencode", Argv: []string{"npm", "install", "-g", "opencode-ai"}, Source: "https://example.com"}}
	res := Execute(context.Background(), env, steps, func(Step) bool { return true }, true)
	if len(ran) != 0 {
		t.Fatalf("ran = %v, want none", ran)
	}
	if len(res) != 1 || !res[0].DryRun || !res[0].Skipped || res[0].Ran {
		t.Fatalf("result = %+v", res[0])
	}
}

func TestExecuteAskNoRunsNothing(t *testing.T) {
	var ran []string
	env := Env{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			ran = append(ran, strings.Join(argv, " "))
			return nil, nil
		},
		Out: &strings.Builder{},
	}
	steps := []Step{{CLI: "codex", Argv: []string{"npm", "install", "-g", "@openai/codex"}}}
	res := Execute(context.Background(), env, steps, func(Step) bool { return false }, false)
	if len(ran) != 0 {
		t.Fatalf("ran = %v, want none", ran)
	}
	if len(res) != 1 || res[0].Confirmed || !res[0].Skipped || res[0].Ran {
		t.Fatalf("result = %+v", res[0])
	}
}

func TestExecuteElevationNeverRuns(t *testing.T) {
	var ran []string
	var asked bool
	env := Env{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			ran = append(ran, strings.Join(argv, " "))
			return nil, nil
		},
		Out: &strings.Builder{},
	}
	steps := []Step{{
		CLI:            "opencode",
		Argv:           []string{"sudo", "npm", "install", "-g", "opencode-ai"},
		NeedsElevation: true,
		Message:        "needs elevation; run manually",
	}}
	res := Execute(context.Background(), env, steps, func(Step) bool { asked = true; return true }, false)
	if asked {
		t.Fatal("should not ask for elevated step")
	}
	if len(ran) != 0 {
		t.Fatalf("ran = %v, want none", ran)
	}
	if len(res) != 1 || !res[0].Skipped || res[0].Ran {
		t.Fatalf("result = %+v", res[0])
	}
}

func TestExecuteRunsAndRedetects(t *testing.T) {
	var ran []string
	lookups := 0
	env := Env{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "opencode" {
				lookups++
				return "/usr/bin/opencode", nil
			}
			return "", errors.New("not found")
		},
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			if !interactive {
				t.Fatal("install should be interactive")
			}
			ran = append(ran, strings.Join(argv, " "))
			return []byte("ok\n"), nil
		},
		Out: &strings.Builder{},
		Now: func() time.Time { return time.Date(2026, 12, 19, 1, 2, 3, 0, time.UTC) },
	}
	steps := []Step{{CLI: "opencode", Argv: []string{"npm", "install", "-g", "opencode-ai"}, Source: "https://github.com/anomalyco/opencode"}}
	res := Execute(context.Background(), env, steps, func(Step) bool { return true }, false)
	if len(ran) != 1 {
		t.Fatalf("ran = %v", ran)
	}
	if len(res) != 1 {
		t.Fatalf("results len = %d", len(res))
	}
	r := res[0]
	if !r.Ran || !r.Confirmed || r.Skipped || !r.Installed || r.Err != "" {
		t.Fatalf("result = %+v", r)
	}
	if r.Time.IsZero() {
		t.Fatal("time not set")
	}
	if lookups == 0 {
		t.Fatal("expected re-detect lookup")
	}
}

func TestExecuteReportsRunError(t *testing.T) {
	env := Env{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			return []byte("boom"), errors.New("exit 1")
		},
		Out: &strings.Builder{},
	}
	res := Execute(context.Background(), env, []Step{{CLI: "codex", Argv: []string{"npm", "i", "-g", "@openai/codex"}}}, func(Step) bool { return true }, false)
	if len(res) != 1 || res[0].Err == "" || res[0].Installed {
		t.Fatalf("result = %+v", res[0])
	}
}

func TestRecordInstalledAppend(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	results := []StepResult{
		{Step: Step{CLI: "opencode", Argv: []string{"npm", "install", "-g", "opencode-ai"}}, Ran: true, Installed: true, Time: now},
		{Step: Step{CLI: "codex", Argv: []string{"npm", "install", "-g", "@openai/codex"}}, Ran: true, Err: "boom", Time: now}, // should not record
		{Step: Step{CLI: "gemini", Argv: []string{"npm", "install", "-g", "@google/gemini-cli"}}, Skipped: true, Time: now},    // should not record
	}
	if err := RecordInstalled(dir, results); err != nil {
		t.Fatalf("RecordInstalled: %v", err)
	}
	// Append another.
	results2 := []StepResult{
		{Step: Step{CLI: "copilot", Argv: []string{"brew", "install", "--cask", "copilot-cli"}}, Ran: true, Installed: true, Time: now.Add(time.Hour)},
	}
	if err := RecordInstalled(dir, results2); err != nil {
		t.Fatalf("RecordInstalled 2: %v", err)
	}

	b, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var records []InstalledRecord
	if err := json.Unmarshal(b, &records); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, b)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2: %+v", len(records), records)
	}
	if records[0].CLI != "opencode" || records[1].CLI != "copilot" {
		t.Fatalf("records = %+v", records)
	}
	if !reflect.DeepEqual(records[0].Argv, []string{"npm", "install", "-g", "opencode-ai"}) {
		t.Fatalf("argv = %v", records[0].Argv)
	}
}

func TestRecordInstalledNoSuccessIsNoop(t *testing.T) {
	dir := t.TempDir()
	err := RecordInstalled(dir, []StepResult{{Step: Step{CLI: "x"}, Skipped: true}})
	if err != nil {
		t.Fatalf("RecordInstalled: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "installed.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no file, stat err=%v", err)
	}
}
