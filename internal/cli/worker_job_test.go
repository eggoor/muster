package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/agent"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/secret"
)

// fakeModel is an API provider that gives its answers in turn, then repeats the
// last one, and keeps the conversations it was sent.
type fakeModel struct {
	url     string
	mu      sync.Mutex
	answers []http.HandlerFunc
	sent    []string
	keys    []string
}

func newFakeModel(t *testing.T, answers ...http.HandlerFunc) *fakeModel {
	t.Helper()
	m := &fakeModel{answers: answers}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.sent = append(m.sent, fmt.Sprint(req.Messages))
		m.keys = append(m.keys, r.Header.Get("Authorization"))
		m.answers[min(len(m.sent), len(m.answers))-1](w, r)
	}))
	t.Cleanup(srv.Close)
	m.url = srv.URL
	return m
}

func (m *fakeModel) provider(id string, order int, caps ...string) config.Provider {
	return config.Provider{ID: id, Kind: "api", Capabilities: caps, Order: order, Cost: "free", DataPolicy: "no-training",
		API: &config.APISpec{BaseURL: m.url, Model: id + "-model"}}
}

func answer(text, finish string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"content": text}, "finish_reason": finish}}})
	}
}

func limited(retryAfter string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", retryAfter)
		http.Error(w, `{"error":{"message":"rate limit"}}`, http.StatusTooManyRequests)
	}
}

// tooLarge is how Groq refuses a request that exceeds the quota by itself.
func tooLarge(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, `{"error":{"message":"Request too large on tokens per minute (TPM): Limit 8000, Requested 9234","code":"rate_limit_exceeded"}}`, http.StatusRequestEntityTooLarge)
}

const workerReport = "I changed the greeting in hello.txt."

const doneTag = "<done>\n" + workerReport + "\n</done>"

const helloEdit = "<edit path=\"hello.txt\">\n<old>\nhello\n</old>\n<new>\nbye\n</new>\n</edit>\n"

// workerBench is a repository with one file, a brief about it and the providers
// given.
type workerBench struct {
	dirs        []string // global flags
	state, repo string
	brief       string
	now         time.Time
	slept       []time.Duration
	agentRuns   int
	stderr      string
}

