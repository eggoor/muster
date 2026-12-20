package cli

import (
	"context"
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
)

func TestDeepCheckSaysWhatPassed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"m1"},{"id":"m2"}]}`)
		case "/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\\n\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	d.httpClient = srv.Client()
	d.lookPath = func(name string) (string, error) { return "/opt/bin/" + name, nil }
	var brief string
	d.runAgent = func(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (agent.Result, error) {
		b, _ := os.ReadFile(briefPath)
		brief = string(b)
		return agent.Result{ExitCode: 0, Duration: 9420 * time.Millisecond, Outcome: limits.Outcome{Kind: limits.KindOK}}, nil
	}
	withDeps(t, d)

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
		{ID: "ag", Kind: "agent", Capabilities: []string{"code"}, Command: []string{"tool", "{prompt}"}},
		{ID: "ap", Kind: "api", Capabilities: []string{"text"}, API: &config.APISpec{BaseURL: srv.URL, Model: "m2"}},
	}})

	base := []string{"--config-dir", configDir, "--state-dir", filepath.Join(root, "state"), "check"}
	args := append(append([]string{}, base...), "--deep", "ag", "ap")

	// By default a passing provider gets one short status and no details.
	code, out, errOut := runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("exit=%d out=%q err=%q", code, out, errOut)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(line); len(f) != 4 || strings.Join(f[1:], " ") != "ready to serve" {
			t.Fatalf("line %q, want \"<id>  ready to serve\"", line)
		}
	}

	// Without --deep nothing is tested, and the status says so.
	_, out, _ = runCLI(t, append(append([]string{}, base...), "ag", "ap")...)
	if !strings.Contains(out, "ap  set up, not tested (--deep tests it)") {
		t.Fatalf("quick check out=%q", out)
	}

	code, out, errOut = runCLI(t, append(append([]string{}, base...), "--verbose", "--deep", "ag", "ap")...)
	if code != exitOK {
		t.Fatalf("verbose exit=%d out=%q err=%q", code, out, errOut)
	}
	if brief != "Reply with OK.\n" {
		t.Fatalf("brief=%q", brief)
	}
	for _, want := range []string{
		`tool found at /opt/bin/tool; test job ("Reply with OK.") finished in 9.4s, exit 0`,
		`no key needed; m2 is in the model list; test chat ("Reply with OK.") answered in `,
		`: "OK"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
}

func TestQuoteReply(t *testing.T) {
	for in, want := range map[string]string{
		"":                      "(empty reply)",
		" OK.\n\n":              `"OK."`,
		"line one\nline 2":      `"line one line 2"`,
		strings.Repeat("a", 50): `"` + strings.Repeat("a", 40) + `…"`,
	} {
		if got := quoteReply(in); got != want {
			t.Fatalf("quoteReply(%q)=%s want %s", in, got, want)
		}
	}
}

func TestHelpDescribesMuster(t *testing.T) {
	withDeps(t, baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)))
	_, bare, _ := runCLI(t)
	code, help, _ := runCLI(t, "help")
	if code != exitOK || bare != help {
		t.Fatalf("bare and help differ (help exit %d):\n%s\n---\n%s", code, bare, help)
	}
	for _, want := range []string{"muster hands coding and text tasks", "Typical job:", "muster take JOB", `Run "muster help COMMAND"`} {
		if !strings.Contains(help, want) {
			t.Fatalf("help lacks %q:\n%s", want, help)
		}
	}
	for _, c := range commandSpecs() {
		if !strings.Contains(help, "  "+c.name+" ") || c.usage == "" {
			t.Fatalf("command %s missing from help or without usage", c.name)
		}
	}
}

func TestCommandHelpListsFlags(t *testing.T) {
	withDeps(t, baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)))
	code, viaHelp, _ := runCLI(t, "help", "run")
	if code != exitOK {
		t.Fatalf("help run exit=%d", code)
	}
	for _, want := range []string{"Usage: muster run", "--brief FILE", "--allow-paid", "--repo DIR"} {
		if !strings.Contains(viaHelp, want) {
			t.Fatalf("help run lacks %q:\n%s", want, viaHelp)
		}
	}
	if strings.Contains(viaHelp, "--json") || strings.Contains(viaHelp, "--config-dir") {
		t.Fatalf("global flags listed per command:\n%s", viaHelp)
	}
	for _, args := range [][]string{{"run", "--help"}, {"run", "-h"}, {"--json", "run", "--auto", "-h"}} {
		code, out, errOut := runCLI(t, args...)
		if code != exitOK || out != viaHelp || errOut != "" {
			t.Fatalf("%v: exit=%d err=%q out=\n%s", args, code, errOut, out)
		}
	}
	if code, out, _ := runCLI(t, "secret", "--help"); code != exitOK || !strings.Contains(out, "muster secret where NAME") {
		t.Fatalf("secret --help: exit=%d out=%q", code, out)
	}
}
