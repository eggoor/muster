package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/eggoor/muster/internal/catalog"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/paths"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/setup"
)

func runSecret(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: muster secret <set|where> ...")
		return exitUsage
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "set":
		return runSecretSet(rest, g, d, stdin, stdout, stderr)
	case "where":
		return runSecretWhere(rest, g, d, stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown secret command: %s\n", sub)
		return exitUsage
	}
}

func runSecretSet(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret set", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: muster secret set NAME")
		return exitUsage
	}
	name := fs.Arg(0)
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	cat := loadCatalogOptional(dirs)
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)

	var value []byte
	if f, ok := realStdin(stdin); ok && isStdinTerminal(f) {
		v, err := secret.ReadHidden(f, stderr, "Secret: ")
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitError
		}
		value = v
	} else {
		b, err := io.ReadAll(stdin)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitError
		}
		value = []byte(strings.TrimRight(string(b), "\r\n"))
	}
	if len(value) == 0 {
		fmt.Fprintln(stderr, "secret value is empty")
		return exitError
	}
	if err := sec.Set(name, value); err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	where, _ := sec.Where(name)
	if g.JSON {
		return writeJSON(stdout, stderr, map[string]string{"name": name, "status": "set", "where": where})
	}
	if where != "" {
		fmt.Fprintf(stdout, "stored %s in %s\n", name, where)
	} else {
		fmt.Fprintf(stdout, "stored %s\n", name)
	}
	return exitOK
}

func runSecretWhere(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret where", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: muster secret where NAME")
		return exitUsage
	}
	name := fs.Arg(0)
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	cat := loadCatalogOptional(dirs)
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
	where, err := sec.Where(name)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if g.JSON {
		return writeJSON(stdout, stderr, map[string]string{"name": name, "where": where})
	}
	fmt.Fprintln(stdout, where)
	return exitOK
}

func loadCatalogOptional(dirs paths.Dirs) config.Catalog {
	cat, _, err := config.Load(dirs)
	if err != nil {
		return config.Catalog{Secrets: map[string]config.SecretSpec{}}
	}
	if cat.Secrets == nil {
		cat.Secrets = map[string]config.SecretSpec{}
	}
	return cat
}

