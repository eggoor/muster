package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eggoor/muster/internal/catalog"
)

// Env provides injectable dependencies for setup operations.
type Env struct {
	GOOS     string
	GOARCH   string
	LookPath func(string) (string, error)
	Run      func(ctx context.Context, argv []string, interactive bool) (out []byte, err error)
	In       io.Reader
	Out      io.Writer
	Now      func() time.Time
	// Writable reports whether files can be created in dir. Nil uses a probe
	// that creates and removes a temporary file.
	Writable func(dir string) bool
}

// RequirementStatus reports whether a prerequisite is satisfied.
type RequirementStatus struct {
	Executable  string
	MinVersion  string
	HaveVersion string
	Met         bool
	Note        string
}

// CLIStatus reports the detection result for one catalog CLI.
type CLIStatus struct {
	ID        string
	Installed bool
	Path      string
	Version   string
	// RunErr is set when the version command failed: the CLI is on PATH but
	// does not run as it is.
	RunErr   string
	Requires []RequirementStatus
}

// Report is the result of detection.
type Report struct {
	CLIs        []CLIStatus
	Managers    map[string]bool
	NodeVersion string
	// NPMGlobalDir is the folder npm installs global packages into, when
	// "npm config get prefix" answered.
	NPMGlobalDir string
	// NPMGlobalReadOnly is true when NPMGlobalDir cannot be written by this
	// user, so "npm install -g" would fail with EACCES.
	NPMGlobalReadOnly bool
}

// Selection controls which missing CLIs to plan.
type Selection struct {
	All  bool
	Only []string
	None bool
}

// Step is a planned (or unplannable) install action.
type Step struct {
	CLI            string
	Recipe         *catalog.Recipe
	Argv           []string
	NeedsElevation bool
	Source         string
	Prerequisites  []string
	Note           string
	Message        string // explanation when Argv is empty / cannot run
}

// StepResult records the outcome of a step.
type StepResult struct {
	Step      Step
	Skipped   bool
	DryRun    bool
	Confirmed bool
	Ran       bool
	Installed bool
	// Broken is true when the CLI was installed but its version command
	// failed, so it cannot be used as it is; BrokenErr says why.
	Broken    bool
	BrokenErr string
	Output    string
	Err       string
	Time      time.Time
}

// Detect inspects the host for catalog CLIs, package managers, and node.
func Detect(ctx context.Context, env Env) Report {
	report := Report{
		Managers: map[string]bool{},
	}
	for _, mgr := range []string{"npm", "brew", "winget", "scoop"} {
		_, err := env.LookPath(mgr)
		report.Managers[mgr] = err == nil
	}

	report.NodeVersion = detectNodeVersion(ctx, env)
	if report.Managers["npm"] {
		report.NPMGlobalDir = detectNPMGlobalDir(ctx, env)
		if report.NPMGlobalDir != "" && !writable(env, report.NPMGlobalDir) {
			report.NPMGlobalReadOnly = true
		}
	}

	for _, c := range catalog.All() {
		st := CLIStatus{ID: c.ID}
		path, err := env.LookPath(c.Executable)
		if err == nil {
			st.Installed = true
			st.Path = path
			st.Version, st.RunErr = runVersion(ctx, env, c.VersionArgs)
		}
		for _, req := range c.Requires {
			rs := RequirementStatus{
				Executable: req.Executable,
				MinVersion: req.MinVersion,
				Note:       req.Note,
			}
			if req.Executable == "node" {
				rs.HaveVersion = report.NodeVersion
			} else {
				rs.HaveVersion = detectBinaryVersion(ctx, env, req.Executable)
			}
			rs.Met = versionSatisfies(rs.HaveVersion, req.MinVersion)
			st.Requires = append(st.Requires, rs)
		}
		report.CLIs = append(report.CLIs, st)
	}
	return report
}

// detectNPMGlobalDir returns the folder "npm install -g" writes packages to:
// <prefix>/lib/node_modules, or <prefix>\node_modules on Windows. It returns ""
// when npm does not say.
func detectNPMGlobalDir(ctx context.Context, env Env) string {
	out, err := env.Run(ctx, []string{"npm", "config", "get", "prefix"}, false)
	if err != nil {
		return ""
	}
	prefix := firstLine(out, 0)
	if prefix == "" {
		return ""
	}
	if env.GOOS == "windows" {
		return filepath.Join(prefix, "node_modules")
	}
	return filepath.Join(prefix, "lib", "node_modules")
}

