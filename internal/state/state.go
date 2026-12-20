package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Lock tuning variables. They are unexported so tests can shorten the
// timeout and the poll interval.
var (
	lockTimeout      = 30 * time.Second
	lockPollInterval = 50 * time.Millisecond
)

// staleLockAge is how old a lock file may be (by mtime) before it is
// considered stale and may be removed.
const staleLockAge = 10 * time.Minute

// ProviderState is the runtime state for a single provider.
type ProviderState struct {
	DisabledTill *time.Time `json:"disabled_till,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Runs         int        `json:"runs,omitempty"`
	Successes    int        `json:"successes,omitempty"`
	Failures     int        `json:"failures,omitempty"`
	LastUsed     time.Time  `json:"last_used,omitempty"`
	// Model is the model chosen for a provider whose api.model is "auto".
	Model string `json:"model,omitempty"`
	// ModelAt is when Model was chosen.
	ModelAt *time.Time `json:"model_at,omitempty"`
}

// File is the on-disk state: a schema version and per-provider state.
type File struct {
	Schema    int                      `json:"schema"`
	Providers map[string]ProviderState `json:"providers"`
}

// newFile returns an empty state with the default schema.
func newFile() File {
	return File{Schema: 1, Providers: map[string]ProviderState{}}
}

// ensureProviders initializes the providers map if needed.
func (f *File) ensure() {
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
}

// Store is the runtime state store.
type Store struct {
	dir      string
	now      func() time.Time
	lockPath string
}

// Open creates the state directory if missing and returns a Store.
// The now func provides the current time (defaults to time.Now).
func Open(dir string, now func() time.Time) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating state dir: %w", err)
	}
	if now == nil {
		now = time.Now
	}
	return &Store{
		dir:      dir,
		now:      now,
		lockPath: filepath.Join(dir, "state.lock"),
	}, nil
}

// Snapshot reads the current state file without locking.
// A missing file returns an empty state.
func (s *Store) Snapshot() (File, error) {
	path := filepath.Join(s.dir, "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return newFile(), nil
		}
		return File{}, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, err
	}
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
	if f.Schema == 0 {
		f.Schema = 1
	}
	return f, nil
}

// Available returns true if the provider is available.
// A provider is available when disabled_till is empty (nil) or not after now.
func Available(ps ProviderState, now time.Time) bool {
	if ps.DisabledTill == nil {
		return true
	}
	return !ps.DisabledTill.After(now)
}

// Disable sets the disabled_till for a provider, never moving the time
// earlier: a later disabled_till is kept.
func (f *File) Disable(id string, until time.Time, reason string) {
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
	ps, ok := f.Providers[id]
	if !ok {
		ps = ProviderState{}
		f.Providers[id] = ps
	}
	if !until.IsZero() && (ps.DisabledTill == nil || until.After(*ps.DisabledTill)) {
		u := until
		ps.DisabledTill = &u
	}
	ps.Reason = reason
	f.Providers[id] = ps
}

// Record updates Runs, Successes/Failures, and LastUsed for a provider.
func (f *File) Record(id string, success bool, at time.Time) {
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
	ps, ok := f.Providers[id]
	if !ok {
		ps = ProviderState{}
		f.Providers[id] = ps
	}
	ps.Runs++
	if success {
		ps.Successes++
	} else {
		ps.Failures++
	}
	ps.LastUsed = at
	f.Providers[id] = ps
}

// SetModel records the model chosen for an "auto" provider.
func (f *File) SetModel(id, model string, at time.Time) {
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
	ps := f.Providers[id]
	ps.Model = model
	t := at.UTC()
	ps.ModelAt = &t
	f.Providers[id] = ps
}

// ClearModel forgets the chosen model so the next run picks again.
func (f *File) ClearModel(id string) {
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
	ps := f.Providers[id]
	ps.Model = ""
	ps.ModelAt = nil
	f.Providers[id] = ps
}

// CachedModel returns the chosen model when it was chosen less than maxAge before now.
func CachedModel(ps ProviderState, now time.Time, maxAge time.Duration) (string, bool) {
	if ps.Model == "" || ps.ModelAt == nil {
		return "", false
	}
	if now.Sub(*ps.ModelAt) >= maxAge {
		return "", false
	}
	return ps.Model, true
}

// writeFile atomically writes the File to disk using a temp file + rename.
func (s *Store) writeFile(f *File) error {
	if f.Providers == nil {
		f.Providers = map[string]ProviderState{}
	}
	path := filepath.Join(s.dir, "state.json")
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(s.dir, ".state.json-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	removed := true
	defer func() {
		if removed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	removed = false
	return nil
}

// Update takes the lock (O_CREATE|O_EXCL state.lock), re-reads the file,
// calls fn, writes atomically, and releases the lock.
// A lock older than 10 minutes (by file mtime) is considered stale and removed.
// It retries every lockPollInterval and gives up after lockTimeout with an
// error naming the lock path.
// The lock is also released on fn error or panic.
func (s *Store) Update(fn func(*File) error) error {
	lockPath := s.lockPath
	deadline := s.now().Add(lockTimeout)

	for {
		// Try to acquire lock with O_CREATE|O_EXCL.
		fd, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			// The lock is ours now: release it when Update returns,
			// even if fn panics or returns an error.
			defer func() {
				_ = os.Remove(lockPath)
				if r := recover(); r != nil {
					panic(r)
				}
			}()

			// Write the pid and time into the lock file, then close.
			now := s.now()
			if _, err := fmt.Fprintf(fd, "%d %s\n", os.Getpid(), now.Format(time.RFC3339)); err != nil {
				_ = fd.Close()
				return fmt.Errorf("writing lock file %s: %w", lockPath, err)
			}
			if err := fd.Close(); err != nil {
				return fmt.Errorf("closing lock file %s: %w", lockPath, err)
			}

			// Re-read the current state.
			file, err := s.Snapshot()
			if err != nil {
				return err
			}

			// Call the user function with panic recovery to release the lock.
			if err := fn(&file); err != nil {
				return err
			}

			// Write back atomically.
			if err := s.writeFile(&file); err != nil {
				return err
			}
			return nil
		}

		// Lock is held by someone else; check timeout.
		if !os.IsExist(err) {
			return fmt.Errorf("acquiring state lock %s: %w", lockPath, err)
		}
		if s.now().After(deadline) {
			return fmt.Errorf("state lock timeout: %s", lockPath)
		}

		// Check if the existing lock is stale (mtime older than staleLockAge).
		if fi, serr := os.Stat(lockPath); serr == nil && time.Since(fi.ModTime()) > staleLockAge {
			// Stale lock - remove and retry.
			_ = os.Remove(lockPath)
			continue
		}

		time.Sleep(lockPollInterval)
	}
}
