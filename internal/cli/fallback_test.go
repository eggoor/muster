package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/state"
)

type runJSON struct {
	Status    string   `json:"status"`
	Provider  string   `json:"provider"`
	Providers []string `json:"providers_tried"`
	Response  string   `json:"response"`
}

func decodeRun(t *testing.T, out string) runJSON {
	t.Helper()
	var r runJSON
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("json: %v out=%s", err, out)
	}
	return r
}

func disabledTill(t *testing.T, stateDir, id string, now time.Time) state.ProviderState {
	t.Helper()
	store, err := state.Open(stateDir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return snap.Providers[id]
}

// TestRunAPIFallbackOnRealHTTP429 sends a job through the real API client:
// the preferred provider answers 429 with Retry-After, the next one answers.
// A second run must pass over the disabled provider without calling it.
func TestRunAPIFallbackOnRealHTTP429(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var limitedCalls atomic.Int32
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limitedCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":{"message":"Rate limit exceeded: free-models-per-min"}}`)
	}))
	defer limited.Close()
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer healthy.Close()

	d := baseDeps(now)
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	stateDir := filepath.Join(root, "state")
	brief := filepath.Join(root, "brief.md")
	if err := os.WriteFile(brief, []byte("question\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "first", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 1, API: &config.APISpec{BaseURL: limited.URL, Model: "m"}},
		{ID: "second", Kind: "api", Capabilities: []string{"text"}, Cost: "free", DataPolicy: "no-training", Order: 2, API: &config.APISpec{BaseURL: healthy.URL, Model: "m"}},
	}})
	args := []string{"--json", "--config-dir", configDir, "--state-dir", stateDir, "run", "--auto", "--kind", "api", "--cap", "text", "--brief", brief}

	code, out, errOut := runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("exit=%d out=%s err=%s", code, out, errOut)
	}
	r := decodeRun(t, out)
	if r.Provider != "second" || r.Response != "answer" {
		t.Fatalf("run = %+v", r)
	}
	ps := disabledTill(t, stateDir, "first", now)
	if ps.DisabledTill == nil || !ps.DisabledTill.Equal(now.Add(120*time.Second)) {
		t.Fatalf("first disabled_till = %v, want %v", ps.DisabledTill, now.Add(120*time.Second))
	}

	code, out, errOut = runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("second run exit=%d out=%s err=%s", code, out, errOut)
	}
	r = decodeRun(t, out)
	if r.Provider != "second" {
		t.Fatalf("second run provider = %q", r.Provider)
	}
	if n := limitedCalls.Load(); n != 1 {
		t.Fatalf("limited provider called %d times, want 1", n)
	}
	// Once the reset time has passed, the provider is tried again.
	later := baseDeps(now.Add(121 * time.Second))
	withDeps(t, later)
	code, out, _ = runCLI(t, args...)
	if n := limitedCalls.Load(); code != exitOK || n != 2 {
		t.Fatalf("after reset: exit=%d calls=%d out=%s", code, n, out)
	}
}