func writable(env Env, dir string) bool {
	if env.Writable != nil {
		return env.Writable(dir)
	}
	return dirWritable(dir)
}

// dirWritable reports whether a file can be created in dir, or, if dir does
// not exist yet, in its nearest existing parent (npm creates the rest).
func dirWritable(dir string) bool {
	for {
		info, err := os.Stat(dir)
		if err == nil {
			if !info.IsDir() {
				return false
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	f, err := os.CreateTemp(dir, ".muster-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func detectNodeVersion(ctx context.Context, env Env) string {
	return detectBinaryVersion(ctx, env, "node")
}

func detectBinaryVersion(ctx context.Context, env Env, exe string) string {
	_, err := env.LookPath(exe)
	if err != nil {
		return ""
	}
	// node uses "node --version"; others: try "<exe> --version"
	argv := []string{exe, "--version"}
	out, err := env.Run(ctx, argv, false)
	if err != nil {
		// Some tools might still print version to output; use what we got.
		if len(out) == 0 {
			return ""
		}
	}
	return firstLine(out, 80)
}

// runVersion runs a CLI's version command. On success it returns the first
// line of its output. On failure it returns "" and a short description: the
// command, the error and the first line of its output, if any.
func runVersion(ctx context.Context, env Env, versionArgs []string) (version, runErr string) {
	if len(versionArgs) == 0 {
		return "", ""
	}
	out, err := env.Run(ctx, versionArgs, false)
	if err == nil {
		return firstLine(out, 80), ""
	}
	cmd := strings.Join(versionArgs, " ")
	if line := firstLine(out, 200); line != "" {
		return "", fmt.Sprintf("%s: %v: %s", cmd, err, line)
	}
	return "", fmt.Sprintf("%s: %v", cmd, err)
}

func firstLine(b []byte, max int) string {
	s := string(b)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if max > 0 && len(s) > max {
		s = s[:max]
	}
	return s
}

// versionSatisfies reports whether haveVersion meets minVersion.
// It compares dotted numeric segments, ignoring a leading "v".
// If minVersion is empty, any non-empty haveVersion satisfies it.
func versionSatisfies(haveVersion, minVersion string) bool {
	have := parseVersion(haveVersion)
	if len(have) == 0 {
		return false
	}
	min := parseVersion(minVersion)
	if len(min) == 0 {
		return true
	}
	n := len(min)
	if len(have) > n {
		n = len(have)
	}
	for i := 0; i < n; i++ {
		hv := 0
		mv := 0
		if i < len(have) {
			hv = have[i]
		}
		if i < len(min) {
			mv = min[i]
		}
		if hv > mv {
			return true
		}
		if hv < mv {
			return false
		}
	}
	return true
}

func parseVersion(s string) []int {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return nil
	}
	// Take leading dotted-number prefix.
	var parts []int
	cur := ""
	flush := func() bool {
		if cur == "" {
			return false
		}
		n := 0
		for _, r := range cur {
			if r < '0' || r > '9' {
				return false
			}
			n = n*10 + int(r-'0')
		}
		parts = append(parts, n)
		cur = ""
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			cur += string(c)
			continue
		}
		if c == '.' {
			if cur == "" {
				break
			}
			if !flush() {
				return nil
			}
			continue
		}
		// stop at first non-version char (e.g. "-beta", " ")
		break
	}
	if cur != "" {
		flush()
	}
	return parts
}

// Plan selects install steps for missing CLIs.
func Plan(report Report, env Env, sel Selection) []Step {
	if sel.None {
		return nil
	}
	selected := map[string]bool{}
	if sel.All {
		for _, st := range report.CLIs {
			selected[st.ID] = true
		}
	} else {
		for _, id := range sel.Only {
			selected[id] = true
		}
	}

	statusByID := map[string]CLIStatus{}
	for _, st := range report.CLIs {
		statusByID[st.ID] = st
	}

	var steps []Step
	for _, c := range catalog.All() {
		if !selected[c.ID] {
			continue
		}
		st, ok := statusByID[c.ID]
		if ok && st.Installed {
			continue
		}
		step := planOne(c, report, env.GOOS, env.GOARCH)
		steps = append(steps, step)
	}
	return steps
}

func planOne(c catalog.CLI, report Report, goos, goarch string) Step {
	if why, ok := c.Unsupported[goos+"/"+goarch]; ok {
		return Step{
			CLI:     c.ID,
			Note:    c.Note,
			Message: fmt.Sprintf("%s does not run on %s/%s: %s", c.Name, goos, goarch, why),
		}
	}
	var reasons []string
	for i := range c.Recipes {
		r := c.Recipes[i]
		if !osMatches(r.OS, goos) {
			continue
		}
		if !report.Managers[r.Manager] {
			reasons = append(reasons, fmt.Sprintf("%s not found", r.Manager))
			continue
		}
		if r.Manager == "npm" {
			if msg := nodePrereqMessage(c, report); msg != "" {
				reasons = append(reasons, msg)
				continue
			}
			if report.NPMGlobalReadOnly {
				reasons = append(reasons, npmReadOnlyMessage(report, goos))
				continue
			}
		}
		// Recipe is eligible (even if NeedsElevation: shown, never run).
		step := Step{
			CLI:            c.ID,
			Recipe:         &c.Recipes[i],
			Argv:           append([]string(nil), r.Argv...),
			NeedsElevation: r.NeedsElevation,
			Source:         r.Source,
			Note:           r.Note,
			Prerequisites:  prereqStrings(c),
		}
		if r.NeedsElevation {
			step.Message = "needs elevation; run manually"
		}
		return step
	}

	msg := "no automatic install available"
	if len(reasons) > 0 {
		msg = strings.Join(uniqueStrings(reasons), "; ")
	} else {
		// No OS-matching recipes at all.
		msg = fmt.Sprintf("no install recipe for %s", goos)
	}
	// Provide a helpful hint for missing node.
	if hint := nodePrereqMessage(c, report); hint != "" {
		// If node is the blocker, make it explicit.
		msg = hint
	}
	return Step{
		CLI:           c.ID,
		Argv:          nil,
		Prerequisites: prereqStrings(c),
		Note:          c.Note,
		Message:       msg,
	}
}

func osMatches(recipeOS []string, goos string) bool {
	if len(recipeOS) == 0 {
		return true
	}
	for _, o := range recipeOS {
		if o == goos {
			return true
		}
	}
	return false
}

func nodePrereqMessage(c catalog.CLI, report Report) string {
	for _, req := range c.Requires {
		if req.Executable != "node" || req.MinVersion == "" {
			continue
		}
		if versionSatisfies(report.NodeVersion, req.MinVersion) {
			continue
		}
		if report.NodeVersion == "" {
			return fmt.Sprintf("install Node.js %s+ first: https://nodejs.org", req.MinVersion)
		}
		return fmt.Sprintf("Node.js %s+ required (found %s): https://nodejs.org", req.MinVersion, report.NodeVersion)
	}
	return ""
}

// npmReadOnlyMessage explains why "npm install -g" would fail and how to fix it.
func npmReadOnlyMessage(report Report, goos string) string {
	fix := "use Node.js from nvm, or run: npm config set prefix ~/.npm-global and add ~/.npm-global/bin to PATH"
	if goos == "windows" {
		fix = "use a Node.js installed for your user, or run: npm config set prefix %APPDATA%\\npm"
	}
	return fmt.Sprintf("npm installs global packages into %s, which you cannot write to; %s", report.NPMGlobalDir, fix)
}

func prereqStrings(c catalog.CLI) []string {
	var out []string
	for _, req := range c.Requires {
		s := req.Executable
		if req.MinVersion != "" {
			s += " >= " + req.MinVersion
		}
		if req.Note != "" {
			s += " (" + req.Note + ")"
		}
		out = append(out, s)
	}
	return out
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// Execute runs planned steps.
func Execute(ctx context.Context, env Env, steps []Step, ask func(Step) bool, dryRun bool) []StepResult {
	outw := env.Out
	if outw == nil {
		outw = io.Discard
	}
	results := make([]StepResult, 0, len(steps))
	for _, step := range steps {
		res := StepResult{Step: step, Time: now(env)}
		// A step that cannot run gets its explanation from the "->" line below.
		printStep(outw, step)

		if len(step.Argv) == 0 || step.NeedsElevation {
			res.Skipped = true
			if step.Message != "" {
				fmt.Fprintf(outw, "  -> %s\n", step.Message)
			} else if step.NeedsElevation {
				fmt.Fprintf(outw, "  -> needs elevation; not running\n")
			}
			results = append(results, res)
			continue
		}

		if dryRun {
			res.DryRun = true
			res.Skipped = true
			fmt.Fprintln(outw, "  -> dry run; not running")
			results = append(results, res)
			continue
		}

		confirmed := false
		if ask != nil {
			confirmed = ask(step)
		}
		res.Confirmed = confirmed
		if !confirmed {
			res.Skipped = true
			fmt.Fprintln(outw, "  -> skipped")
			results = append(results, res)
			continue
		}

		out, err := env.Run(ctx, step.Argv, true)
		res.Ran = true
		res.Output = string(out)
		if err != nil {
			res.Err = err.Error()
			fmt.Fprintf(outw, "  -> error: %v\n", err)
			results = append(results, res)
			continue
		}

		// Re-detect to confirm the executable is now found.
		if exe := executableFor(step.CLI); exe != "" {
			_, lookErr := env.LookPath(exe)
			res.Installed = lookErr == nil
		} else {
			res.Installed = true
		}
		if res.Installed {
			if msg := checkRuns(ctx, env, step.CLI); msg != "" {
				res.Broken = true
				res.BrokenErr = msg
				fmt.Fprintf(outw, "  -> installed, but it does not run: %s\n", msg)
			} else {
				fmt.Fprintln(outw, "  -> installed")
			}
		} else {
			fmt.Fprintln(outw, "  -> command finished but executable not found on PATH")
		}
		results = append(results, res)
	}
	return results
}

// checkRuns runs the CLI's version command and returns "" when it succeeds, or
// a short description of the failure.
func checkRuns(ctx context.Context, env Env, cliID string) string {
	c, ok := catalog.Get(cliID)
	if !ok {
		return ""
	}
	_, runErr := runVersion(ctx, env, c.VersionArgs)
	return runErr
}

func printStep(out io.Writer, step Step) {
	if out == nil {
		return
	}
	fmt.Fprintf(out, "CLI: %s\n", step.CLI)
	if len(step.Argv) > 0 {
		fmt.Fprintf(out, "  command: %s\n", strings.Join(step.Argv, " "))
	} else {
		fmt.Fprintf(out, "  command: (none)\n")
	}
	if step.Source != "" {
		fmt.Fprintf(out, "  source: %s\n", step.Source)
	}
	if len(step.Prerequisites) > 0 {
		fmt.Fprintf(out, "  prerequisites: %s\n", strings.Join(step.Prerequisites, ", "))
	}
	if step.Note != "" {
		fmt.Fprintf(out, "  note: %s\n", step.Note)
	}
}

func executableFor(cliID string) string {
	c, ok := catalog.Get(cliID)
	if !ok {
		return ""
	}
	return c.Executable
}

func now(env Env) time.Time {
	if env.Now != nil {
		return env.Now()
	}
	return time.Now()
}

// InstalledRecord is one entry in installed.json.
type InstalledRecord struct {
	CLI  string    `json:"cli"`
	Argv []string  `json:"argv"`
	Time time.Time `json:"time"`
}

// RecordInstalled appends successful install records to <stateDir>/installed.json.
func RecordInstalled(stateDir string, results []StepResult) error {
	var records []InstalledRecord
	for _, r := range results {
		if !r.Ran || r.Err != "" || !r.Installed {
			continue
		}
		records = append(records, InstalledRecord{
			CLI:  r.Step.CLI,
			Argv: append([]string(nil), r.Step.Argv...),
			Time: r.Time,
		})
	}
	if len(records) == 0 {
		return nil
	}

	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	path := filepath.Join(stateDir, "installed.json")

	existing, err := readInstalledRecords(path)
	if err != nil {
		return err
	}
	existing = append(existing, records...)

	b, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal installed records: %w", err)
	}
	b = append(b, '\n')

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write installed records: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename installed records: %w", err)
	}
	return nil
}

func readInstalledRecords(path string) ([]InstalledRecord, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read installed records: %w", err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	var records []InstalledRecord
	if err := json.Unmarshal(b, &records); err != nil {
		return nil, fmt.Errorf("parse installed records %s: %w", path, err)
	}
	return records, nil
}
