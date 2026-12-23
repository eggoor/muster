package dispatch

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/state"
)

func fakeNow() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) }

func TestSelectFilters(t *testing.T) {
	now := fakeNow()
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "agent1", Kind: "agent", Capabilities: []string{"code", "review"}, Strength: 4, Order: 10, Cost: "free", DataPolicy: "no-training", Requires: []string{"tool1"}},
		{ID: "agent2", Kind: "agent", Capabilities: []string{"code"}, Strength: 2, Order: 20, Cost: "paid", DataPolicy: "unknown", Requires: []string{"tool2"}},
		{ID: "api1", Kind: "api", Capabilities: []string{"text"}, Strength: 3, Order: 30, Cost: "free", DataPolicy: "trains"},
		{ID: "api2", Kind: "api", Capabilities: []string{"code"}, Strength: 5, Order: 5, Cost: "paid", DataPolicy: "may-log"},
	}}
	st := state.File{Schema: 1, Providers: map[string]state.ProviderState{}}
	look := func(name string) (string, error) {
		if name == "tool1" {
			return "/bin/tool1", nil
		}
		return "", errors.New("missing")
	}

	tests := []struct {
		name      string
		req       Request
		wantIDs   []string
		wantSkips map[string]string
	}{
		{
			name:    "kind filter",
			req:     Request{Kind: "api", AllowPaid: true, AllowTraining: true},
			wantIDs: []string{"api2", "api1"},
			wantSkips: map[string]string{
				"agent1": "kind",
				"agent2": "kind",
			},
		},
		{
			name:    "capability missing",
			req:     Request{Kind: "agent", Capabilities: []string{"review"}, AllowPaid: true},
			wantIDs: []string{"agent1"},
			wantSkips: map[string]string{
				"agent2": "capability review missing",
				"api1":   "capability code missing",
				"api2":   "capability review missing",
			},
		},
		{
			name:    "paid filtered",
			req:     Request{Kind: "agent"},
			wantIDs: []string{"agent1"},
			wantSkips: map[string]string{
				"agent2": "paid (use --allow-paid)",
				"api1":   "capability code missing",
				"api2":   "paid (use --allow-paid)",
			},
		},
		{
			name:    "training filtered",
			req:     Request{Kind: "api", AllowPaid: true},
			wantIDs: []string{"api2"},
			wantSkips: map[string]string{
				"agent1": "kind",
				"agent2": "kind",
				"api1":   "trains on data (use --allow-training)",
			},
		},
		{
			name:    "strength filter",
			req:     Request{Kind: "agent", AllowPaid: true, MinStrength: 3},
			wantIDs: []string{"api2", "agent1"},
			wantSkips: map[string]string{
				"agent2": "strength",
				"api1":   "capability code missing",
			},
		},
		{
			name:    "missing exe",
			req:     Request{Kind: "agent", AllowPaid: true},
			wantIDs: []string{"api2", "agent1"},
			wantSkips: map[string]string{
				"agent2": "missing tool2",
				"api1":   "capability code missing",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, skips := Select(cat, st, tt.req, look, now)
			var ids []string
			for _, p := range got {
				ids = append(ids, p.ID)
			}
			if !equalStrings(ids, tt.wantIDs) {
				t.Fatalf("ids=%v want %v (skips=%v)", ids, tt.wantIDs, skips)
			}
			gotSkips := map[string]string{}
			for _, s := range skips {
				gotSkips[s.ID] = s.Reason
			}
			for id, reason := range tt.wantSkips {
				if gotSkips[id] != reason {
					t.Fatalf("skip %s=%q want %q (all=%v)", id, gotSkips[id], reason, gotSkips)
				}
			}
		})
	}
}

func TestSelectDisabledSkipReason(t *testing.T) {
	now := fakeNow()
	until := now.Add(2 * time.Hour)
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "p1", Kind: "api", Cost: "free", DataPolicy: "no-training", Capabilities: []string{"text"}, Strength: 3, Order: 1},
	}}
	st := state.File{Schema: 1, Providers: map[string]state.ProviderState{
		"p1": {DisabledTill: &until, Reason: "rate limit"},
	}}
	got, skips := Select(cat, st, Request{Kind: "api"}, nil, now)
	if len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	if len(skips) != 1 || skips[0].Reason != "disabled until 2026-12-19T14:00:00Z: rate limit" {
		t.Fatalf("skips=%v", skips)
	}
}

