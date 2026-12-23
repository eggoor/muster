package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/agent"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/state"
)

type fakeSecretStore struct {
	values map[string]string
	where  map[string]string
}

func (s *fakeSecretStore) Get(name string) (string, error) {
	v, ok := s.values[name]
	if !ok {
		return "", secret.ErrNotFound
	}
	return v, nil
}
func (s *fakeSecretStore) Set(name string, value []byte) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[name] = string(value)
	if s.where == nil {
		s.where = map[string]string{}
	}
	s.where[name] = "fake store " + name
	return nil
}
func (s *fakeSecretStore) Where(name string) (string, error) {
	if s.where != nil {
		if w, ok := s.where[name]; ok {
			return w, nil
		}
	}
	if s.values != nil {
		if _, ok := s.values[name]; ok {
			return "fake store " + name, nil
		}
	}
	return "", secret.ErrNotFound
}

func withDeps(t *testing.T, d deps) {
	t.Helper()
	old := cliDeps
	cliDeps = d
	t.Cleanup(func() { cliDeps = old })
}

func baseDeps(now time.Time) deps {
	d := defaultDeps()
	d.now = func() time.Time { return now }
	d.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
		return &fakeSecretStore{values: map[string]string{}, where: map[string]string{}}
	}
	d.runCmd = func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		return []byte("ok\n"), nil
	}
	d.runInteractive = func(ctx context.Context, argv []string, dir string, stdin io.Reader, stdout, stderr io.Writer) error {
		return nil
	}
	d.httpClient = http.DefaultClient
	d.sleep = func(context.Context, time.Duration) error { return nil }
	return d
}

func writeProviders(t *testing.T, dir string, f config.File) {
	t.Helper()
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "providers.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errB bytes.Buffer
	code := Main(args, strings.NewReader(""), &out, &errB)
	return code, out.String(), errB.String()
}

func runCLIWithInput(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	var out, errB bytes.Buffer
	code := Main(args, strings.NewReader(input), &out, &errB)
	return code, out.String(), errB.String()
}

func TestRunAutoAgentJobEndToEnd_DiffTakeConflict(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	// fake agent: edit file in workdir
	d.runAgent = func(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (agent.Result, error) {
		// modify a file
		if err := os.WriteFile(filepath.Join(workdir, "hello.txt"), []byte("changed\n"), 0o644); err != nil {
			return agent.Result{}, err
		}
		_ = os.WriteFile(logPath, []byte("ok\n"), 0o600)
		return agent.Result{ExitCode: 0, Duration: 10 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindOK}}, nil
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
		{ID: "a1", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Command: []string{"fake"}, Requires: []string{"fake"}},
	}})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "agent", "--cap", "code", "--repo", repo, "--brief", brief, "--job", "test")
	if code != exitOK {
		t.Fatalf("run exit=%d stdout=%s stderr=%s", code, out, errOut)
	}
	// job id printed to stderr first line
	lines := strings.Split(strings.TrimSpace(errOut), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatalf("stderr=%q", errOut)
	}
	jobID := lines[0]
	if !strings.Contains(jobID, "test") {
		t.Fatalf("job id=%q stderr=%q", jobID, errOut)
	}

	// diff shows it
	code, out, errOut = runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "diff", jobID)
	if code != exitOK {
		t.Fatalf("diff exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "hello.txt") || !strings.Contains(out, "+changed") {
		t.Fatalf("diff out=%q", out)
	}

	// take applies it
	code, out, errOut = runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "take", jobID)
	if code != exitOK {
		t.Fatalf("take exit=%d out=%s err=%s", code, out, errOut)
	}
	b, err := os.ReadFile(filepath.Join(repo, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "changed\n" {
		t.Fatalf("repo file=%q", string(b))
	}

	// second take conflicts -> exit 6
	// Make repo diverge from base again? After take, repo now matches work (changed), but base is original.
	// Taking again: base says original, work says changed, repo currently is changed (matches work, not base).
	// So for modified file, take checks if repo matches base hash; it won't (repo is changed). That is a conflict.
	code, out, errOut = runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "take", jobID)
	if code != exitConflict {
		t.Fatalf("second take exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "hello.txt") && !strings.Contains(out, "hello.txt") {
		t.Fatalf("conflict output missing path: out=%q err=%q", out, errOut)
	}
}

func TestRunFallbackOnLimitDisablesProvider(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	d.runAgent = func(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (agent.Result, error) {
		switch p.ID {
		case "bad":
			// simulate rate limit in output/exit
			_ = os.WriteFile(logPath, []byte("rate limit exceeded\n"), 0o600)
			return agent.Result{ExitCode: 1, Duration: 5 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindLimit, Reason: "rate limit exceeded"}}, nil
		case "good":
			if err := os.WriteFile(filepath.Join(workdir, "out.txt"), []byte("ok\n"), 0o644); err != nil {
				return agent.Result{}, err
			}
			return agent.Result{ExitCode: 0, Duration: 5 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindOK}}, nil
		default:
			return agent.Result{ExitCode: 1, Outcome: limits.Outcome{Kind: limits.KindOther}}, nil
		}
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "out.txt"), []byte("old\n"), 0o644)
	brief := filepath.Join(root, "brief.md")
	os.WriteFile(brief, []byte("do\n"), 0o644)
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "bad", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Order: 1, Command: []string{"fake"}, Requires: []string{"fake"}},
		{ID: "good", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Order: 2, Command: []string{"fake"}, Requires: []string{"fake"}},
	}})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "agent", "--cap", "code", "--repo", repo, "--brief", brief)
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "provider: good") {
		t.Fatalf("stderr=%q", errOut)
	}

	// state shows bad disabled
	store, err := state.Open(stateDir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	ps := snap.Providers["bad"]
	if ps.DisabledTill == nil || !ps.DisabledTill.After(now) {
		t.Fatalf("bad not disabled: %+v", ps)
	}
	if ps.Reason == "" {
		t.Fatalf("bad reason empty")
	}
}

