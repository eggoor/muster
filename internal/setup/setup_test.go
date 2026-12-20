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

func TestDetectCLIThatDoesNotRun(t *testing.T) {
	tests := []struct {
		name        string
		out         string
		err         error
		wantVersion string
		wantRunErr  string
	}{
		{name: "runs", out: "copilot 1.0.129\n", wantVersion: "copilot 1.0.129"},
		{
			name:       "crashes with output",
			out:        "dyld[1]: failed to set up thread local variables\n",
			err:        errors.New("signal: abort trap"),
			wantRunErr: "copilot --version: signal: abort trap: dyld[1]: failed to set up thread local variables",
		},
		{
			name:       "fails silently",
			err:        errors.New("exit status 1"),
			wantRunErr: "copilot --version: exit status 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := Env{
				GOOS: "darwin",
				LookPath: func(name string) (string, error) {
					if name == "copilot" {
						return "/usr/local/bin/copilot", nil
					}
					return "", errors.New("not found")
				},
				Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
					if strings.Join(argv, " ") == "copilot --version" {
						return []byte(tt.out), tt.err
					}
					return nil, errors.New("unexpected command")
				},
			}
			for _, st := range Detect(context.Background(), env).CLIs {
				if st.ID != "copilot" {
					continue
				}
				if !st.Installed || st.Version != tt.wantVersion || st.RunErr != tt.wantRunErr {
					t.Fatalf("status = %+v, want version %q run error %q", st, tt.wantVersion, tt.wantRunErr)
				}
				return
			}
			t.Fatal("copilot status not found")
		})
	}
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
		goarch  string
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
			name: "darwin brew fallback when npm global folder is not writable",
			goos: "darwin",
			report: Report{
				CLIs:              baseReport.CLIs,
				Managers:          map[string]bool{"npm": true, "brew": true},
				NodeVersion:       "v22.0.0",
				NPMGlobalDir:      "/usr/local/lib/node_modules",
				NPMGlobalReadOnly: true,
			},
			sel: Selection{All: true},
			want: map[string][]string{
				"opencode": {"brew", "install", "anomalyco/tap/opencode"},
				"codex":    {"brew", "install", "--cask", "codex"},
				"gemini":   nil, // npm is its only recipe
				"copilot":  {"brew", "install", "--cask", "copilot-cli"},
			},
			wantMsg: map[string]string{
				"gemini": "/usr/local/lib/node_modules, which you cannot write to",
			},
		},
		{
			name: "linux npm global folder not writable and no fallback",
			goos: "linux",
			report: Report{
				CLIs:              baseReport.CLIs,
				Managers:          map[string]bool{"npm": true},
				NodeVersion:       "v22.0.0",
				NPMGlobalDir:      "/usr/lib/node_modules",
				NPMGlobalReadOnly: true,
			},
			sel: Selection{Only: []string{"codex"}},
			want: map[string][]string{
				"codex": nil,
			},
			wantMsg: map[string]string{
				"codex": "npm config set prefix ~/.npm-global",
			},
		},
		{
			name: "windows npm global folder not writable",
			goos: "windows",
			report: Report{
				CLIs:              baseReport.CLIs,
				Managers:          map[string]bool{"npm": true},
				NodeVersion:       "v22.0.0",
				NPMGlobalDir:      `C:\Program Files\nodejs\node_modules`,
				NPMGlobalReadOnly: true,
			},
			sel: Selection{Only: []string{"gemini"}},
			want: map[string][]string{
				"gemini": nil,
			},
			wantMsg: map[string]string{
				"gemini": `npm config set prefix %APPDATA%\npm`,
			},
		},
		{
			name:   "copilot is not offered on intel macs",
			goos:   "darwin",
			goarch: "amd64",
			report: baseReport,
			sel:    Selection{Only: []string{"copilot"}},
			want: map[string][]string{
				"copilot": nil,
			},
			wantMsg: map[string]string{
				"copilot": "GitHub Copilot CLI does not run on darwin/amd64: its Intel macOS binary",
			},
		},
		{
			name:   "copilot uses npm on apple silicon",
			goos:   "darwin",
			goarch: "arm64",
			report: baseReport,
			sel:    Selection{Only: []string{"copilot"}},
			want: map[string][]string{
				"copilot": {"npm", "install", "-g", "@github/copilot"},
			},
		},
		{
			name:   "agy installs with brew on darwin",
			goos:   "darwin",
			report: baseReport,
			sel:    Selection{Only: []string{"agy"}},
			want: map[string][]string{
				"agy": {"brew", "install", "--cask", "antigravity-cli"},
			},
		},
		{
			name:   "agy has no recipe on linux",
			goos:   "linux",
			report: baseReport,
			sel:    Selection{Only: []string{"agy"}},
			want: map[string][]string{
				"agy": nil,
			},
			wantMsg: map[string]string{
				"agy": "no install recipe for linux",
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
			env := Env{GOOS: tt.goos, GOARCH: tt.goarch}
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
			cmd := strings.Join(argv, " ")
			if !interactive {
				if cmd != "opencode --version" {
					t.Fatalf("unexpected non-interactive command %q", cmd)
				}
				return []byte("opencode 1.2.3\n"), nil
			}
			ran = append(ran, cmd)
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
	if !r.Ran || !r.Confirmed || r.Skipped || !r.Installed || r.Err != "" || r.Broken {
		t.Fatalf("result = %+v", r)
	}
	if r.Time.IsZero() {
		t.Fatal("time not set")
	}
	if lookups == 0 {
		t.Fatal("expected re-detect lookup")
	}
}

func TestExecuteChecksInstalledCLIRuns(t *testing.T) {
	tests := []struct {
		name       string
		versionOut string
		versionErr error
		wantBroken bool
		wantErr    string // substring of BrokenErr and of the printed line
	}{
		{name: "version works", versionOut: "copilot 1.0.129\n"},
		{
			name:       "crash with output",
			versionOut: "dyld[1]: failed to set up thread local variables\nmore\n",
			versionErr: errors.New("signal: abort trap"),
			wantBroken: true,
			wantErr:    "copilot --version: signal: abort trap: dyld[1]: failed to set up thread local variables",
		},
		{
			name:       "failure without output",
			versionErr: errors.New("exit status 1"),
			wantBroken: true,
			wantErr:    "copilot --version: exit status 1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := &strings.Builder{}
			env := Env{
				GOOS:     "darwin",
				LookPath: func(string) (string, error) { return "/usr/local/bin/copilot", nil },
				Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
					if interactive {
						return nil, nil
					}
					if got := strings.Join(argv, " "); got != "copilot --version" {
						t.Fatalf("unexpected check command %q", got)
					}
					return []byte(tt.versionOut), tt.versionErr
				},
				Out: out,
			}
			steps := []Step{{CLI: "copilot", Argv: []string{"brew", "install", "--cask", "copilot-cli"}}}
			res := Execute(context.Background(), env, steps, func(Step) bool { return true }, false)
			r := res[0]
			if !r.Installed || r.Err != "" {
				t.Fatalf("result = %+v", r)
			}
			if r.Broken != tt.wantBroken {
				t.Fatalf("Broken = %v, want %v (%+v)", r.Broken, tt.wantBroken, r)
			}
			if !tt.wantBroken {
				if r.BrokenErr != "" || !strings.Contains(out.String(), "  -> installed\n") {
					t.Fatalf("BrokenErr = %q, out = %q", r.BrokenErr, out.String())
				}
				return
			}
			if !strings.Contains(r.BrokenErr, tt.wantErr) {
				t.Fatalf("BrokenErr = %q, want substring %q", r.BrokenErr, tt.wantErr)
			}
			if strings.Contains(r.BrokenErr, "more") {
				t.Fatalf("BrokenErr should keep only the first line: %q", r.BrokenErr)
			}
			if !strings.Contains(out.String(), "installed, but it does not run: "+tt.wantErr) {
				t.Fatalf("out = %q", out.String())
			}
			// A broken CLI is still recorded, so it can be removed later.
			dir := t.TempDir()
			if err := RecordInstalled(dir, res); err != nil {
				t.Fatal(err)
			}
			recs, err := readInstalledRecords(filepath.Join(dir, "installed.json"))
			if err != nil || len(recs) != 1 || recs[0].CLI != "copilot" {
				t.Fatalf("records = %+v, err = %v", recs, err)
			}
		})
	}
}