func TestSelectOrdering(t *testing.T) {
	now := fakeNow()
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "b", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 10, Strength: 3},
		{ID: "a", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 10, Strength: 5},
		{ID: "c", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 10, Strength: 5},
		{ID: "d", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 5, Strength: 1},
	}}
	st := state.File{Schema: 1, Providers: map[string]state.ProviderState{
		"a": {Runs: 10, Successes: 5},  // rate 0.5
		"c": {Runs: 10, Successes: 9},  // rate 0.9
		"b": {Runs: 10, Successes: 10}, // rate 1.0 but lower strength
		// d no state => unknown 0.5
	}}
	got, _ := Select(cat, st, Request{Kind: "api"}, nil, now)
	ids := idsOf(got)
	// order 5 first (d), then order 10: strength 5 before 3 => c(0.9),a(0.5) then b(strength 3)
	want := []string{"d", "c", "a", "b"}
	if !equalStrings(ids, want) {
		t.Fatalf("ids=%v want %v", ids, want)
	}
}

func TestSelectExplicitIDsOrder(t *testing.T) {
	now := fakeNow()
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "a", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 1, Strength: 5},
		{ID: "b", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 2, Strength: 1},
		{ID: "c", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 3, Strength: 3},
	}}
	st := state.File{Schema: 1, Providers: map[string]state.ProviderState{}}
	got, skips := Select(cat, st, Request{IDs: []string{"c", "missing", "a"}, Kind: "api"}, nil, now)
	if !equalStrings(idsOf(got), []string{"c", "a"}) {
		t.Fatalf("ids=%v", idsOf(got))
	}
	if len(skips) != 1 || skips[0].ID != "missing" || skips[0].Reason != "unknown id" {
		t.Fatalf("skips=%v", skips)
	}
}

func TestRunFallbackOnLimitAndLogin(t *testing.T) {
	now := fakeNow()
	dir := t.TempDir()
	store, err := state.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	candidates := []config.Provider{{ID: "p1"}, {ID: "p2"}, {ID: "p3"}}
	calls := 0
	attempts, err := Run(context.Background(), candidates, func(p config.Provider) (limits.Outcome, error) {
		calls++
		switch p.ID {
		case "p1":
			return limits.Outcome{Kind: limits.KindLimit, Reason: "rate limit", ResetAt: now.Add(2 * time.Hour)}, nil
		case "p2":
			return limits.Outcome{Kind: limits.KindLogin, Reason: "unauthorized"}, nil
		default:
			return limits.Outcome{Kind: limits.KindOK}, nil
		}
	}, store, func() time.Time { return now })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if calls != 3 {
		t.Fatalf("calls=%d", calls)
	}
	if len(attempts) != 3 {
		t.Fatalf("attempts=%d", len(attempts))
	}
	snap, _ := store.Snapshot()
	p1 := snap.Providers["p1"]
	if p1.DisabledTill == nil || !p1.DisabledTill.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("p1 disabled_till=%v", p1.DisabledTill)
	}
	if p1.Reason != "rate limit" {
		t.Fatalf("p1 reason=%q", p1.Reason)
	}
	if p1.Runs != 1 || p1.Failures != 1 {
		t.Fatalf("p1 runs/failures=%d/%d", p1.Runs, p1.Failures)
	}
	p2 := snap.Providers["p2"]
	if p2.DisabledTill == nil || !p2.DisabledTill.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("p2 disabled_till=%v", p2.DisabledTill)
	}
	if p2.Reason != "login required" {
		t.Fatalf("p2 reason=%q", p2.Reason)
	}
	p3 := snap.Providers["p3"]
	if p3.Runs != 1 || p3.Successes != 1 {
		t.Fatalf("p3 runs/successes=%d/%d", p3.Runs, p3.Successes)
	}
	if p3.DisabledTill != nil {
		t.Fatalf("p3 should not be disabled: %v", p3.DisabledTill)
	}
}

func TestRunStopsOnOther(t *testing.T) {
	now := fakeNow()
	dir := t.TempDir()
	store, err := state.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	candidates := []config.Provider{{ID: "p1"}, {ID: "p2"}}
	calls := 0
	boom := errors.New("boom")
	attempts, err := Run(context.Background(), candidates, func(p config.Provider) (limits.Outcome, error) {
		calls++
		return limits.Outcome{Kind: limits.KindOther, Reason: "crash"}, boom
	}, store, func() time.Time { return now })
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	if len(attempts) != 1 || attempts[0].ProviderID != "p1" {
		t.Fatalf("attempts=%v", attempts)
	}
	snap, _ := store.Snapshot()
	p1 := snap.Providers["p1"]
	if p1.Runs != 1 || p1.Failures != 1 {
		t.Fatalf("p1 runs/failures=%d/%d", p1.Runs, p1.Failures)
	}
	if p1.DisabledTill != nil {
		t.Fatalf("p1 should not be disabled on Other: %v", p1.DisabledTill)
	}
}

