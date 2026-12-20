//go:build !windows

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
)

type fakeSecrets struct {
	m map[string]string
}

func (f fakeSecrets) Get(name string) (string, error) {
	if v, ok := f.m[name]; ok {
		return v, nil
	}
	return "", errors.New("secret not found: " + name)
}
func (f fakeSecrets) Set(string, []byte) error     { return nil }
func (f fakeSecrets) Where(string) (string, error) { return "fake", nil }

func writeBrief(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPlaceholderExpansion(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "hello {model} brief")
	logPath := filepath.Join(dir, "out.log")
	p := config.Provider{
		ID:      "test",
		Model:   "m1",
		Command: []string{"/bin/sh", "-c", `printf '%s\n' "$1|$2|$3|$4"`, "sh", "{model}", "{workdir}", "{prompt_file}", "{prompt}"},
	}
	res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Outcome.Kind != limits.KindOK {
		t.Fatalf("unexpected result: %+v", res)
	}
	absDir, _ := filepath.Abs(dir)
	absBrief, _ := filepath.Abs(briefPath)
	want := "m1|" + absDir + "|" + absBrief + "|hello {model} brief\n"
	if got := readFile(t, logPath); got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestPromptViaArgvFileStdin(t *testing.T) {
	brief := "the prompt body"
	tests := []struct {
		name    string
		stdin   string
		command []string
		want    string
	}{
		{name: "argv", command: []string{"/bin/sh", "-c", `printf '%s' "$1"`, "sh", "{prompt}"}, want: brief},
		{name: "prompt_file", command: []string{"/bin/sh", "-c", `cat "$1"`, "sh", "{prompt_file}"}, want: brief},
		{name: "stdin", stdin: "prompt", command: []string{"/bin/sh", "-c", "cat"}, want: brief},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			briefPath := writeBrief(t, brief)
			logPath := filepath.Join(dir, "out.log")
			p := config.Provider{ID: "test", Stdin: tt.stdin, Command: tt.command}
			res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.ExitCode != 0 || res.Outcome.Kind != limits.KindOK {
				t.Fatalf("unexpected result: %+v", res)
			}
			if got := readFile(t, logPath); got != tt.want {
				t.Fatalf("log = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEmptyStdinIsNotInherited(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	p := config.Provider{ID: "test", Command: []string{"/bin/sh", "-c", "cat; echo done"}}
	res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d", res.ExitCode)
	}
	if got := readFile(t, logPath); got != "done\n" {
		t.Fatalf("log = %q", got)
	}
}

func TestPromptTooLarge(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "123456")
	logPath := filepath.Join(dir, "never.log")
	p := config.Provider{
		ID:             "test",
		MaxPromptBytes: 5,
		Command:        []string{"/bin/sh", "-c", "true"},
	}
	_, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if _, statErr := os.Stat(logPath); !os.IsNotExist(statErr) {
		t.Fatalf("log should not have been created: %v", statErr)
	}
}

func TestWindowsCommandLineLimit(t *testing.T) {
	old := goos
	goos = "windows"
	defer func() { goos = old }()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "out.log")
	p := config.Provider{
		ID:      "test",
		Command: []string{"agent", "--prompt", "{prompt}"},
	}

	bigBrief := writeBrief(t, strings.Repeat("a", 31000))
	_, err := Run(context.Background(), p, dir, bigBrief, logPath, nil, nil)
	if err == nil {
		t.Fatal("expected Windows command line limit error")
	}
	if !strings.Contains(err.Error(), "{prompt_file}") || !strings.Contains(err.Error(), `"stdin": "prompt"`) {
		t.Fatalf("error should suggest alternatives: %v", err)
	}

	// A small prompt using {prompt} must not trigger the limit check.
	oldLook := lookPath
	lookPath = func(name string) (string, error) { return "/bin/sh", nil }
	defer func() { lookPath = oldLook }()
	small := writeBrief(t, "small")
	p.Command = []string{"/bin/sh", "-c", "echo ok", "sh", "{prompt}"}
	if _, err := Run(context.Background(), p, dir, small, logPath, nil, nil); err != nil {
		t.Fatalf("small prompt rejected: %v", err)
	}
}

func TestMissingExecutable(t *testing.T) {
	old := lookPath
	defer func() { lookPath = old }()
	lookPath = func(name string) (string, error) {
		return "", errors.New("not found")
	}

	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")

	p := config.Provider{ID: "test", Command: []string{"no-such-agent", "run"}}
	_, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "no-such-agent") {
		t.Fatalf("error = %v, want mention of no-such-agent", err)
	}

	p = config.Provider{ID: "test", Requires: []string{"missing-tool"}, Command: []string{"/bin/sh", "-c", "true"}}
	_, err = Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "missing-tool") {
		t.Fatalf("error = %v, want mention of missing-tool", err)
	}
}