func TestRunAPIJobSSE_WritesResponseAndJSON(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		chunks := []string{
			`data: {"choices":[{"delta":{"content":"Hel"}}]}`,
			``,
			`data: {"choices":[{"delta":{"content":"lo"}}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`,
			``,
			`data: [DONE]`,
			``,
		}
		for _, c := range chunks {
			io.WriteString(w, c+"\n")
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer srv.Close()

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	os.WriteFile(brief, []byte("Say hello\n"), 0o644)
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "api1", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", API: &config.APISpec{BaseURL: srv.URL, Model: "m1", MaxOutputTokens: 16}},
	}})

	code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief)
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	if res["status"] != "ok" {
		t.Fatalf("status=%v", res["status"])
	}
	if res["response"] != "Hello" {
		t.Fatalf("response=%v", res["response"])
	}
	jobID, _ := res["job_id"].(string)
	if jobID == "" {
		t.Fatalf("no job_id: %v", res)
	}
	b, err := os.ReadFile(filepath.Join(stateDir, "jobs", jobID, "response.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "Hello" {
		t.Fatalf("response.md=%q", string(b))
	}
}

func TestRunAPI429_DisablesAndExit4(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"rate limit"}}`)
	}))
	defer srv.Close()

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	os.WriteFile(brief, []byte("hi\n"), 0o644)
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "api429", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", API: &config.APISpec{BaseURL: srv.URL, Model: "m1"}},
	}})

	code, _, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief)
	if code != exitAllLimited {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
	store, err := state.Open(stateDir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := store.Snapshot()
	ps := snap.Providers["api429"]
	if ps.DisabledTill == nil || !ps.DisabledTill.After(now) {
		t.Fatalf("not disabled: %+v", ps)
	}
}

func TestRunNoProviderExit3(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	d.lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	os.WriteFile(brief, []byte("hi\n"), 0o644)
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{}})

	code, _, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--brief", brief)
	if code != exitNoProvider {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
}

func TestListJSONShape(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "p1", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Strength: 4, Order: 10, Command: []string{"x"}, Requires: []string{"x"}},
	}})

	code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "list")
	if code != exitOK {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	if len(items) != 1 {
		t.Fatalf("items=%v", items)
	}
	it := items[0]
	// required keys
	for _, k := range []string{"id", "kind", "capabilities", "cost", "data_policy", "strength", "order", "availability"} {
		if _, ok := it[k]; !ok {
			t.Fatalf("missing key %s in %v", k, it)
		}
	}
	if it["id"] != "p1" || it["strength"].(float64) != 4 || it["order"].(float64) != 10 {
		t.Fatalf("item=%v", it)
	}
	// disabled_till can be absent when not disabled
}

func TestSecretWhereNeverPrintsValue(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	d.newSecret = func(specs map[string]config.SecretSpec, userConfigDir string, env func(string) string) secret.Store {
		return &fakeSecretStore{values: map[string]string{"k1": "SUPERSECRET"}, where: map[string]string{"k1": "fake store k1"}}
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "secret", "where", "k1")
	if code != exitOK {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
	if strings.Contains(out, "SUPERSECRET") || strings.Contains(errOut, "SUPERSECRET") {
		t.Fatalf("value leaked: out=%q err=%q", out, errOut)
	}
	if !strings.Contains(out, "fake store k1") {
		t.Fatalf("out=%q", out)
	}
}

func TestSetupDryRunPrintsPlanWithoutRunning(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	// Make all CLIs missing, but npm present so there is a plan.
	d.lookPath = func(name string) (string, error) {
		switch name {
		case "npm":
			return "/usr/bin/npm", nil
		default:
			return "", os.ErrNotExist
		}
	}
	ran := false
	d.runCmd = func(ctx context.Context, argv []string, dir string) ([]byte, error) {
		// Asking npm where it installs is read-only detection, allowed in a dry run.
		if strings.Join(argv, " ") != "npm config get prefix" {
			ran = true
		}
		return []byte(""), nil
	}
	d.runInteractive = func(ctx context.Context, argv []string, dir string, stdin io.Reader, stdout, stderr io.Writer) error {
		ran = true
		return nil
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	// no config needed
	os.MkdirAll(configDir, 0o755)

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--dry-run")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if ran {
		t.Fatalf("commands were run during dry-run")
	}
	// should print plan info (at least some CLI names / command)
	if !strings.Contains(out, "opencode") && !strings.Contains(out, "codex") && !strings.Contains(out, "gemini") && !strings.Contains(out, "copilot") {
		t.Fatalf("out=%q", out)
	}
	// should mention dry run or npm install command
	if !strings.Contains(strings.ToLower(out), "dry") && !strings.Contains(out, "npm") {
		t.Fatalf("expected plan details, out=%q", out)
	}
}

func TestCleanRemovesJob(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	jobDir := filepath.Join(stateDir, "jobs", "job1")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := jobMeta{ID: "job1", Status: "ok", CreatedAt: now.Format(time.RFC3339)}
	b, _ := json.Marshal(meta)
	os.WriteFile(filepath.Join(jobDir, "job.json"), b, 0o600)
	os.WriteFile(filepath.Join(jobDir, "output.log"), []byte("log\n"), 0o600)

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "clean", "job1")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if _, err := os.Stat(jobDir); !os.IsNotExist(err) {
		t.Fatalf("job dir still exists, err=%v", err)
	}
}

func TestRunNoProviderShowsSkips(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(root, "brief.md")
	if err := os.WriteFile(brief, []byte("do\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "gemini-api", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "trains", API: &config.APISpec{BaseURL: "http://example.invalid", Model: "gemini-3.8-flash"}},
	}})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir,
		"run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief)
	if code != exitNoProvider {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "skipped gemini-api: trains on data (use --allow-training)") {
		t.Fatalf("stderr missing skip reason: %q", errOut)
	}

	// JSON mode includes skipped.
	code, out, errOut = runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir,
		"run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief)
	if code != exitNoProvider {
		t.Fatalf("json exit=%d out=%s err=%s", code, out, errOut)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	skips, ok := res["skipped"].([]any)
	if !ok || len(skips) != 1 {
		t.Fatalf("skipped=%v", res["skipped"])
	}
	first, _ := skips[0].(map[string]any)
	if first["id"] != "gemini-api" {
		t.Fatalf("skip id=%v", first["id"])
	}
	reason, _ := first["reason"].(string)
	if !strings.Contains(reason, "trains on data") {
		t.Fatalf("skip reason=%v", first["reason"])
	}
}

func TestRunAllLimitedShowsAttemptReasons(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	d.runAgent = func(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (agent.Result, error) {
		return agent.Result{ExitCode: 1, Duration: 5 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindLimit, Reason: "rate limit"}}, nil
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(root, "brief.md")
	if err := os.WriteFile(brief, []byte("do\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "a1", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Order: 1, Command: []string{"fake"}, Requires: []string{"fake"}},
		{ID: "a2", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Order: 2, Command: []string{"fake"}, Requires: []string{"fake"}},
	}})

	code, _, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir,
		"run", "--auto", "--kind", "agent", "--cap", "code", "--repo", repo, "--brief", brief)
	if code != exitAllLimited {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
	if !strings.Contains(errOut, "skipped a1: rate limit") {
		t.Fatalf("missing a1 reason: %q", errOut)
	}
	if !strings.Contains(errOut, "skipped a2: rate limit") {
		t.Fatalf("missing a2 reason: %q", errOut)
	}

	// JSON mode includes attempts as skipped (fresh state so providers are selectable).
	stateDir2 := filepath.Join(root, "state2")
	code, out, _ := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir2,
		"run", "--auto", "--kind", "agent", "--cap", "code", "--repo", repo, "--brief", brief)
	if code != exitAllLimited {
		t.Fatalf("json exit=%d out=%s", code, out)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	skips, ok := res["skipped"].([]any)
	if !ok || len(skips) != 2 {
		t.Fatalf("skipped=%v", res["skipped"])
	}
}

func TestModelIDMatches(t *testing.T) {
	tests := []struct {
		configured string
		reported   string
		want       bool
	}{
		{"gemini-3.8-flash", "models/gemini-3.8-flash", true},
		{"models/gemini-3.8-flash", "gemini-3.8-flash", true},
		{"models/gemini-3.8-flash", "models/gemini-3.8-flash", true},
		{"gemini-3.8-flash", "gemini-3.8-flash", true},
		{"gemini-3.8-flash", "models/other", false},
		{"a", "b", false},
	}
	for _, tt := range tests {
		if got := modelIDMatches(tt.configured, tt.reported); got != tt.want {
			t.Fatalf("modelIDMatches(%q,%q)=%v want %v", tt.configured, tt.reported, got, tt.want)
		}
	}
}

func TestCheckAPIModelMatchesModelsPrefix(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "models/gemini-3.8-flash"}},
		})
	}))
	defer srv.Close()

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "gemini", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", API: &config.APISpec{BaseURL: srv.URL + "/v1", Model: "gemini-3.8-flash"}},
	}})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "check", "--verbose", "gemini")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "gemini-3.8-flash is in the model list") {
		t.Fatalf("out=%q", out)
	}
}

func TestJobsShowsDashForAPIJobs(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1})
	jobDir := filepath.Join(stateDir, "jobs", "20261219-120000-apijob")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"id":"20261219-120000-apijob","status":"ok","kind":"api","provider":"p1","duration":"1s"}`
	if err := os.WriteFile(filepath.Join(jobDir, "job.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "jobs")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "changes=-") {
		t.Fatalf("out=%q", out)
	}
	if strings.Contains(out, "changes=0") {
		t.Fatalf("should not show changes=0 for api job: %q", out)
	}
}