func TestRunStopsOnOtherOutcomeWithoutErr(t *testing.T) {
	now := fakeNow()
	dir := t.TempDir()
	store, _ := state.Open(dir, func() time.Time { return now })
	candidates := []config.Provider{{ID: "p1"}, {ID: "p2"}}
	calls := 0
	attempts, err := Run(context.Background(), candidates, func(p config.Provider) (limits.Outcome, error) {
		calls++
		return limits.Outcome{Kind: limits.KindOther, Reason: "bad"}, nil
	}, store, func() time.Time { return now })
	if err == nil {
		t.Fatalf("expected error")
	}
	if calls != 1 || len(attempts) != 1 {
		t.Fatalf("calls=%d attempts=%v err=%v", calls, attempts, err)
	}
}

func idsOf(ps []config.Provider) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSelectSecretCheck(t *testing.T) {
	now := fakeNow()
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "api-missing", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 1, Strength: 3, API: &config.APISpec{BaseURL: "https://x", Model: "m", Secret: "groq"}},
		{ID: "api-present", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 2, Strength: 3, API: &config.APISpec{BaseURL: "https://x", Model: "m", Secret: "openrouter"}},
		{ID: "api-nosecret", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 3, Strength: 3, API: &config.APISpec{BaseURL: "https://x", Model: "m"}},
		{ID: "agent1", Kind: "agent", Cost: "free", DataPolicy: "no-training", Order: 4, Strength: 3, Command: []string{"tool1"}, Requires: []string{"tool1"}},
		{ID: "api-filtered-kind", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 5, Strength: 3, API: &config.APISpec{BaseURL: "https://x", Model: "m", Secret: "secretx"}},
	}}
	st := state.File{Schema: 1, Providers: map[string]state.ProviderState{}}
	look := func(name string) (string, error) { return "/bin/" + name, nil }

	type tc struct {
		name      string
		req       Request
		wantIDs   []string
		wantSkips map[string]string
		wantCalls map[string]int
	}
	tests := []tc{
		{
			name: "missing secret skipped",
			req: Request{
				Kind:      "api",
				AllowPaid: false,
				HasSecret: func(name string) bool { return name != "groq" },
			},
			wantIDs: []string{"api-present", "api-nosecret", "api-filtered-kind"},
			wantSkips: map[string]string{
				"api-missing": "missing secret groq",
				"agent1":      "kind",
			},
			wantCalls: map[string]int{"groq": 1, "openrouter": 1, "secretx": 1},
		},
		{
			name: "present secret selected",
			req: Request{
				IDs:       []string{"api-present"},
				Kind:      "api",
				HasSecret: func(name string) bool { return name == "openrouter" },
			},
			wantIDs:   []string{"api-present"},
			wantSkips: map[string]string{},
			wantCalls: map[string]int{"openrouter": 1},
		},
		{
			name: "nil HasSecret selects",
			req: Request{
				IDs:  []string{"api-missing"},
				Kind: "api",
			},
			wantIDs:   []string{"api-missing"},
			wantSkips: map[string]string{},
			wantCalls: map[string]int{},
		},
		{
			name: "agent provider never asked about secrets",
			req: Request{
				Kind:      "agent",
				AllowPaid: false,
				HasSecret: func(name string) bool {
					// should never be called
					return false
				},
			},
			wantIDs: []string{"agent1"},
			wantSkips: map[string]string{
				"api-missing":       "capability code missing",
				"api-present":       "capability code missing",
				"api-nosecret":      "capability code missing",
				"api-filtered-kind": "capability code missing",
			},
			wantCalls: map[string]int{},
		},
		{
			name: "provider filtered out by kind never triggers HasSecret call",
			req: Request{
				Kind: "agent",
				HasSecret: func(name string) bool {
					return false
				},
			},
			wantIDs: []string{"agent1"},
			wantSkips: map[string]string{
				"api-missing":       "capability code missing",
				"api-present":       "capability code missing",
				"api-nosecret":      "capability code missing",
				"api-filtered-kind": "capability code missing",
			},
			wantCalls: map[string]int{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := map[string]int{}
			req := tt.req
			if req.HasSecret != nil {
				orig := req.HasSecret
				req.HasSecret = func(name string) bool {
					calls[name]++
					return orig(name)
				}
			}
			got, skips := Select(cat, st, req, look, now)
			if !equalStrings(idsOf(got), tt.wantIDs) {
				t.Fatalf("ids=%v want %v skips=%v", idsOf(got), tt.wantIDs, skips)
			}
			gotSkips := map[string]string{}
			for _, s := range skips {
				gotSkips[s.ID] = s.Reason
			}
			for id, reason := range tt.wantSkips {
				if gotSkips[id] != reason {
					t.Fatalf("skip %s=%q want %q (all=%v)", id, gotSkips[id], reason, gotSkips)
				}
			}
			for name, wantN := range tt.wantCalls {
				if calls[name] != wantN {
					t.Fatalf("calls[%s]=%d want %d (all=%v)", name, calls[name], wantN, calls)
				}
			}
			if len(tt.wantCalls) == 0 && len(calls) != 0 {
				t.Fatalf("expected no calls, got %v", calls)
			}
		})
	}
}

