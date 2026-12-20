package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/eggoor/muster/internal/catalog"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/dispatch"
	"github.com/eggoor/muster/internal/paths"
	"github.com/eggoor/muster/internal/state"
	"github.com/eggoor/muster/internal/version"
)

func runHelp(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("help", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: muster help [command]")
		return exitUsage
	}
	if fs.NArg() == 1 {
		name := fs.Arg(0)
		cmd, ok := commandMap()[name]
		if !ok {
			fmt.Fprintf(stderr, "unknown command: %s\n", name)
			return exitUsage
		}
		printCommandHelp(stdout, cmd)
		return exitOK
	}
	printUsage(stdout)
	return exitOK
}

func runVersion(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("version", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster version")
		return exitUsage
	}
	if g.JSON {
		return writeJSON(stdout, stderr, map[string]string{"version": version.Version})
	}
	fmt.Fprintln(stdout, version.Version)
	return exitOK
}

func runPaths(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("paths", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster paths")
		return exitUsage
	}
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if g.JSON {
		return writeJSON(stdout, stderr, map[string]string{
			"host_config": dirs.HostConfig,
			"user_config": dirs.UserConfig,
			"state":       dirs.State,
		})
	}
	fmt.Fprintf(stdout, "host_config: %s\n", dirs.HostConfig)
	fmt.Fprintf(stdout, "user_config: %s\n", dirs.UserConfig)
	fmt.Fprintf(stdout, "state: %s\n", dirs.State)
	return exitOK
}

// builtinCatalog is the catalog setup writes: the agent templates of
// catalog.All() followed by the API providers of config.Example().
func builtinCatalog() (config.File, error) {
	f := config.File{Schema: 1}
	for _, c := range catalog.All() {
		p, err := copyProvider(c.Template)
		if err != nil {
			return config.File{}, fmt.Errorf("copying template %s: %w", c.ID, err)
		}
		f.Providers = append(f.Providers, p)
	}
	ex := config.Example()
	for _, p := range ex.Providers {
		cp, err := copyProvider(p)
		if err != nil {
			return config.File{}, fmt.Errorf("copying example provider %s: %w", p.ID, err)
		}
		f.Providers = append(f.Providers, cp)
	}
	return f, nil
}

func copyProvider(p config.Provider) (config.Provider, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return config.Provider{}, err
	}
	var out config.Provider
	if err := json.Unmarshal(b, &out); err != nil {
		return config.Provider{}, err
	}
	return out, nil
}

func writeJSON(w io.Writer, stderr io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	return exitOK
}

func loadCatalog(dirs paths.Dirs, stderr io.Writer) (config.Catalog, bool) {
	cat, problems, err := config.Load(dirs)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return config.Catalog{}, false
	}
	ok := true
	for _, p := range problems {
		if p.Severity == "warning" {
			fmt.Fprintf(stderr, "warning: %s\n", p.Message)
		}
	}
	for _, p := range problems {
		if p.Severity == "error" {
			fmt.Fprintf(stderr, "error: %s: %s\n", p.Path, p.Message)
			ok = false
		}
	}
	if !ok {
		return config.Catalog{}, false
	}
	return cat, true
}

func openState(dirs paths.Dirs, d deps) (*state.Store, error) {
	now := d.now
	if now == nil {
		now = time.Now
	}
	return state.Open(dirs.State, now)
}

func providerAvailability(p config.Provider, st state.File, lookPath func(string) (string, error), now time.Time, hasSecret func(string) bool) (string, string) {
	ps := st.Providers[p.ID]
	if !state.Available(ps, now) {
		until := ""
		if ps.DisabledTill != nil {
			until = ps.DisabledTill.UTC().Format(time.RFC3339)
		}
		reason := ps.Reason
		return fmt.Sprintf("disabled until %s: %s", until, reason), until
	}
	if p.Kind == "agent" {
		for _, exe := range p.Requires {
			if _, err := lookPath(exe); err != nil {
				return "missing " + exe, ""
			}
		}
	}
	if p.Kind == "api" && p.API != nil && p.API.Secret != "" && hasSecret != nil && !hasSecret(p.API.Secret) {
		return "missing secret " + p.API.Secret, ""
	}
	return "available", ""
}

func parseDurationFlag(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("invalid duration %q: must not be negative", s)
	}
	return d, nil
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func tailLines(path string, n int) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return nil, nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

func readJobJSON(path string) (jobMeta, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return jobMeta{}, err
	}
	var j jobMeta
	if err := json.Unmarshal(b, &j); err != nil {
		return jobMeta{}, err
	}
	return j, nil
}

func writeJobJSON(path string, j jobMeta) error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func isStdinTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func askYesNo(stdin io.Reader, stdout io.Writer, prompt string) (bool, error) {
	fmt.Fprint(stdout, prompt)
	r := bufio.NewReader(stdin)
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	if errors.Is(err, io.EOF) && !strings.HasSuffix(line, "\n") {
		fmt.Fprintln(stdout)
	}
	line = strings.TrimSpace(strings.ToLower(line))
	return line == "y" || line == "yes", nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func ensureJobDir(stateDir, id string) string {
	return filepath.Join(stateDir, "jobs", id)
}

func loadJobMeta(jobDir string) (jobMeta, error) {
	return readJobJSON(filepath.Join(jobDir, "job.json"))
}

func saveJobMeta(jobDir string, meta jobMeta) error {
	return writeJobJSON(filepath.Join(jobDir, "job.json"), meta)
}

func jobWorkspaceDir(jobDir string) string {
	return filepath.Join(jobDir, "work")
}

func relativeJobStatus(meta jobMeta) string {
	return meta.Status
}

func providerByID(cat config.Catalog, id string) (config.Provider, bool) {
	return cat.Get(id)
}

func sortedProviderIDs(cat config.Catalog) []string {
	out := make([]string, 0, len(cat.Providers))
	for _, p := range cat.Providers {
		out = append(out, p.ID)
	}
	sort.Strings(out)
	return out
}

// selectedProviders resolves provider IDs or auto selection.
func selectedProviders(cat config.Catalog, st state.File, req dispatch.Request, lookPath func(string) (string, error), now time.Time) ([]config.Provider, []dispatch.Skip, error) {
	// no special error; selection just filters
	cands, skips := dispatch.Select(cat, st, req, lookPath, now)
	return cands, skips, nil
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	return d.Round(time.Millisecond).String()
}

func stateSnapshotOrEmpty(store *state.Store) state.File {
	if store == nil {
		return state.File{Schema: 1, Providers: map[string]state.ProviderState{}}
	}
	snap, err := store.Snapshot()
	if err != nil {
		return state.File{Schema: 1, Providers: map[string]state.ProviderState{}}
	}
	return snap
}

func realStdin(r io.Reader) (*os.File, bool) {
	f, ok := r.(*os.File)
	return f, ok
}

func contextWithTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return context.WithCancel(ctx)
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
