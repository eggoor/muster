package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/modelpick"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/state"
	"github.com/eggoor/muster/internal/version"
)

type listItem struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Capabilities []string `json:"capabilities"`
	Cost         string   `json:"cost"`
	DataPolicy   string   `json:"data_policy"`
	Strength     int      `json:"strength"`
	Order        int      `json:"order"`
	Availability string   `json:"availability"`
	DisabledTill string   `json:"disabled_till,omitempty"`
}

func runList(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("list", &g)
	var all bool
	fs.BoolVar(&all, "all", false, "show all providers (already the default)")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	_ = all
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster list [--all]")
		return exitUsage
	}
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	cat, ok := loadCatalog(dirs, stderr)
	if !ok {
		return exitError
	}
	store, err := openState(dirs, d)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	st := stateSnapshotOrEmpty(store)
	now := d.now().UTC()

	providers := append([]config.Provider(nil), cat.Providers...)
	sort.Slice(providers, func(i, j int) bool {
		a, b := providers[i], providers[j]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		if a.Strength != b.Strength {
			return a.Strength > b.Strength
		}
		return a.ID < b.ID
	})
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
	hasSecret := func(name string) bool { _, err := sec.Get(name); return err == nil }
	items := make([]listItem, 0, len(providers))
	for _, p := range providers {
		avail, disabledTill := providerAvailability(p, st, d.lookPath, now, hasSecret)
		items = append(items, listItem{
			ID:           p.ID,
			Kind:         p.Kind,
			Capabilities: nonNilSlice(append([]string(nil), p.Capabilities...)),
			Cost:         p.Cost,
			DataPolicy:   p.DataPolicy,
			Strength:     p.Strength,
			Order:        p.Order,
			Availability: avail,
			DisabledTill: disabledTill,
		})
	}

	if g.JSON {
		return writeJSON(stdout, stderr, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "no providers configured")
		return exitOK
	}
	tw := newTable(stdout)
	for _, it := range items {
		fmt.Fprintf(tw, "%s\tkind=%s\tcapabilities=%s\tcost=%s\tdata_policy=%s\tstrength=%d\torder=%d\tavailability=%s\n",
			it.ID, it.Kind, strings.Join(it.Capabilities, ","), it.Cost, it.DataPolicy, it.Strength, it.Order, it.Availability)
	}
	_ = tw.Flush()
	return exitOK
}

type checkItem struct {
	ID     string `json:"id"`
	Result string `json:"result"`
	Detail string `json:"detail"`
	// Tested is true when a deep check really ran the provider.
	Tested bool `json:"tested,omitempty"`
}

// checkLine is the human form of a check result. A passing provider gets a
// short status, with the details only when verbose; anything else keeps its
// verdict and details, since they say what to fix.
func checkLine(it checkItem, verbose bool) string {
	if it.Result != "ok" {
		return it.ID + "\t" + it.Result + "\t" + it.Detail
	}
	status := "set up, not tested (--deep tests it)"
	if it.Tested {
		status = "ready to serve"
	}
	if verbose {
		return it.ID + "\t" + status + "\t" + it.Detail
	}
	return it.ID + "\t" + status
}

