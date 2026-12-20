package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/agent"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/state"
)

func TestRunAutoModelPickCachesAndClears(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var modelsCalls atomic.Int32
	var lastChatModel atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			modelsCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"a-model"},{"id":"b-model:free"},{"id":"text-embedding-3"}]}`)
		case "/chat/completions":
			b, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(b, &req)
			if m, _ := req["model"].(string); m != "" {
				lastChatModel.Store(m)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	if err := os.WriteFile(brief, []byte("question\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "auto1", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", API: &config.APISpec{BaseURL: srv.URL, Model: "auto"}},
	}})

	args := []string{"--json", "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief}

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	code, out, errOut := runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	if res["model"] != "b-model:free" {
		t.Fatalf("model=%v", res["model"])
	}
	if got := lastChatModel.Load(); got != "b-model:free" {
		t.Fatalf("chat model=%v", got)
	}
	store, err := state.Open(stateDir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Providers["auto1"].Model != "b-model:free" {
		t.Fatalf("cached model=%q", snap.Providers["auto1"].Model)
	}
	if n := modelsCalls.Load(); n != 1 {
		t.Fatalf("models calls=%d", n)
	}

	// Second run reuses cached model, no /models call.
	code, out, errOut = runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("second exit=%d out=%s err=%s", code, out, errOut)
	}
	if n := modelsCalls.Load(); n != 1 {
		t.Fatalf("models calls after second run=%d", n)
	}

	// After 25 hours, /models is called again.
	later := baseDeps(now.Add(25 * time.Hour))
	later.httpClient = srv.Client()
	withDeps(t, later)
	code, out, errOut = runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("later exit=%d out=%s err=%s", code, out, errOut)
	}
	if n := modelsCalls.Load(); n != 2 {
		t.Fatalf("models calls after 25h=%d out=%s err=%s", n, out, errOut)
	}
}

func TestRunAutoModel404ClearsCache(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var chatCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"b-model:free"}]}`)
		case "/chat/completions":
			chatCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"message":"model not found"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	os.WriteFile(brief, []byte("question\n"), 0o644)
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "auto1", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", API: &config.APISpec{BaseURL: srv.URL, Model: "auto"}},
	}})

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	code, _, _ := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief)
	if code != exitFailed && code != exitAllLimited {
		t.Fatalf("exit=%d", code)
	}
	if chatCalls.Load() == 0 {
		t.Fatalf("chat was not called")
	}
	store, err := state.Open(stateDir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	ps := snap.Providers["auto1"]
	if ps.Model != "" {
		t.Fatalf("cached model should be cleared, got %q", ps.Model)
	}
}

func TestRunMissingSecretSkipsToSecond(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	os.WriteFile(brief, []byte("question\n"), 0o644)
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "first", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 1, API: &config.APISpec{BaseURL: srv.URL, Model: "m1", Secret: "missing"}},
		{ID: "second", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 2, API: &config.APISpec{BaseURL: srv.URL, Model: "m1"}},
	}})

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief)
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	if res["provider"] != "second" {
		t.Fatalf("provider=%v out=%s err=%s", res["provider"], out, errOut)
	}

	// Explicit --provider first should fail with exit 3 and skipped reason.
	code, out, errOut = runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "run", "--provider", "first", "--kind", "api", "--brief", brief)
	if code != exitNoProvider {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	var res2 map[string]any
	if err := json.Unmarshal([]byte(out), &res2); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	skipped, _ := res2["skipped"].([]any)
	found := false
	for _, s := range skipped {
		m, _ := s.(map[string]any)
		reason, _ := m["reason"].(string)
		if m["id"] == "first" && strings.Contains(reason, "missing secret missing") {
			found = true
		}
	}
	if !found {
		t.Fatalf("skipped=%v out=%s err=%s", skipped, out, errOut)
	}
}

func TestListShowsMissingSecret(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "first", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 1, API: &config.APISpec{BaseURL: "http://127.0.0.1:1", Model: "m1", Secret: "missing"}},
	}})

	d := baseDeps(now)
	withDeps(t, d)

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "list")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "availability=missing secret missing") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestCheckAutoModelPicksAndReports(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"a-model"},{"id":"b-model:free"},{"id":"text-embedding-3"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "auto1", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", API: &config.APISpec{BaseURL: srv.URL, Model: "auto"}},
	}})

	d := baseDeps(now)
	d.httpClient = srv.Client()
	withDeps(t, d)

	code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "check", "--verbose", "auto1")
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	if !strings.Contains(out, "model auto: b-model:free, picked from") {
		t.Fatalf("out=%q err=%q", out, errOut)
	}

	store, err := state.Open(stateDir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Providers["auto1"].Model != "b-model:free" {
		t.Fatalf("cached=%q", snap.Providers["auto1"].Model)
	}
}

func TestRunAgentExitZeroLoginOutcome(t *testing.T) {
	tests := []struct {
		name       string
		writeFile  bool
		wantStatus string
		wantExit   int
		wantDis    bool
	}{
		{name: "changed is success", writeFile: true, wantStatus: "ok", wantExit: exitOK, wantDis: false},
		{name: "no change disables", writeFile: false, wantStatus: "limited", wantExit: exitAllLimited, wantDis: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
			d := baseDeps(now)
			d.runAgent = func(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (agent.Result, error) {
				if tt.writeFile {
					if err := os.WriteFile(filepath.Join(workdir, "out.txt"), []byte("changed\n"), 0o644); err != nil {
						return agent.Result{}, err
					}
				}
				return agent.Result{ExitCode: 0, Duration: 5 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindLogin, Reason: "login required"}}, nil
			}
			withDeps(t, d)

			root := t.TempDir()
			configDir := filepath.Join(root, "config")
			stateDir := filepath.Join(root, "state")
			repo := filepath.Join(root, "repo")
			os.MkdirAll(repo, 0o755)
			os.WriteFile(filepath.Join(repo, "out.txt"), []byte("original\n"), 0o644)
			brief := filepath.Join(root, "brief.md")
			os.WriteFile(brief, []byte("do\n"), 0o644)
			writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
				{ID: "ag", Kind: "agent", Capabilities: []string{"code"}, Cost: "free", DataPolicy: "no-training", Command: []string{"fake"}, Requires: []string{"fake"}},
			}})

			code, out, errOut := runCLI(t, "--json", "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "agent", "--cap", "code", "--repo", repo, "--brief", brief)
			if code != tt.wantExit {
				t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
			}
			var res map[string]any
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatalf("json: %v out=%s", err, out)
			}
			if res["status"] != tt.wantStatus {
				t.Fatalf("status=%v out=%s err=%s", res["status"], out, errOut)
			}

			store, err := state.Open(stateDir, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			snap, err := store.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			ps := snap.Providers["ag"]
			disabled := ps.DisabledTill != nil && ps.DisabledTill.After(now)
			if disabled != tt.wantDis {
				t.Fatalf("disabled=%v ps=%+v", disabled, ps)
			}
		})
	}
}
