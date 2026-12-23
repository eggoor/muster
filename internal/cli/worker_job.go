package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/state"
	"github.com/eggoor/muster/internal/worker"
	"github.com/eggoor/muster/internal/workspace"
)

const (
	// workerMaxWait is how long the worker waits in all to get one request
	// through. It covers per-minute quotas; at a longer limit the next provider
	// goes on.
	workerMaxWait = 2 * time.Minute
	// workerTries is how often a request may fail without the provider saying
	// when to try again.
	workerTries = 3
)

// workerJob lets API providers do an agent job through the built-in worker. The
// conversation belongs to the job, not to a provider: when one hits its limit,
// the next goes on where it stopped.
type workerJob struct {
	d         deps
	sec       secret.Store
	store     *state.Store
	ws        *workspace.Job
	jobDir    string
	briefPath string
	timeout   time.Duration // for one provider's attempt; 0 means the default

	log     *os.File
	session *worker.Session

	// Set once the job is done.
	report string
	model  string
}

// open starts the conversation, unless an earlier provider already did.
func (w *workerJob) open() error {
	if w.session != nil {
		return nil
	}
	brief, err := os.ReadFile(w.briefPath)
	if err != nil {
		return err
	}
	if w.log == nil {
		w.log, err = os.OpenFile(filepath.Join(w.jobDir, "output.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
	}
	w.session, err = worker.Start(w.ws, string(brief), w.log)
	return err
}

func (w *workerJob) close() {
	if w.session != nil {
		_ = w.session.Close()
	}
	if w.log != nil {
		_ = w.log.Close()
	}
}

// run lets one provider work on the job until it is done or the provider fails.
func (w *workerJob) run(ctx context.Context, p config.Provider) (limits.Outcome, error) {
	if err := w.open(); err != nil {
		return limits.Outcome{Kind: limits.KindOther, Reason: err.Error()}, err
	}
	timeout := w.timeout
	if timeout == 0 {
		// p's own timeout is for one request; a job gets as long as an agent CLI.
		timeout = config.Provider{Kind: "agent"}.TimeoutDuration()
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	report, model, err := w.converse(ctx, p)
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("timed out after %s: %w", timeout, err)
		}
		fmt.Fprintf(w.log, "\n=== %s stopped: %v\n", p.ID, err)
		return apiOutcome(w.d, w.store, p, err), err
	}
	w.report, w.model = report, model
	if err := os.WriteFile(filepath.Join(w.jobDir, "response.md"), []byte(report), 0o600); err != nil {
		return limits.Outcome{Kind: limits.KindOther, Reason: "write response: " + err.Error()}, err
	}
	return limits.Outcome{Kind: limits.KindOK}, nil
}

func (w *workerJob) converse(ctx context.Context, p config.Provider) (report, model string, err error) {
	conn, err := connectAPI(ctx, w.d, w.sec, w.store, p)
	if err != nil {
		return "", "", err
	}
	fmt.Fprintf(w.log, "\n=== %s, model %s\n", p.ID, conn.model)
	report, err = w.session.Run(ctx, func(ctx context.Context, system string, conversation []api.Message) (api.Response, error) {
		return w.chat(ctx, conn, system, conversation)
	})
	return report, conn.model, err
}

// chat sends one request and repeats it after a short limit or a passing
// failure, because giving up would waste what the job has cost so far.
func (w *workerJob) chat(ctx context.Context, conn apiConn, system string, conversation []api.Message) (api.Response, error) {
	var waited time.Duration
	untold := 0 // failures without a time to try again
	for try := 1; ; try++ {
		callCtx, cancel := contextWithTimeout(ctx, conn.p.TimeoutDuration())
		resp, err := conn.chat(callCtx, system, conversation)
		cancel()
		if err == nil {
			return resp, nil
		}
		wait, told := w.retryAfter(conn.p, err, try)
		if !told {
			untold++
		}
		if wait == 0 || untold == workerTries || waited+wait > workerMaxWait {
			return resp, err
		}
		waited += wait
		fmt.Fprintf(w.log, "\n=== waiting %s: %v\n", wait.Round(time.Second), err)
		if w.d.sleep(ctx, wait) != nil {
			return resp, err
		}
	}
}

// retryAfter returns how long to wait before a failed request is worth sending
// again, or 0 when it is not, and whether the provider told so.
func (w *workerJob) retryAfter(p config.Provider, err error, try int) (wait time.Duration, told bool) {
	pause := time.Duration(try) * 10 * time.Second
	var he *api.HTTPError
	if !errors.As(err, &he) {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return 0, false
		}
		return pause, false // the connection failed or broke off
	}
	now := w.d.now().UTC()
	o := limits.FromHTTP(he.Status, he.Header, he.Body, limits.Patterns{Limit: p.LimitPatterns, Login: p.LoginPatterns}, now)
	// A server error may speak of insufficient capacity, which passes.
	noBalance := he.Status == http.StatusPaymentRequired || he.Status < 500 && bytes.Contains(bytes.ToLower(he.Body), []byte("insufficient"))
	switch {
	case o.Kind == limits.KindLogin, limits.TooLarge(he.Status, he.Body), noBalance:
		return 0, false
	case o.Kind == limits.KindLimit && !o.ResetAt.IsZero():
		// The time given can prove too short, so wait longer with every try.
		if wait = o.ResetAt.Sub(now) + time.Second; wait < pause/2 {
			wait = pause / 2
		}
		return wait, true
	case o.Kind == limits.KindLimit || he.Status >= 500 || he.Status == http.StatusOK: // the last: an error in the answer
		return pause, false
	}
	return 0, false
}