func TestSecretEnvResolution(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	secrets := fakeSecrets{m: map[string]string{"tok": "s3cr3t-value"}}
	p := config.Provider{
		ID:      "test",
		Command: []string{"/bin/sh", "-c", `printf '%s|%s|%s' "$TOKEN" "$PLAIN" "$EXTRA"`},
		Env:     map[string]string{"TOKEN": "secret:tok", "PLAIN": "plain-value"},
	}
	res, err := Run(context.Background(), p, dir, briefPath, logPath, secrets, []string{"EXTRA=extra-value"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d", res.ExitCode)
	}
	if got := readFile(t, logPath); got != "s3cr3t-value|plain-value|extra-value" {
		t.Fatalf("log = %q", got)
	}
}

func TestMissingSecretErrorDoesNotLeakValues(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	secrets := fakeSecrets{m: map[string]string{"tok": "topsecretvalue"}}
	p := config.Provider{
		ID:      "test",
		Command: []string{"/bin/sh", "-c", "true"},
		Env:     map[string]string{"A": "secret:tok", "B": "secret:missing", "C": "plainvalue"},
	}
	_, err := Run(context.Background(), p, dir, briefPath, logPath, secrets, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "missing") {
		t.Fatalf("error should name missing secret: %v", err)
	}
	if strings.Contains(msg, "topsecretvalue") || strings.Contains(msg, "plainvalue") {
		t.Fatalf("error leaks values: %v", err)
	}
}

func TestOutputStreamedToLogAndTailOnly(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	p := config.Provider{
		ID:      "test",
		Command: []string{"/bin/sh", "-c", `printf 'quota exceeded\n'; i=0; while [ $i -lt 2000 ]; do printf 'line %04d padding padding\n' "$i"; i=$((i+1)); done; exit 1`},
	}
	res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 1 {
		t.Fatalf("exit = %d", res.ExitCode)
	}
	// "quota exceeded" is more than 8 KiB before the end, so it must not be
	// classified as a limit.
	if res.Outcome.Kind != limits.KindOther {
		t.Fatalf("outcome = %+v, want other (early text outside tail)", res.Outcome)
	}
	got := readFile(t, logPath)
	if !strings.HasPrefix(got, "quota exceeded\n") || !strings.Contains(got, "line 1999") {
		t.Fatalf("log missing streamed output (len=%d)", len(got))
	}
	if len(got) <= tailSize {
		t.Fatalf("log too small to test tail truncation: %d", len(got))
	}
}

func TestClassification(t *testing.T) {
	tests := []struct {
		name     string
		script   string
		patterns config.Provider
		code     int
		want     limits.Kind
	}{
		{name: "limit exit 1", script: "echo 'rate limit reached'; exit 1", code: 1, want: limits.KindLimit},
		{name: "limit exit 0", script: "echo 'usage limit reached'", code: 0, want: limits.KindLimit},
		{name: "login exit 0", script: "echo 'please login required'", code: 0, want: limits.KindLogin},
		{name: "custom pattern", script: "echo 'MY CUSTOM LIMIT'; exit 1", patterns: config.Provider{LimitPatterns: []string{"my custom limit"}}, code: 1, want: limits.KindLimit},
		{name: "clean exit 0", script: "echo all good", code: 0, want: limits.KindOK},
		{name: "plain failure", script: "echo boom; exit 1", code: 1, want: limits.KindOther},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			briefPath := writeBrief(t, "x")
			logPath := filepath.Join(dir, "out.log")
			p := tt.patterns
			p.ID = "test"
			p.Command = []string{"/bin/sh", "-c", tt.script}
			res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.ExitCode != tt.code {
				t.Fatalf("exit = %d, want %d", res.ExitCode, tt.code)
			}
			if res.Outcome.Kind != tt.want {
				t.Fatalf("outcome = %+v, want kind %v", res.Outcome, tt.want)
			}
		})
	}
}