func TestDetectNPMGlobalDir(t *testing.T) {
	tests := []struct {
		name         string
		goos         string
		npm          bool
		prefixOut    string
		prefixErr    error
		writable     bool
		wantDir      string
		wantReadOnly bool
		wantProbe    bool
	}{
		{
			name: "unix prefix not writable", goos: "darwin", npm: true,
			prefixOut: "/usr/local\n", writable: false,
			wantDir: filepath.Join("/usr/local", "lib", "node_modules"), wantReadOnly: true, wantProbe: true,
		},
		{
			name: "unix prefix writable", goos: "linux", npm: true,
			prefixOut: "/home/u/.nvm/versions/node/v22.0.0\n", writable: true,
			wantDir: filepath.Join("/home/u/.nvm/versions/node/v22.0.0", "lib", "node_modules"), wantProbe: true,
		},
		{
			name: "windows prefix", goos: "windows", npm: true,
			prefixOut: "C:\\Users\\u\\AppData\\Roaming\\npm\r\n", writable: true,
			wantDir: filepath.Join(`C:\Users\u\AppData\Roaming\npm`, "node_modules"), wantProbe: true,
		},
		{
			name: "prefix command fails", goos: "linux", npm: true,
			prefixErr: errors.New("exit status 1"),
		},
		{
			name: "empty prefix", goos: "linux", npm: true, prefixOut: "\n",
		},
		{
			name: "npm missing", goos: "linux",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probed := ""
			env := Env{
				GOOS: tt.goos,
				LookPath: func(name string) (string, error) {
					if name == "npm" && tt.npm {
						return "/usr/bin/npm", nil
					}
					return "", errors.New("not found")
				},
				Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
					if strings.Join(argv, " ") == "npm config get prefix" {
						if !tt.npm {
							t.Fatal("asked npm for its prefix without npm")
						}
						return []byte(tt.prefixOut), tt.prefixErr
					}
					return nil, errors.New("unexpected command")
				},
				Writable: func(dir string) bool {
					probed = dir
					return tt.writable
				},
			}
			report := Detect(context.Background(), env)
			if report.NPMGlobalDir != tt.wantDir || report.NPMGlobalReadOnly != tt.wantReadOnly {
				t.Fatalf("dir = %q read-only = %v, want %q %v", report.NPMGlobalDir, report.NPMGlobalReadOnly, tt.wantDir, tt.wantReadOnly)
			}
			if (probed != "") != tt.wantProbe || (tt.wantProbe && probed != tt.wantDir) {
				t.Fatalf("probed %q, want probe of %q: %v", probed, tt.wantDir, tt.wantProbe)
			}
		})
	}
}

func TestDirWritable(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	readOnly := filepath.Join(root, "ro")
	if err := os.Mkdir(readOnly, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o755) })
	// Root and Windows ignore the directory mode bits checked here.
	modeBitsApply := os.Getuid() > 0

	tests := []struct {
		name string
		dir  string
		want bool
		skip bool
	}{
		{name: "existing dir", dir: root, want: true},
		{name: "missing dir under writable parent", dir: filepath.Join(root, "a", "b"), want: true},
		{name: "path is a file", dir: file, want: false},
		{name: "read-only dir", dir: readOnly, want: false, skip: !modeBitsApply},
		{name: "missing dir under read-only parent", dir: filepath.Join(readOnly, "lib", "node_modules"), want: false, skip: !modeBitsApply},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skip {
				t.Skip("directory mode bits do not apply to this user")
			}
			if got := dirWritable(tt.dir); got != tt.want {
				t.Fatalf("dirWritable(%q) = %v, want %v", tt.dir, got, tt.want)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".muster-write-check-") {
					t.Fatalf("probe file left behind: %s", e.Name())
				}
			}
		})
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
