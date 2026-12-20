// Package agent runs agent CLI providers for muster.
package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/secret"
)

// tailSize is how many trailing output bytes are kept in memory for
// classification.
const tailSize = 8 * 1024

// windowsCommandLineLimit is the maximum command line length (in UTF-16 code
// units) allowed when {prompt} is expanded on Windows.
const windowsCommandLineLimit = 30000

// Result is the outcome of running an agent CLI once.
type Result struct {
	ExitCode int
	Duration time.Duration
	Outcome  limits.Outcome
	TimedOut bool
}

// Injectable hooks for tests.
var (
	goos     = runtime.GOOS
	lookPath = exec.LookPath
	nowFunc  = time.Now
	// waitDelay bounds how long Run waits for the output pipes to close once
	// the provider process has exited. A leftover child process that keeps
	// stdout or stderr open would otherwise block Run until the timeout.
	waitDelay = 10 * time.Second
)

// Run expands placeholders in p.Command, resolves secrets, starts the command
// in workdir with the extra environment, writes combined output to logPath,
// enforces the provider timeout (killing the whole process tree), and
// classifies the tail of the output.
func Run(ctx context.Context, p config.Provider, workdir, briefPath, logPath string, secrets secret.Store, env []string) (Result, error) {
	var res Result

	brief, err := os.ReadFile(briefPath)
	if err != nil {
		return res, fmt.Errorf("provider %s: read brief: %w", p.ID, err)
	}
	if p.MaxPromptBytes > 0 && len(brief) > p.MaxPromptBytes {
		return res, fmt.Errorf("provider %s: brief is %d bytes, exceeds max_prompt_bytes %d", p.ID, len(brief), p.MaxPromptBytes)
	}

	absWorkdir, err := filepath.Abs(workdir)
	if err != nil {
		return res, fmt.Errorf("provider %s: resolve workdir: %w", p.ID, err)
	}
	absBrief, err := filepath.Abs(briefPath)
	if err != nil {
		return res, fmt.Errorf("provider %s: resolve brief path: %w", p.ID, err)
	}

	if len(p.Command) == 0 {
		return res, fmt.Errorf("provider %s: empty command", p.ID)
	}

	replacer := strings.NewReplacer(
		"{model}", p.Model,
		"{workdir}", absWorkdir,
		"{prompt_file}", absBrief,
		"{prompt}", string(brief),
	)
	argv := make([]string, len(p.Command))
	usedPromptPlaceholder := false
	for i, arg := range p.Command {
		if strings.Contains(arg, "{prompt}") {
			usedPromptPlaceholder = true
		}
		argv[i] = replacer.Replace(arg)
	}

	if goos == "windows" && usedPromptPlaceholder {
		if n := windowsCommandLineLen(argv); n > windowsCommandLineLimit {
			return res, fmt.Errorf("provider %s: expanded command line is %d characters, exceeds Windows limit of %d; use {prompt_file} or set \"stdin\": \"prompt\" instead of {prompt}", p.ID, n, windowsCommandLineLimit)
		}
	}

	for _, req := range p.Requires {
		if _, err := lookPath(req); err != nil {
			return res, fmt.Errorf("provider %s: missing required executable %q: %w", p.ID, req, err)
		}
	}
	if _, err := lookPath(argv[0]); err != nil {
		return res, fmt.Errorf("provider %s: missing executable %q: %w", p.ID, argv[0], err)
	}

	cmdEnv, err := buildEnv(p, secrets, env)
	if err != nil {
		return res, err
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return res, fmt.Errorf("provider %s: open log: %w", p.ID, err)
	}
	defer logFile.Close()

	tw := &tailWriter{file: logFile}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = absWorkdir
	cmd.Env = cmdEnv
	cmd.Stdout = tw
	cmd.Stderr = tw
	if p.Stdin == "prompt" {
		cmd.Stdin = bytes.NewReader(brief)
	}
	cmd.WaitDelay = waitDelay
	configureCmd(cmd)

	timeout := p.TimeoutDuration()
	var runCtx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	start := nowFunc()
	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("provider %s: start %q: %w", p.ID, argv[0], err)
	}

	var waitErr error
	done := make(chan struct{})
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()

	cancelled := false
	timedOut := false
	select {
	case <-done:
	case <-runCtx.Done():
		cancelled = true
		timedOut = errors.Is(runCtx.Err(), context.DeadlineExceeded)
		killTree(cmd, done)
		<-done
	}

	if errors.Is(waitErr, exec.ErrWaitDelay) {
		// The provider exited successfully, but processes it left behind
		// still held its output open; they belong to the job, so end them.
		killLeftovers(cmd)
		waitErr = nil
	}

	exitCode := 0
	if cancelled {
		exitCode = -1
	} else if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return res, fmt.Errorf("provider %s: wait: %w", p.ID, waitErr)
		}
	}

	tail := tw.String()
	patterns := limits.Patterns{Limit: p.LimitPatterns, Login: p.LoginPatterns}
	now := nowFunc()
	var outcome limits.Outcome
	if exitCode != 0 {
		outcome = limits.Classify(tail, patterns, now)
	} else {
		o := limits.Classify(tail, patterns, now)
		switch o.Kind {
		case limits.KindLimit, limits.KindLogin:
			outcome = o
		default:
			outcome = limits.Outcome{Kind: limits.KindOK}
		}
	}
	if cancelled {
		// Timeout/cancellation is a non-zero outcome; classify the tail so
		// limit/login messages printed before the kill are preserved, but a
		// plain timeout stays Other.
		if outcome.Kind == limits.KindOK {
			outcome = limits.Outcome{Kind: limits.KindOther}
		}
	}

	return Result{
		ExitCode: exitCode,
		Duration: time.Since(start),
		Outcome:  outcome,
		TimedOut: timedOut,
	}, nil
}