func waitGone(t *testing.T, pid int, group bool) {
	t.Helper()
	sig := pid
	if group {
		sig = -pid
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := syscall.Kill(sig, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d still alive (err=%v)", pid, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestTimeoutKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	script := `sleep 60 & echo $! > child.pid; echo $$ > shell.pid; wait`
	p := config.Provider{
		ID:      "test",
		Timeout: "1s",
		Command: []string{"/bin/sh", "-c", script},
	}
	start := time.Now()
	res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Fatalf("TimedOut = false, result = %+v", res)
	}
	if res.ExitCode != -1 {
		t.Fatalf("ExitCode = %d, want -1", res.ExitCode)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("Run took %v, expected timeout kill quickly", elapsed)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(dir, "child.pid"))))
	if err != nil {
		t.Fatalf("child pid: %v", err)
	}
	shellPid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(dir, "shell.pid"))))
	if err != nil {
		t.Fatalf("shell pid: %v", err)
	}
	waitGone(t, childPid, false)
	waitGone(t, shellPid, false)
	waitGone(t, shellPid, true)
}

func TestContextCancellationKillsProcessGroup(t *testing.T) {
	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	script := `sleep 60 & echo $! > child.pid; echo $$ > shell.pid; echo ready > ready.txt; wait`
	p := config.Provider{
		ID:      "test",
		Command: []string{"/bin/sh", "-c", script},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type out struct {
		res Result
		err error
	}
	ch := make(chan out, 1)
	start := time.Now()
	go func() {
		res, err := Run(ctx, p, dir, briefPath, logPath, nil, nil)
		ch <- out{res, err}
	}()

	readyPath := filepath.Join(dir, "ready.txt")
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("script did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case o := <-ch:
		if o.err != nil {
			t.Fatal(o.err)
		}
		if o.res.ExitCode != -1 {
			t.Fatalf("ExitCode = %d, want -1", o.res.ExitCode)
		}
		if o.res.TimedOut {
			t.Fatalf("TimedOut = true on plain cancellation")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("Run took too long: %v", time.Since(start))
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(dir, "child.pid"))))
	if err != nil {
		t.Fatalf("child pid: %v", err)
	}
	shellPid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(dir, "shell.pid"))))
	if err != nil {
		t.Fatalf("shell pid: %v", err)
	}
	waitGone(t, childPid, false)
	waitGone(t, shellPid, false)
}

func TestLeftoverChildHoldingOutputDoesNotBlock(t *testing.T) {
	old := waitDelay
	waitDelay = 50 * time.Millisecond
	t.Cleanup(func() { waitDelay = old })

	dir := t.TempDir()
	briefPath := writeBrief(t, "x")
	logPath := filepath.Join(dir, "out.log")
	// The background sleep inherits stdout, so the output pipe stays open
	// after the shell exits.
	script := `sleep 60 & echo $! > child.pid; echo finished`
	p := config.Provider{
		ID:      "test",
		Timeout: "30s",
		Command: []string{"/bin/sh", "-c", script},
	}
	start := time.Now()
	res, err := Run(context.Background(), p, dir, briefPath, logPath, nil, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.TimedOut || res.Outcome.Kind != limits.KindOK {
		t.Fatalf("unexpected result: %+v", res)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("Run took %v, want it to return soon after the shell exits", elapsed)
	}
	if got := readFile(t, logPath); !strings.Contains(got, "finished") {
		t.Fatalf("log = %q, want it to contain the output", got)
	}
	childPid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(dir, "child.pid"))))
	if err != nil {
		t.Fatalf("child pid: %v", err)
	}
	waitGone(t, childPid, false)
}