func TestSetupMergesCatalogAndChecksAgents(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	d.lookPath = func(name string) (string, error) {
		if name == "opencode" {
			return "/usr/bin/opencode", nil
		}
		return "", os.ErrNotExist
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "setup", "--none")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "built-in providers to "+filepath.Join(configDir, "providers.json")) {
		t.Fatalf("missing merge: out=%q err=%q", out, errOut)
	}
	checked := false
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "opencode-iceman" && strings.Join(f[1:], " ") == "set up, not tested (--deep tests it)" {
			checked = true
		}
	}
	if !checked {
		t.Fatalf("missing check result line: out=%q err=%q", out, errOut)
	}
}

func TestListSortsByOrderStrengthID(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	d := baseDeps(now)
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "z-last", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 20, Strength: 3, API: &config.APISpec{BaseURL: "http://x", Model: "m"}},
		{ID: "a-strong", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 10, Strength: 5, API: &config.APISpec{BaseURL: "http://x", Model: "m"}},
		{ID: "m-weak", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 10, Strength: 1, API: &config.APISpec{BaseURL: "http://x", Model: "m"}},
		{ID: "b-mid", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 10, Strength: 3, API: &config.APISpec{BaseURL: "http://x", Model: "m"}},
	}})

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "list")
	if code != exitOK {
		t.Fatalf("exit=%d err=%s", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		t.Fatalf("lines=%v", lines)
	}
	want := []string{"a-strong", "b-mid", "m-weak", "z-last"}
	for i, id := range want {
		if f := strings.Fields(lines[i]); len(f) == 0 || f[0] != id {
			t.Fatalf("line %d=%q want prefix %q\nout=%s", i, lines[i], id, out)
		}
	}
}