// buildEnv assembles os.Environ() + env + provider env, resolving
// "secret:<name>" values through secrets. Errors name the secret but never
// include any secret value.
func buildEnv(p config.Provider, secrets secret.Store, extra []string) ([]string, error) {
	out := append([]string(nil), os.Environ()...)
	out = append(out, extra...)
	if len(p.Env) > 0 {
		keys := make([]string, 0, len(p.Env))
		for k := range p.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := p.Env[k]
			if name, ok := strings.CutPrefix(v, "secret:"); ok {
				if secrets == nil {
					return nil, fmt.Errorf("provider %s: resolve secret %q: secret store unavailable", p.ID, name)
				}
				resolved, err := secrets.Get(name)
				if err != nil {
					return nil, fmt.Errorf("provider %s: resolve secret %q: %w", p.ID, name, err)
				}
				v = resolved
			}
			out = append(out, k+"="+v)
		}
	}
	return out, nil
}

// windowsCommandLineLen estimates the length in UTF-16 code units of the
// command line built from argv, including quoting overhead.
func windowsCommandLineLen(argv []string) int {
	total := 0
	for i, arg := range argv {
		if i > 0 {
			total++ // space separator
		}
		needQuote := strings.ContainsAny(arg, " \t\"")
		if needQuote {
			total += 2 // surrounding quotes
		}
		for _, r := range arg {
			n := utf16.RuneLen(r)
			if n < 0 {
				n = 1
			}
			total += n
			if r == '"' {
				total++ // escaped quote
			}
		}
	}
	return total
}

// tailWriter streams writes to the log file and keeps the last tailSize bytes
// in memory.
type tailWriter struct {
	mu   sync.Mutex
	file *os.File
	tail []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.file.Write(p)
	if n > 0 {
		w.tail = append(w.tail, p[:n]...)
		if len(w.tail) > tailSize {
			w.tail = append(w.tail[:0], w.tail[len(w.tail)-tailSize:]...)
		}
	}
	return n, err
}

func (w *tailWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.tail)
}