func newWorkerBench(t *testing.T, providers ...config.Provider) *workerBench {
	t.Helper()
	root := t.TempDir()
	b := &workerBench{state: filepath.Join(root, "state"), repo: filepath.Join(root, "repo"), brief: filepath.Join(root, "brief.md"),
		now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	configDir := filepath.Join(root, "config")
	b.dirs = []string{"--json", "--config-dir", configDir, "--state-dir", b.state}
	writeProviders(t, configDir, config.File{Schema: 1, Providers: providers})
	if err := os.MkdirAll(b.repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{filepath.Join(b.repo, "hello.txt"): "hello\n", b.brief: "Change hello.txt.\n"} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := baseDeps(b.now)
	d.newSecret = func(map[string]config.SecretSpec, string, func(string) string) secret.Store {
		return &fakeSecretStore{values: map[string]string{"key": "s3cret-value"}}
	}
	d.sleep = func(_ context.Context, wait time.Duration) error {
		b.slept = append(b.slept, wait)
		return nil
	}
	d.runAgent = func(context.Context, config.Provider, string, string, string, secret.Store, []string) (agent.Result, error) {
		b.agentRuns++
		return agent.Result{}, errors.New("unexpected agent run")
	}
	withDeps(t, d)
	return b
}

func (b *workerBench) muster(t *testing.T, args ...string) (int, string) {
	t.Helper()
	code, out, errOut := runCLI(t, append(slices.Clone(b.dirs), args...)...)
	b.stderr = errOut
	return code, out
}

// run starts an agent job and returns its exit code and result.
func (b *workerBench) run(t *testing.T, args ...string) (int, runJSONResult) {
	t.Helper()
	code, out := b.muster(t, append([]string{"run", "--repo", b.repo, "--brief", b.brief}, args...)...)
	var res runJSONResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v in %q (%s)", err, out, b.stderr)
	}
	return code, res
}

func TestWorkerJobEndToEnd(t *testing.T) {
	m := newFakeModel(t, answer(helloEdit+doneTag, "stop"))
	p := m.provider("api", 1, "code")
	p.API.Secret = "key"
	b := newWorkerBench(t, p)

	code, res := b.run(t, "--auto", "--cap", "code")
	if code != exitOK || res.Status != "ok" || res.Kind != "agent" || res.Provider != "api" || res.Model != "api-model" ||
		res.Response != workerReport || !slices.Equal(res.Changes, []string{"hello.txt"}) {
		t.Fatalf("exit %d, result %+v", code, res)
	}
	if len(m.sent) != 1 || !strings.Contains(m.sent[0], "Change hello.txt.") || !strings.Contains(m.sent[0], "\nhello\n--- end of hello.txt ---") {
		t.Fatalf("model was sent %q", m.sent)
	}
	if m.keys[0] != "Bearer s3cret-value" {
		t.Errorf("Authorization = %q", m.keys[0])
	}
	log, err := os.ReadFile(filepath.Join(res.JobDir, "output.log"))
	if err != nil || !strings.Contains(string(log), "* edit hello.txt: ok") || strings.Contains(string(log), "s3cret") {
		t.Errorf("output.log = %q, %v", log, err)
	}
	if report, err := os.ReadFile(filepath.Join(res.JobDir, "response.md")); err != nil || string(report) != workerReport {
		t.Errorf("response.md = %q, %v", report, err)
	}

	// Nothing changes in the repository until the job is taken.
	hello := filepath.Join(b.repo, "hello.txt")
	if got, _ := os.ReadFile(hello); string(got) != "hello\n" {
		t.Fatalf("hello.txt before take = %q", got)
	}
	if code, out := b.muster(t, "take", res.JobID); code != exitOK {
		t.Fatalf("take: exit %d, %s", code, out)
	}
	if got, _ := os.ReadFile(hello); string(got) != "bye\n" {
		t.Fatalf("hello.txt after take = %q", got)
	}
}

func TestWorkerHandsOverAtALimit(t *testing.T) {
	first := newFakeModel(t, answer(helloEdit, "stop"), limited("3600"))
	second := newFakeModel(t, answer(doneTag, "stop"))
	b := newWorkerBench(t, first.provider("first", 1, "code"), second.provider("second", 2, "code"))

	code, res := b.run(t, "--auto")
	if code != exitOK || res.Status != "ok" || res.Provider != "second" || res.Response != workerReport || !slices.Equal(res.Changes, []string{"hello.txt"}) {
		t.Fatalf("exit %d, result %+v", code, res)
	}
	// The report comes without an edit, so it is sent back once.
	if len(second.sent) != 2 || !strings.Contains(second.sent[0], "<new>\nbye") || !strings.Contains(second.sent[0], "edit hello.txt: ok") {
		t.Fatalf("second provider was sent %q", second.sent)
	}
	if ps := disabledTill(t, b.state, "first", b.now); ps.DisabledTill == nil || !ps.DisabledTill.Equal(b.now.Add(time.Hour)) {
		t.Errorf("first is paused until %v", ps.DisabledTill)
	}
	if len(b.slept) != 0 {
		t.Errorf("waited %v for an hour-long limit", b.slept)
	}
}

func TestWorkerWaitsOutPassingFailures(t *testing.T) {
	broken := func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "bad gateway", http.StatusBadGateway) }
	limitedForNow := func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	}
	noCapacity := func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "insufficient capacity", http.StatusServiceUnavailable)
	}
	brokenAnswer := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[],\"error\":{\"message\":\"No valid response generated\",\"code\":422}}\n\ndata: [DONE]\n\n")
	}
	done := answer(helloEdit+doneTag, "stop")
	tests := []struct {
		name    string
		answers []http.HandlerFunc
		status  string
		waits   []int // seconds
	}{
		{"a limit, then a server error", []http.HandlerFunc{limited("20"), broken, done}, "ok", []int{21, 20}},
		{"a quota that needs several waits", []http.HandlerFunc{limited("20"), limited("2"), limited("3"), done}, "ok", []int{21, 10, 15}},
		{"a server error after several waits", []http.HandlerFunc{limited("2"), limited("2"), limited("2"), broken, done}, "ok", []int{5, 10, 15, 40}},
		{"a quota that never lets it through", []http.HandlerFunc{limited("2")}, "limited", []int{5, 10, 15, 20, 25, 30}},
		{"a limit without an end", []http.HandlerFunc{limitedForNow}, "limited", []int{10, 20}},
		{"an error inside the answer", []http.HandlerFunc{brokenAnswer, done}, "ok", []int{10}},
		{"a server without capacity", []http.HandlerFunc{noCapacity, done}, "ok", []int{10}},
		{"a server that stays broken", []http.HandlerFunc{broken}, "failed", []int{10, 20}},
		{"a limit too long to wait for", []http.HandlerFunc{limited("121")}, "limited", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newWorkerBench(t, newFakeModel(t, tt.answers...).provider("api", 1, "code"))
			_, res := b.run(t, "--auto")
			var waits []int
			for _, d := range b.slept {
				waits = append(waits, int(d.Seconds()))
			}
			if res.Status != tt.status || !slices.Equal(waits, tt.waits) {
				t.Fatalf("waited %v seconds, want %v; result %+v", waits, tt.waits, res)
			}
			if paused := disabledTill(t, b.state, "api", b.now).DisabledTill != nil; paused != (tt.status == "limited") {
				t.Errorf("paused = %v", paused)
			}
		})
	}
}

