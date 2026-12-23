package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/state"
)

// ErrStop, wrapped in the error of an attempt, keeps Run from trying the next
// provider. A limit or login outcome still disables the provider.
var ErrStop = errors.New("no fallback")

// Request describes which providers to select.
type Request struct {
	IDs           []string
	Kind          string
	Capabilities  []string
	AllowPaid     bool
	AllowTraining bool
	MinStrength   int
	// HasSecret reports whether the named secret can be resolved. When nil, secrets are assumed present.
	HasSecret func(name string) bool
}

// Skip records why a provider was not selected.
type Skip struct {
	ID     string
	Reason string
}

// Attempt records one provider attempt.
type Attempt struct {
	ProviderID string
	Outcome    limits.Outcome
	Err        error
	Duration   time.Duration
}

// Attempts is the ordered list of attempts made by Run.
type Attempts []Attempt

// Select returns candidates in order and the reasons others were skipped.
func Select(cat config.Catalog, st state.File, req Request, lookPath func(string) (string, error), now time.Time) ([]config.Provider, []Skip) {
	if lookPath == nil {
		lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	}
	now = now.UTC()
	if len(req.IDs) > 0 {
		return selectExplicit(cat, st, req, lookPath, now)
	}
	return selectAuto(cat, st, req, lookPath, now)
}

func selectExplicit(cat config.Catalog, st state.File, req Request, lookPath func(string) (string, error), now time.Time) ([]config.Provider, []Skip) {
	var out []config.Provider
	var skips []Skip
	for _, id := range req.IDs {
		p, ok := cat.Get(id)
		if !ok {
			skips = append(skips, Skip{ID: id, Reason: "unknown id"})
			continue
		}
		if reason, ok := skipReason(p, true, st, req, lookPath, now); ok {
			skips = append(skips, Skip{ID: p.ID, Reason: reason})
			continue
		}
		out = append(out, p)
	}
	return out, skips
}

func selectAuto(cat config.Catalog, st state.File, req Request, lookPath func(string) (string, error), now time.Time) ([]config.Provider, []Skip) {
	type cand struct {
		p    config.Provider
		rate float64
	}
	var cands []cand
	var skips []Skip
	for _, p := range cat.Providers {
		if reason, ok := skipReason(p, false, st, req, lookPath, now); ok {
			skips = append(skips, Skip{ID: p.ID, Reason: reason})
			continue
		}
		cands = append(cands, cand{p: p, rate: successRate(st.Providers[p.ID])})
	}
	sort.Slice(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.p.Order != b.p.Order {
			return a.p.Order < b.p.Order
		}
		if a.p.Strength != b.p.Strength {
			return a.p.Strength > b.p.Strength
		}
		if a.rate != b.rate {
			return a.rate > b.rate
		}
		return a.p.ID < b.p.ID
	})
	out := make([]config.Provider, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.p)
	}
	return out, skips
}

func successRate(ps state.ProviderState) float64 {
	if ps.Runs <= 0 {
		return 0.5
	}
	return float64(ps.Successes) / float64(ps.Runs)
}

func skipReason(p config.Provider, named bool, st state.File, req Request, lookPath func(string) (string, error), now time.Time) (string, bool) {
	if req.Kind != "" && p.Kind != req.Kind {
		if req.Kind != "agent" || p.Kind != "api" {
			return "kind", true
		}
		// An API provider does agent jobs through the built-in worker, which
		// sends it files of the repository. Auto selection must not do that
		// unless the user gave the provider the capability.
		if !named && !hasCapability(p.Capabilities, "code") {
			return "capability code missing", true
		}
	}
	for _, cap := range req.Capabilities {
		if !hasCapability(p.Capabilities, cap) {
			return "capability " + cap + " missing", true
		}
	}
	cost := p.Cost
	if cost == "" {
		cost = "paid"
	}
	if cost == "paid" && !req.AllowPaid {
		return "paid (use --allow-paid)", true
	}
	dp := p.DataPolicy
	if dp == "" {
		dp = "unknown"
	}
	if dp == "trains" && !req.AllowTraining {
		return "trains on data (use --allow-training)", true
	}
	strength := p.Strength
	if strength == 0 {
		strength = 3
	}
	if req.MinStrength > 0 && strength < req.MinStrength {
		return "strength", true
	}
	ps := st.Providers[p.ID]
	if !state.Available(ps, now) {
		until := ""
		if ps.DisabledTill != nil {
			until = ps.DisabledTill.UTC().Format(time.RFC3339)
		}
		reason := ps.Reason
		return fmt.Sprintf("disabled until %s: %s", until, reason), true
	}
	if p.Kind == "agent" {
		for _, exe := range p.Requires {
			if _, err := lookPath(exe); err != nil {
				return "missing " + exe, true
			}
		}
	}
	if p.Kind == "api" && p.API != nil && p.API.Secret != "" && req.HasSecret != nil && !req.HasSecret(p.API.Secret) {
		return "missing secret " + p.API.Secret, true
	}
	return "", false
}

func hasCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}

// Run tries candidates in order. It records every attempt in state,
// disables on Limit (until Outcome.DisableUntil(now)) and Login (24 h,
// reason "login required"), stops on Other and on ErrStop. It returns the
// attempts made.
func Run(ctx context.Context, candidates []config.Provider, attempt func(config.Provider) (limits.Outcome, error), store *state.Store, now func() time.Time) (Attempts, error) {
	if now == nil {
		now = time.Now
	}
	var attempts Attempts
	for _, p := range candidates {
		if err := ctx.Err(); err != nil {
			return attempts, err
		}
		start := now()
		outcome, err := attempt(p)
		dur := now().Sub(start)
		if dur < 0 {
			dur = 0
		}
		attempts = append(attempts, Attempt{
			ProviderID: p.ID,
			Outcome:    outcome,
			Err:        err,
			Duration:   dur,
		})

		// Record state for every attempt.
		at := now()
		success := err == nil && outcome.Kind == limits.KindOK
		if store != nil {
			_ = store.Update(func(f *state.File) error {
				f.Record(p.ID, success, at)
				switch outcome.Kind {
				case limits.KindLimit:
					f.Disable(p.ID, outcome.DisableUntil(at), outcome.Reason)
				case limits.KindLogin:
					f.Disable(p.ID, at.Add(24*time.Hour), "login required")
				}
				return nil
			})
		}

		switch {
		case err == nil && outcome.Kind == limits.KindOK:
			return attempts, nil
		case errors.Is(err, ErrStop):
			return attempts, err
		case outcome.Kind == limits.KindLimit:
			continue
		case outcome.Kind == limits.KindLogin:
			continue
		default:
			// Other failure: stop and report.
			if err != nil {
				return attempts, err
			}
			return attempts, fmt.Errorf("provider %s failed: %s", p.ID, outcome.Reason)
		}
	}
	return attempts, nil
}