func runCheck(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("check", &g)
	var all, deep, verbose bool
	fs.BoolVar(&all, "all", false, "show all providers, including missing-secret lines")
	fs.BoolVar(&deep, "deep", false, "test providers: a one-line chat, or a tiny job for agents you name")
	fs.BoolVar(&verbose, "verbose", false, "show what was checked for providers that pass")
	fs.BoolVar(&verbose, "v", false, "short for --verbose")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	ids := fs.Args()
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	cat, ok := loadCatalog(dirs, stderr)
	if !ok {
		return exitError
	}
	store, err := openState(dirs, d)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	now := d.now().UTC()

	var providers []config.Provider
	if len(ids) == 0 {
		providers = append(providers, cat.Providers...)
	} else {
		for _, id := range ids {
			p, found := cat.Get(id)
			if !found {
				fmt.Fprintf(stderr, "unknown provider: %s\n", id)
				return exitError
			}
			providers = append(providers, p)
		}
	}

	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
	items := make([]checkItem, 0, len(providers))
	anyFail := false
	for _, p := range providers {
		item := checkProvider(context.Background(), d, sec, store, p, deep, len(ids) > 0 && contains(ids, p.ID), now)
		items = append(items, item)
		// A provider whose key was never stored is unconfigured, not broken:
		// it fails the check only when named explicitly.
		if item.Result == "missing-secret" && len(ids) == 0 {
			continue
		}
		if item.Result != "ok" {
			anyFail = true
		}
	}

	if g.JSON {
		if code := writeJSON(stdout, stderr, items); code != exitOK {
			return code
		}
		if anyFail {
			return exitError
		}
		return exitOK
	}
	collapseMissing := len(ids) == 0 && !all
	missingCount := 0
	tw := newTable(stdout)
	for _, it := range items {
		if collapseMissing && it.Result == "missing-secret" {
			missingCount++
			continue
		}
		fmt.Fprintln(tw, checkLine(it, verbose))
	}
	_ = tw.Flush()
	if missingCount > 0 {
		fmt.Fprintf(stdout, "%d missing-secret provider(s) (run \"muster secret missing\" or \"muster check --all\")\n", missingCount)
	}
	if anyFail {
		return exitError
	}
	return exitOK
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

func checkProvider(ctx context.Context, d deps, sec secret.Store, store *state.Store, p config.Provider, deep bool, explicitlyNamed bool, now time.Time) checkItem {
	switch p.Kind {
	case "agent":
		return checkAgentProvider(ctx, d, sec, store, p, deep, explicitlyNamed, now)
	case "api":
		return checkAPIProvider(ctx, d, sec, store, p, deep, now)
	default:
		return checkItem{ID: p.ID, Result: "error", Detail: "unknown provider kind"}
	}
}

func checkAgentProvider(ctx context.Context, d deps, sec secret.Store, store *state.Store, p config.Provider, deep bool, explicitlyNamed bool, now time.Time) checkItem {
	hasPrompt := false
	for _, arg := range p.Command {
		if strings.Contains(arg, "{prompt}") || strings.Contains(arg, "{prompt_file}") {
			hasPrompt = true
			break
		}
	}
	if !hasPrompt && p.Stdin != "prompt" {
		return checkItem{ID: p.ID, Result: "error", Detail: "command has no {prompt} or {prompt_file} and no \"stdin\": \"prompt\"; the brief would never reach the agent"}
	}
	// requires on PATH; say which file was found, so a wrong one is visible
	var detailParts []string
	for _, exe := range p.Requires {
		path, err := d.lookPath(exe)
		if err != nil {
			return checkItem{ID: p.ID, Result: "missing", Detail: exe + " not found on PATH"}
		}
		detailParts = append(detailParts, exe+" found at "+path)
	}
	if len(detailParts) == 0 {
		detailParts = append(detailParts, "no programs required")
	}
	// version_command
	if len(p.VersionCommand) > 0 {
		vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		out, err := d.runCmd(vctx, p.VersionCommand, "")
		cancel()
		ver := strings.TrimSpace(string(out))
		if err != nil {
			if ver == "" {
				ver = err.Error()
			}
			return checkItem{ID: p.ID, Result: "error", Detail: "version_command: " + ver}
		}
		if ver == "" {
			ver = "(no output)"
		}
		// keep first line only
		if i := strings.IndexAny(ver, "\r\n"); i >= 0 {
			ver = ver[:i]
		}
		detailParts = append(detailParts, "version: "+ver)
	}

	if deep && explicitlyNamed {
		// run agent with tiny brief in temp workdir
		tmp, err := os.MkdirTemp("", "muster-check-*")
		if err != nil {
			return checkItem{ID: p.ID, Result: "error", Detail: "temp dir: " + err.Error()}
		}
		defer os.RemoveAll(tmp)
		briefPath := filepath.Join(tmp, "brief.md")
		if err := os.WriteFile(briefPath, []byte(checkPrompt+"\n"), 0o600); err != nil {
			return checkItem{ID: p.ID, Result: "error", Detail: "write brief: " + err.Error()}
		}
		logPath := filepath.Join(tmp, "output.log")
		res, runErr := d.runAgent(ctx, p, tmp, briefPath, logPath, sec, nil)
		outcome := res.Outcome
		if runErr != nil && outcome.Kind == limits.KindOK {
			outcome = limits.Outcome{Kind: limits.KindOther, Reason: runErr.Error()}
		}
		// update state on limit/login
		recordOutcome(store, p.ID, outcome, d, now)
		if runErr != nil {
			return checkItem{ID: p.ID, Result: "error", Detail: "deep run: " + runErr.Error()}
		}
		jobDone := fmt.Sprintf("test job (%q) finished in %s, exit 0", checkPrompt, roundDuration(res.Duration))
		switch outcome.Kind {
		case limits.KindOK:
			detailParts = append(detailParts, jobDone)
		case limits.KindLimit:
			return checkItem{ID: p.ID, Result: "limited", Detail: outcome.Reason}
		case limits.KindLogin:
			return checkItem{ID: p.ID, Result: "login", Detail: outcome.Reason}
		default:
			if res.ExitCode != 0 {
				return checkItem{ID: p.ID, Result: "error", Detail: fmt.Sprintf("test job exited %d", res.ExitCode)}
			}
			detailParts = append(detailParts, jobDone)
		}
	}

	return checkItem{ID: p.ID, Result: "ok", Detail: strings.Join(detailParts, "; "), Tested: deep && explicitlyNamed}
}

func checkAPIProvider(ctx context.Context, d deps, sec secret.Store, store *state.Store, p config.Provider, deep bool, now time.Time) checkItem {
	if p.API == nil {
		return checkItem{ID: p.ID, Result: "error", Detail: "missing api config"}
	}
	// secret present
	key := ""
	if p.API.Secret != "" {
		v, err := sec.Get(p.API.Secret)
		if err != nil {
			detail := fmt.Sprintf("secret %q not set; run: muster secret set %s", p.API.Secret, p.API.Secret)
			if p.API.KeysURL != "" {
				detail += " (" + p.API.KeysURL + ")"
			}
			return checkItem{ID: p.ID, Result: "missing-secret", Detail: detail}
		}
		key = v
		// show where, never value
		where, err := sec.Where(p.API.Secret)
		if err == nil {
			_ = where // detail below
		}
	}
	client := api.New(p.API.BaseURL, key, d.httpClient, "muster/"+version.Version)
	models, err := client.Models(ctx)
	if err != nil {
		if he, ok := err.(*api.HTTPError); ok {
			outcome := limits.FromHTTP(he.Status, he.Header, he.Body, limits.Patterns{Limit: p.LimitPatterns, Login: p.LoginPatterns}, now)
			recordOutcome(store, p.ID, outcome, d, now)
			if outcome.Kind == limits.KindLimit {
				return checkItem{ID: p.ID, Result: "limited", Detail: outcome.Reason}
			}
			if outcome.Kind == limits.KindLogin {
				return checkItem{ID: p.ID, Result: "login", Detail: outcome.Reason}
			}
		}
		return checkItem{ID: p.ID, Result: "error", Detail: err.Error()}
	}
	detail := "no key needed"
	if p.API.Secret != "" {
		detail = "key found"
		if where, _ := sec.Where(p.API.Secret); where != "" {
			detail = "key in " + where
		}
	}
	model := p.API.Model
	if p.API.Model == config.AutoModel {
		picked, ok := modelpick.Pick(models)
		if !ok {
			return checkItem{ID: p.ID, Result: "error", Detail: fmt.Sprintf("%s; auto found no chat model among %d models", detail, len(models))}
		}
		model = picked
		if store != nil {
			_ = store.Update(func(f *state.File) error {
				f.SetModel(p.ID, model, now)
				return nil
			})
		}
		detail += fmt.Sprintf("; model auto: %s, picked from %d listed models", picked, len(models))
	} else {
		found := false
		for _, m := range models {
			if modelIDMatches(p.API.Model, m) {
				found = true
				break
			}
		}
		if !found {
			return checkItem{ID: p.ID, Result: "error", Detail: fmt.Sprintf("%s; %s is not among the %d listed models", detail, p.API.Model, len(models))}
		}
		detail += "; " + p.API.Model + " is in the model list"
	}

	if deep {
		temp := p.API.Temperature
		started := time.Now()
		resp, err := client.Chat(ctx, api.Request{
			Model:       model,
			System:      p.API.System,
			Prompt:      checkPrompt,
			MaxTokens:   16,
			Temperature: temp,
		})
		if err != nil {
			if he, ok := err.(*api.HTTPError); ok {
				outcome := limits.FromHTTP(he.Status, he.Header, he.Body, limits.Patterns{Limit: p.LimitPatterns, Login: p.LoginPatterns}, now)
				recordOutcome(store, p.ID, outcome, d, now)
				if outcome.Kind == limits.KindLimit {
					return checkItem{ID: p.ID, Result: "limited", Detail: outcome.Reason}
				}
				if outcome.Kind == limits.KindLogin {
					return checkItem{ID: p.ID, Result: "login", Detail: outcome.Reason}
				}
			}
			return checkItem{ID: p.ID, Result: "error", Detail: "test chat: " + err.Error()}
		}
		detail += fmt.Sprintf("; test chat (%q) answered in %s: %s", checkPrompt, roundDuration(time.Since(started)), quoteReply(resp.Text))
	}
	return checkItem{ID: p.ID, Result: "ok", Detail: detail, Tested: deep}
}

func recordOutcome(store *state.Store, id string, outcome limits.Outcome, d deps, now time.Time) {
	if store == nil {
		return
	}
	at := d.now().UTC()
	if at.IsZero() {
		at = now
	}
	_ = store.Update(func(f *state.File) error {
		// Check command is a probe, not a counted run in the same way? But spec says "Updates state on limit/login outcomes."
		// We'll record only limit/login disable; don't inflate runs.
		switch outcome.Kind {
		case limits.KindLimit:
			f.Disable(id, outcome.DisableUntil(at), outcome.Reason)
		case limits.KindLogin:
			f.Disable(id, at.Add(24*time.Hour), "login required")
		}
		return nil
	})
}

func modelIDMatches(configured, reported string) bool {
	if configured == reported {
		return true
	}
	return strings.TrimPrefix(configured, "models/") == strings.TrimPrefix(reported, "models/")
}

// checkPrompt is what a deep check asks an agent or API provider.
const checkPrompt = "Reply with OK."

func roundDuration(d time.Duration) string {
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(100 * time.Millisecond).String()
}

// quoteReply shows the start of a test reply on one line.
func quoteReply(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "(empty reply)"
	}
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return strconv.Quote(s)
}