func runSetup(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("setup", &g)
	var dryRun bool
	var yesAll bool
	var only string
	var none bool
	fs.BoolVar(&dryRun, "dry-run", false, "only show what setup would do")
	fs.BoolVar(&yesAll, "yes-all", false, "answer yes to install prompts")
	fs.StringVar(&only, "only", "", "consider only these agent CLI `IDS`, comma-separated")
	fs.BoolVar(&none, "none", false, "install nothing")
	var merge, overwrite, skipConfig bool
	fs.BoolVar(&merge, "merge", false, "merge the built-in catalog into an existing config without asking")
	fs.BoolVar(&overwrite, "overwrite", false, "replace an existing config with the built-in catalog without asking (keeps a backup)")
	fs.BoolVar(&skipConfig, "skip-config", false, "leave an existing config as it is without asking")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster setup [--dry-run] [--merge | --overwrite | --skip-config] [--yes-all | --only a,b | --none]")
		return exitUsage
	}
	if yesAll && none {
		fmt.Fprintln(stderr, "setup: --yes-all and --none are mutually exclusive")
		return exitUsage
	}
	if b2i(merge)+b2i(overwrite)+b2i(skipConfig) > 1 {
		fmt.Fprintln(stderr, "setup: --merge, --overwrite and --skip-config are mutually exclusive")
		return exitUsage
	}
	configMode := configModeAsk
	switch {
	case merge:
		configMode = configModeMerge
	case overwrite:
		configMode = configModeOverwrite
	case skipConfig:
		configMode = configModeSkip
	}
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	// Setup rewrites the user providers.json, so it stops before doing anything
	// when a config file cannot be read: saving would drop what it could not parse.
	if _, _, err := config.Load(dirs); err != nil {
		fmt.Fprintf(stderr, "setup: %v\nFix the file, or move it aside to start from the built-in catalog, then run muster setup again.\n", err)
		return exitError
	}

	// Write, merge or overwrite the user providers.json first.
	msgOut := stdout // human output; stderr with --json so stdout stays JSON
	if g.JSON {
		msgOut = stderr
	}
	userPath := filepath.Join(dirs.UserConfig, "providers.json")
	cfg, err := setupConfig(userPath, configMode, dryRun, d.now().UTC(), stdin, msgOut)
	if err != nil {
		fmt.Fprintf(stderr, "setup: %v\n", err)
		return exitError
	}
	printSetupConfig(msgOut, cfg)
	env := setup.Env{
		GOOS:     runtime.GOOS,
		GOARCH:   runtime.GOARCH,
		LookPath: d.lookPath,
		Run: func(ctx context.Context, argv []string, interactive bool) ([]byte, error) {
			if interactive {
				err := d.runInteractive(ctx, argv, "", stdin, msgOut, stderr)
				return nil, err
			}
			return d.runCmd(ctx, argv, "")
		},
		In:  stdin,
		Out: msgOut,
		Now: d.now,
	}

	report := setup.Detect(context.Background(), env)
	printSetupReport(msgOut, report)

	sel := setup.Selection{All: false, None: none}
	if only != "" {
		sel.Only = splitCSV(only)
	} else if !none {
		// default: consider all missing
		sel.All = true
	}
	steps := setup.Plan(report, env, sel)

	ask := func(step setup.Step) bool {
		if yesAll {
			return true
		}
		if none {
			return false
		}
		ok, err := askYesNo(stdin, msgOut, fmt.Sprintf("Install %s? [y/N] ", step.CLI))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return false
		}
		return ok
	}

	results := setup.Execute(context.Background(), env, steps, ask, dryRun)

	// Offer login for CLIs installed during this run.
	if !dryRun {
		installedNow := map[string]bool{}
		for _, r := range results {
			if r.Ran && r.Err == "" && r.Installed && !r.Broken {
				installedNow[r.Step.CLI] = true
			}
		}
		for _, r := range results {
			if !installedNow[r.Step.CLI] {
				continue
			}
			c, ok := catalog.Get(r.Step.CLI)
			if !ok || len(c.LoginArgs) == 0 {
				continue
			}
			// Ask to run login only for CLIs installed during this run.
			prompt := fmt.Sprintf("Run %s? [y/N] ", strings.Join(c.LoginArgs, " "))
			yes, err := askYesNo(stdin, msgOut, prompt)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return exitError
			}
			if !yes {
				continue
			}
			err = d.runInteractive(context.Background(), c.LoginArgs, "", stdin, msgOut, stderr)
			if err != nil {
				fmt.Fprintf(stderr, "login %s: %v\n", c.ID, err)
			}
			// Avoid prompting twice for the same CLI if multiple results exist.
			installedNow[r.Step.CLI] = false
		}

		// Check the agent providers setup added, now that installs are done.
		if !g.JSON {
			if err := checkAddedAgents(d, dirs, cfg.Added, msgOut); err != nil {
				fmt.Fprintln(stderr, err)
				return exitError
			}
		}
		if err := setup.RecordInstalled(dirs.State, results); err != nil {
			fmt.Fprintln(stderr, err)
			return exitError
		}
	} else {
		// dry run: just show plan (Execute already printed)
		_ = results
	}

	if g.JSON {
		// Summarize
		type setupJSON struct {
			Detected []setup.CLIStatus `json:"detected"`
			Planned  int               `json:"planned_steps"`
			DryRun   bool              `json:"dry_run"`
			Config   setupConfigResult `json:"config"`
		}
		return writeJSON(stdout, stderr, setupJSON{Detected: report.CLIs, Planned: len(steps), DryRun: dryRun, Config: cfg})
	}
	return exitOK
}