func TestWorkerJobsThatDoNotFinish(t *testing.T) {
	cli := config.Provider{ID: "cli", Kind: "agent", Capabilities: []string{"code"}, Order: 9, Cost: "free", DataPolicy: "no-training", Command: []string{"fake"}}
	tests := []struct {
		name       string
		answers    []http.HandlerFunc
		status     string
		code       int
		reason     string
		changes    []string
		wantPaused bool
	}{
		{"limit after a change", []http.HandlerFunc{answer(helloEdit, "stop"), limited("3600")},
			"partial", exitFailed, "rate limit", []string{"hello.txt"}, true},
		{"never says done", []http.HandlerFunc{answer(helloEdit, "stop"), answer("<list/>", "stop")},
			"partial", exitFailed, "stopped after 20 requests", []string{"hello.txt"}, false},
		{"only talks", []http.HandlerFunc{answer("Sure, I can do that!", "stop")},
			"failed", exitFailed, "no usable action", nil, false},
		{"no balance", []http.HandlerFunc{answer(helloEdit, "stop"), func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":{"code":"1113","message":"Insufficient balance or no resource package."}}`, http.StatusTooManyRequests)
		}}, "partial", exitFailed, "Insufficient balance", []string{"hello.txt"}, true},
		{"request too large", []http.HandlerFunc{answer(helloEdit, "stop"), tooLarge},
			"partial", exitFailed, "request too large", []string{"hello.txt"}, true},
		{"nothing to do", []http.HandlerFunc{answer("<done>It is fine as it is.</done>", "stop")},
			"no_change", exitOK, "without changing", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newFakeModel(t, tt.answers...)
			b := newWorkerBench(t, m.provider("api", 1, "code"), cli)
			code, res := b.run(t, "--auto")
			if code != tt.code || res.Status != tt.status || !strings.Contains(res.Reason, tt.reason) || !slices.Equal(res.Changes, tt.changes) {
				t.Fatalf("exit %d, result %+v", code, res)
			}
			if len(b.slept) != 0 {
				t.Errorf("waited %v for nothing", b.slept)
			}
			if b.agentRuns != 0 {
				t.Error("an agent CLI started over on top of the worker's changes")
			}
			if paused := disabledTill(t, b.state, "api", b.now).DisabledTill != nil; paused != tt.wantPaused {
				t.Errorf("paused = %v, want %v", paused, tt.wantPaused)
			}
		})
	}
}

func TestWorkerNeedsCodeOrAName(t *testing.T) {
	m := newFakeModel(t, answer(helloEdit+doneTag, "stop"))
	b := newWorkerBench(t, m.provider("texts", 1, "text"))
	if code, res := b.run(t, "--auto"); code != exitNoProvider || len(res.Skipped) != 1 || res.Skipped[0].Reason != "capability code missing" {
		t.Fatalf("auto: exit %d, result %+v", code, res)
	}
	if len(m.sent) != 0 {
		t.Fatal("repository files went to a provider nobody chose")
	}
	if code, res := b.run(t, "--provider", "texts"); code != exitOK || res.Status != "ok" {
		t.Fatalf("named: exit %d, result %+v", code, res)
	}
}

func TestCutOffAnswerIsPartial(t *testing.T) {
	m := newFakeModel(t, answer("The first half of", "length"))
	b := newWorkerBench(t, m.provider("api", 1, "text"))
	code, out := b.muster(t, "run", "--auto", "--kind", "api", "--brief", b.brief)
	var res runJSONResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if code != exitFailed || res.Status != "partial" || res.Response != "The first half of" || !strings.Contains(res.Reason, "cut off at 8192 output tokens") {
		t.Fatalf("exit %d, result %+v", code, res)
	}
}
