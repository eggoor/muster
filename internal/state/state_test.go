package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpenCreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "state")
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if st == nil {
		t.Fatal("nil store")
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("not a dir: %v", info.Mode())
	}
	// Windows does not keep Unix permission bits; it reports 0777 for a directory.
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o700 {
		t.Fatalf("dir perm = %o, want 700", perm)
	}
}

func TestSnapshotMissingFile(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	f, err := st.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if f.Schema != 1 {
		t.Fatalf("Schema = %d, want 1", f.Schema)
	}
	if len(f.Providers) != 0 {
		t.Fatalf("Providers = %v, want empty", f.Providers)
	}
}

func TestUpdateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 19, 15, 0, 0, 0, time.UTC)
	st, err := Open(dir, func() time.Time { return base })
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	err = st.Update(func(f *File) error {
		f.Disable("iceman", base.Add(3*time.Hour), "rate limit")
		f.Record("iceman", true, base.Add(time.Minute))
		f.Record("iceman", false, base.Add(2*time.Minute))
		f.Record("other", true, base.Add(3*time.Minute))
		return nil
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	snap, err := st.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	ps, ok := snap.Providers["iceman"]
	if !ok {
		t.Fatalf("missing iceman: %v", snap.Providers)
	}
	if ps.DisabledTill == nil || !ps.DisabledTill.Equal(base.Add(3*time.Hour)) {
		t.Fatalf("disabled_till = %v, want %v", ps.DisabledTill, base.Add(3*time.Hour))
	}
	if ps.Reason != "rate limit" {
		t.Fatalf("reason = %q", ps.Reason)
	}
	if ps.Runs != 2 || ps.Successes != 1 || ps.Failures != 1 {
		t.Fatalf("counters = %+v", ps)
	}
	if !ps.LastUsed.Equal(base.Add(2 * time.Minute)) {
		t.Fatalf("last_used = %v", ps.LastUsed)
	}
	op, ok := snap.Providers["other"]
	if !ok || op.Runs != 1 || op.Successes != 1 || op.Failures != 0 {
		t.Fatalf("other = %+v", op)
	}
	if !op.LastUsed.Equal(base.Add(3 * time.Minute)) {
		t.Fatalf("other last_used = %v", op.LastUsed)
	}

	// The state file is written atomically with the expected JSON.
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("reading state.json: %v", err)
	}
	var raw struct {
		Schema    int                        `json:"schema"`
		Providers map[string]json.RawMessage `json:"providers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal state.json: %v\n%s", err, data)
	}
	if raw.Schema != 1 {
		t.Fatalf("schema = %d", raw.Schema)
	}
	if raw.Providers == nil || len(raw.Providers) != 2 {
		t.Fatalf("providers = %v", raw.Providers)
	}
	var iceman struct {
		DisabledTill *string `json:"disabled_till"`
		Reason       string  `json:"reason"`
		Runs         int     `json:"runs"`
		Successes    int     `json:"successes"`
		Failures     int     `json:"failures"`
		LastUsed     string  `json:"last_used"`
	}
	if err := json.Unmarshal(raw.Providers["iceman"], &iceman); err != nil {
		t.Fatalf("unmarshal iceman: %v", err)
	}
	if iceman.DisabledTill == nil || !strings.Contains(*iceman.DisabledTill, "2026-12-19T18:00:00Z") {
		t.Fatalf("disabled_till missing: %s", *iceman.DisabledTill)
	}
	if iceman.Reason != "rate limit" || iceman.Runs != 2 || iceman.Successes != 1 || iceman.Failures != 1 {
		t.Fatalf("iceman = %+v", iceman)
	}
	if iceman.LastUsed == "" {
		t.Fatal("last_used missing")
	}
}

func TestDisableKeepsLater(t *testing.T) {
	f := newFile()
	base := time.Now().UTC()
	f.Disable("p", base.Add(2*time.Hour), "first")
	f.Disable("p", base.Add(1*time.Hour), "earlier")
	if f.Providers["p"].DisabledTill == nil || !f.Providers["p"].DisabledTill.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("later disabled_till was replaced: %v", f.Providers["p"].DisabledTill)
	}
	f.Disable("p", base.Add(3*time.Hour), "later")
	if f.Providers["p"].DisabledTill == nil || !f.Providers["p"].DisabledTill.Equal(base.Add(3*time.Hour)) {
		t.Fatalf("later disabled_till = %v", f.Providers["p"].DisabledTill)
	}
	f.Disable("q", time.Time{}, "zero")
	if f.Providers["q"].DisabledTill != nil {
		t.Fatalf("zero until must not set disabled_till: %v", f.Providers["q"].DisabledTill)
	}
}

func TestRecordCounters(t *testing.T) {
	f := newFile()
	base := time.Now().UTC()
	f.Record("p", true, base)
	f.Record("p", false, base.Add(time.Second))
	f.Record("p", true, base.Add(2*time.Second))
	ps := f.Providers["p"]
	if ps.Runs != 3 || ps.Successes != 2 || ps.Failures != 1 {
		t.Fatalf("counters = %+v", ps)
	}
	if !ps.LastUsed.Equal(base.Add(2 * time.Second)) {
		t.Fatalf("last_used = %v", ps.LastUsed)
	}
}

func TestAvailableBoundary(t *testing.T) {
	now := time.Now().UTC()
	if !Available(ProviderState{}, now) {
		t.Fatal("empty provider must be available")
	}
	un := now.Add(time.Hour)
	ps := ProviderState{DisabledTill: &un}
	if Available(ps, now) {
		t.Fatal("provider disabled before until must not be available")
	}
	if !Available(ps, now.Add(2*time.Hour)) {
		t.Fatal("provider must be available after until")
	}
	eq := now
	ps2 := ProviderState{DisabledTill: &eq}
	if !Available(ps2, now) {
		t.Fatal("provider must be available at the boundary")
	}
}

func TestUpdateRemovesStaleLock(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	lockPath := filepath.Join(dir, "state.lock")
	if err := os.WriteFile(lockPath, []byte("999 2020-01-01T00:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("writing lock: %v", err)
	}
	old := time.Now().Add(-11 * time.Minute)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if err := st.Update(func(f *File) error {
		f.Record("p", true, time.Now())
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("stale lock still present: %v", err)
	}
	snap, err := st.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if got := snap.Providers["p"].Runs; got != 1 {
		t.Fatalf("Runs = %d, want 1", got)
	}
}

func TestUpdateLockTimeout(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	lockPath := filepath.Join(dir, "state.lock")
	if err := os.WriteFile(lockPath, []byte("999 2020-01-01T00:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("writing lock: %v", err)
	}
	// Keep the lock fresh so it is not considered stale.
	if err := os.Chtimes(lockPath, time.Now(), time.Now()); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	oldTimeout, oldPoll := lockTimeout, lockPollInterval
	lockTimeout = 60 * time.Millisecond
	lockPollInterval = 5 * time.Millisecond
	defer func() {
		lockTimeout, lockPollInterval = oldTimeout, oldPoll
	}()

	start := time.Now()
	err = st.Update(func(f *File) error { return nil })
	if err == nil {
		t.Fatal("expected lock timeout error")
	}
	if !strings.Contains(err.Error(), lockPath) {
		t.Fatalf("error %q does not name lock path %s", err, lockPath)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
	// The foreign lock must not be removed.
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file removed: %v", err)
	}
}

func TestConcurrentUpdates(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	const n = 8
	var wg sync.WaitGroup
	errCh := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- st.Update(func(f *File) error {
				f.Record("p", true, time.Now())
				return nil
			})
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent Update: %v", err)
		}
	}
	snap, err := st.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if got := snap.Providers["p"].Runs; got != n {
		t.Fatalf("Runs = %d, want %d", got, n)
	}
}

func TestUpdateReleasesLockOnError(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := errors.New("boom")
	err = st.Update(func(f *File) error { return want })
	if err == nil || err.Error() != want.Error() {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.lock")); !os.IsNotExist(err) {
		t.Fatalf("lock not released: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("state file written despite fn error")
	}
}

func TestUpdateReleasesLockOnPanic(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	func() {
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("expected panic")
			}
			if r != "boom" {
				t.Fatalf("panic value = %v", r)
			}
		}()
		st.Update(func(f *File) error { panic("boom") })
	}()
	if _, err := os.Stat(filepath.Join(dir, "state.lock")); !os.IsNotExist(err) {
		t.Fatalf("lock not released: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatal("state file written despite panic")
	}
}

func TestUpdateLockFileContent(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- st.Update(func(f *File) error {
			<-release
			return nil
		})
	}()

	lockPath := filepath.Join(dir, "state.lock")
	var content []byte
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(lockPath)
		if err == nil && len(b) > 0 {
			content = b
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if content == nil {
		t.Fatal("lock file never appeared")
	}
	fields := strings.Fields(string(content))
	if len(fields) != 2 {
		t.Fatalf("lock content = %q", string(content))
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid != os.Getpid() {
		t.Fatalf("lock pid = %q, want %d", fields[0], os.Getpid())
	}
	if _, err := time.Parse(time.RFC3339, fields[1]); err != nil {
		t.Fatalf("lock time = %q: %v", fields[1], err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock not removed: %v", err)
	}
}

func TestSetModelClearModel(t *testing.T) {
	base := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	later := base.Add(2 * time.Hour)

	tests := []struct {
		name string
		run  func(*File)
		id   string
		want ProviderState
	}{
		{
			name: "set model on missing entry",
			run: func(f *File) {
				f.SetModel("p", "gpt-4o-mini", base)
			},
			id: "p",
			want: ProviderState{
				Model:   "gpt-4o-mini",
				ModelAt: ptrTime(base),
			},
		},
		{
			name: "set model keeps other fields",
			run: func(f *File) {
				f.Disable("p", later, "rate limit")
				f.Record("p", true, base)
				f.Record("p", false, base.Add(time.Minute))
				f.SetModel("p", "m1", base.Add(3*time.Minute))
			},
			id: "p",
			want: ProviderState{
				DisabledTill: ptrTime(later),
				Reason:       "rate limit",
				Runs:         2,
				Successes:    1,
				Failures:     1,
				LastUsed:     base.Add(time.Minute),
				Model:        "m1",
				ModelAt:      ptrTime(base.Add(3 * time.Minute)),
			},
		},
		{
			name: "set model stores UTC",
			run: func(f *File) {
				// Use a non-UTC location.
				loc := time.FixedZone("X", 2*3600)
				f.SetModel("p", "m2", time.Date(2026, 12, 19, 14, 0, 0, 0, loc))
			},
			id: "p",
			want: ProviderState{
				Model:   "m2",
				ModelAt: ptrTime(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)),
			},
		},
		{
			name: "clear model keeps other fields",
			run: func(f *File) {
				f.Disable("p", later, "rate limit")
				f.Record("p", true, base)
				f.SetModel("p", "m1", base)
				f.ClearModel("p")
			},
			id: "p",
			want: ProviderState{
				DisabledTill: ptrTime(later),
				Reason:       "rate limit",
				Runs:         1,
				Successes:    1,
				Failures:     0,
				LastUsed:     base,
				Model:        "",
				ModelAt:      nil,
			},
		},
		{
			name: "clear model on missing entry creates empty-ish entry",
			run: func(f *File) {
				f.ClearModel("missing")
			},
			id:   "missing",
			want: ProviderState{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFile()
			tt.run(&f)
			got := f.Providers[tt.id]
			if got.Reason != tt.want.Reason || got.Runs != tt.want.Runs || got.Successes != tt.want.Successes || got.Failures != tt.want.Failures || got.Model != tt.want.Model {
				t.Fatalf("got = %+v, want = %+v", got, tt.want)
			}
			if !got.LastUsed.Equal(tt.want.LastUsed) {
				t.Fatalf("LastUsed = %v, want %v", got.LastUsed, tt.want.LastUsed)
			}
			if !sameTimePtr(got.DisabledTill, tt.want.DisabledTill) {
				t.Fatalf("DisabledTill = %v, want %v", timePtrString(got.DisabledTill), timePtrString(tt.want.DisabledTill))
			}
			if !sameTimePtr(got.ModelAt, tt.want.ModelAt) {
				t.Fatalf("ModelAt = %v, want %v", timePtrString(got.ModelAt), timePtrString(tt.want.ModelAt))
			}
		})
	}
}

func TestCachedModel(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	maxAge := 10 * time.Minute

	tests := []struct {
		name      string
		ps        ProviderState
		wantModel string
		wantOK    bool
	}{
		{
			name:      "fresh",
			ps:        ProviderState{Model: "m1", ModelAt: ptrTime(now.Add(-9 * time.Minute))},
			wantModel: "m1",
			wantOK:    true,
		},
		{
			name:      "stale at boundary",
			ps:        ProviderState{Model: "m1", ModelAt: ptrTime(now.Add(-10 * time.Minute))},
			wantModel: "",
			wantOK:    false,
		},
		{
			name:      "stale older",
			ps:        ProviderState{Model: "m1", ModelAt: ptrTime(now.Add(-11 * time.Minute))},
			wantModel: "",
			wantOK:    false,
		},
		{
			name:      "empty model",
			ps:        ProviderState{Model: "", ModelAt: ptrTime(now.Add(-1 * time.Minute))},
			wantModel: "",
			wantOK:    false,
		},
		{
			name:      "nil model_at",
			ps:        ProviderState{Model: "m1", ModelAt: nil},
			wantModel: "",
			wantOK:    false,
		},
		{
			name:      "empty state",
			ps:        ProviderState{},
			wantModel: "",
			wantOK:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := CachedModel(tt.ps, now, maxAge)
			if ok != tt.wantOK || got != tt.wantModel {
				t.Fatalf("CachedModel() = (%q, %v), want (%q, %v)", got, ok, tt.wantModel, tt.wantOK)
			}
		})
	}
}

func TestModelJSONRoundTrip(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	st, err := Open(dir, func() time.Time { return base })
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.Update(func(f *File) error {
		f.Record("p", true, base)
		f.SetModel("p", "gpt-4o-mini", base.Add(time.Minute))
		return nil
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	snap, err := st.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	ps := snap.Providers["p"]
	if ps.Model != "gpt-4o-mini" {
		t.Fatalf("Model = %q", ps.Model)
	}
	if ps.ModelAt == nil || !ps.ModelAt.Equal(base.Add(time.Minute)) {
		t.Fatalf("ModelAt = %v", ps.ModelAt)
	}
	if ps.Runs != 1 || ps.Successes != 1 {
		t.Fatalf("counters not preserved: %+v", ps)
	}

	// Verify JSON shape.
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var raw struct {
		Providers map[string]struct {
			Model   string  `json:"model"`
			ModelAt *string `json:"model_at"`
			Runs    int     `json:"runs"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, data)
	}
	p := raw.Providers["p"]
	if p.Model != "gpt-4o-mini" {
		t.Fatalf("json model = %q", p.Model)
	}
	if p.ModelAt == nil || *p.ModelAt != "2026-12-19T12:01:00Z" {
		t.Fatalf("json model_at = %v", p.ModelAt)
	}
	if p.Runs != 1 {
		t.Fatalf("json runs = %d", p.Runs)
	}

	// ClearModel round trip.
	if err := st.Update(func(f *File) error {
		f.ClearModel("p")
		return nil
	}); err != nil {
		t.Fatalf("Update clear: %v", err)
	}
	snap2, err := st.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot2: %v", err)
	}
	ps2 := snap2.Providers["p"]
	if ps2.Model != "" || ps2.ModelAt != nil {
		t.Fatalf("after clear: model=%q model_at=%v", ps2.Model, ps2.ModelAt)
	}
	if ps2.Runs != 1 || ps2.Successes != 1 {
		t.Fatalf("counters lost after clear: %+v", ps2)
	}
}

func ptrTime(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func timePtrString(p *time.Time) string {
	if p == nil {
		return "<nil>"
	}
	return p.UTC().Format(time.RFC3339Nano)
}