func printSetupReport(w io.Writer, report setup.Report) {
	// The requires lines sit between the CLI rows, so the column widths are
	// computed here rather than with a tabwriter, which restarts alignment
	// after every line without tabs.
	idW, versionW := 0, 0
	for _, st := range report.CLIs {
		idW = max(idW, len(st.ID))
		if st.Installed && st.RunErr == "" {
			versionW = max(versionW, len(st.Version))
		}
	}
	fmt.Fprintln(w, "Detected CLIs:")
	for _, st := range report.CLIs {
		if st.Installed && st.RunErr != "" {
			fmt.Fprintf(w, "  %-*s  %-9s  %s\n", idW, st.ID, "installed", st.Path)
			fmt.Fprintf(w, "    does not run: %s\n", st.RunErr)
		} else if st.Installed {
			fmt.Fprintf(w, "  %-*s  %-9s  %-*s  %s\n", idW, st.ID, "installed", versionW, st.Version, st.Path)
		} else {
			fmt.Fprintf(w, "  %-*s  missing\n", idW, st.ID)
		}
		for _, req := range st.Requires {
			status := "ok"
			if !req.Met {
				status = "missing"
			}
			fmt.Fprintf(w, "    requires %s >= %s: %s (have %s)\n", req.Executable, req.MinVersion, status, req.HaveVersion)
		}
	}
	fmt.Fprintln(w, "Package managers:")
	tw := newTable(w)
	for _, name := range []string{"npm", "brew", "winget", "scoop"} {
		if name == "npm" && report.Managers[name] && report.NPMGlobalReadOnly {
			fmt.Fprintf(tw, "  %s\tfound, but %s is not writable\n", name, report.NPMGlobalDir)
		} else if report.Managers[name] {
			fmt.Fprintf(tw, "  %s\tfound\n", name)
		} else {
			fmt.Fprintf(tw, "  %s\tmissing\n", name)
		}
	}
	_ = tw.Flush()
}

func printSetupConfig(w io.Writer, r setupConfigResult) {
	catalogDesc := func(n int) string {
		agents := len(catalog.All())
		return fmt.Sprintf("the built-in catalog (%d agent CLIs, %d API providers)", agents, n-agents)
	}
	switch r.Action {
	case "created":
		fmt.Fprintf(w, "wrote %s: %s\n", r.Path, catalogDesc(len(r.Added)))
	case "overwritten":
		fmt.Fprintf(w, "saved the old config as %s\nwrote %s: %s\n", r.Backup, r.Path, catalogDesc(len(r.Added)))
	case "merged":
		if len(r.Added) <= 10 {
			fmt.Fprintf(w, "added %s to %s: %s\n", builtinCount(len(r.Added)), r.Path, strings.Join(r.Added, ", "))
		} else {
			fmt.Fprintf(w, "added %s to %s\n", builtinCount(len(r.Added)), r.Path)
		}
	case "unchanged":
		fmt.Fprintf(w, "%s already has every built-in provider; nothing added\n", r.Path)
	case "would-create":
		fmt.Fprintf(w, "would write %s: %s\n", r.Path, catalogDesc(len(r.Added)))
	case "would-ask":
		fmt.Fprintf(w, "%s exists: setup would ask whether to merge the %s it lacks, overwrite it or skip it\n", r.Path, builtinCount(len(r.Added)))
	case "skipped":
		fmt.Fprintf(w, "left %s as it is\n", r.Path)
	}
}

// checkAddedAgents runs a non-deep check on the agent providers among ids and
// prints one line each.
func checkAddedAgents(d deps, dirs paths.Dirs, ids []string, w io.Writer) error {
	if len(ids) == 0 {
		return nil
	}
	cat, _, err := config.Load(dirs)
	if err != nil {
		return err
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var agents []config.Provider
	for _, p := range cat.Providers {
		if want[p.ID] && p.Kind == "agent" {
			agents = append(agents, p)
		}
	}
	if len(agents) == 0 {
		return nil
	}
	store, err := openState(dirs, d)
	if err != nil {
		return err
	}
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
	now := d.now().UTC()
	tw := newTable(w)
	for _, p := range agents {
		item := checkProvider(context.Background(), d, sec, store, p, false, false, now)
		fmt.Fprintln(tw, checkLine(item, false))
	}
	return tw.Flush()
}

// b2i returns 1 for true and 0 for false, for counting set flags.
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