func TestSelectSecretCheckExplicitAndAuto(t *testing.T) {
	now := fakeNow()
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "a", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 1, Strength: 3, API: &config.APISpec{BaseURL: "https://x", Model: "m", Secret: "s1"}},
		{ID: "b", Kind: "api", Cost: "free", DataPolicy: "no-training", Order: 2, Strength: 3, API: &config.APISpec{BaseURL: "https://x", Model: "m", Secret: "s2"}},
	}}
	st := state.File{Schema: 1, Providers: map[string]state.ProviderState{}}

	// Explicit IDs.
	got, skips := Select(cat, st, Request{IDs: []string{"a", "b"}, Kind: "api", HasSecret: func(name string) bool { return name == "s2" }}, nil, now)
	if !equalStrings(idsOf(got), []string{"b"}) {
		t.Fatalf("explicit ids=%v", idsOf(got))
	}
	if len(skips) != 1 || skips[0].ID != "a" || skips[0].Reason != "missing secret s1" {
		t.Fatalf("explicit skips=%v", skips)
	}

	// Auto.
	got2, skips2 := Select(cat, st, Request{Kind: "api", HasSecret: func(name string) bool { return name == "s2" }}, nil, now)
	if !equalStrings(idsOf(got2), []string{"b"}) {
		t.Fatalf("auto ids=%v", idsOf(got2))
	}
	if len(skips2) != 1 || skips2[0].ID != "a" || skips2[0].Reason != "missing secret s1" {
		t.Fatalf("auto skips=%v", skips2)
	}
}

func TestSelectAPIForAgentJobs(t *testing.T) {
	cat := config.Catalog{Providers: []config.Provider{
		{ID: "cli", Kind: "agent", Capabilities: []string{"code"}, Order: 1, Cost: "free"},
		{ID: "coder", Kind: "api", Capabilities: []string{"code", "text"}, Order: 2, Cost: "free"},
		{ID: "texts", Kind: "api", Capabilities: []string{"text"}, Order: 3, Cost: "free"},
		{ID: "trains", Kind: "api", Capabilities: []string{"code"}, Order: 4, Cost: "free", DataPolicy: "trains"},
	}}
	tests := []struct {
		name string
		req  Request
		want []string
	}{
		{"auto needs the code capability", Request{Kind: "agent"}, []string{"cli", "coder"}},
		{"a named provider does not", Request{Kind: "agent", IDs: []string{"texts", "coder"}}, []string{"texts", "coder"}},
		{"unless capabilities are asked for", Request{Kind: "agent", IDs: []string{"texts"}, Capabilities: []string{"code"}}, nil},
		{"training needs permission even when named", Request{Kind: "agent", IDs: []string{"trains"}}, nil},
		{"a CLI never takes API jobs", Request{Kind: "api", IDs: []string{"cli", "texts"}}, []string{"texts"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, skips := Select(cat, state.File{}, tt.req, nil, fakeNow())
			if !equalStrings(idsOf(got), tt.want) {
				t.Fatalf("ids=%v want %v (skips=%v)", idsOf(got), tt.want, skips)
			}
		})
	}
}

func TestRunErrStopDisablesWithoutFallback(t *testing.T) {
	now := fakeNow()
	store, err := state.Open(t.TempDir(), fakeNow)
	if err != nil {
		t.Fatal(err)
	}
	attempts, err := Run(context.Background(), []config.Provider{{ID: "a"}, {ID: "b"}}, func(config.Provider) (limits.Outcome, error) {
		return limits.Outcome{Kind: limits.KindLimit, Reason: "quota", ResetAt: now.Add(time.Hour)}, fmt.Errorf("%w: half done", ErrStop)
	}, store, fakeNow)
	if !errors.Is(err, ErrStop) || len(attempts) != 1 {
		t.Fatalf("%d attempts, error %v", len(attempts), err)
	}
	snap, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if ps := snap.Providers["a"]; ps.DisabledTill == nil || !ps.DisabledTill.Equal(now.Add(time.Hour)) {
		t.Fatalf("a = %+v, want it disabled for an hour", ps)
	}
}
