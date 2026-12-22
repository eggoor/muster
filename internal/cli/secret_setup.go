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
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/catalog"
	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/paths"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/setup"
	"github.com/eggoor/muster/internal/version"
)

func runSecret(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: muster secret <set|where|missing|export|import|wizard> ...")
		return exitUsage
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "set":
		return runSecretSet(rest, g, d, stdin, stdout, stderr)
	case "where":
		return runSecretWhere(rest, g, d, stdin, stdout, stderr)
	case "missing":
		return runSecretMissing(rest, g, d, stdin, stdout, stderr)
	case "export":
		return runSecretExport(rest, g, d, stdin, stdout, stderr)
	case "import":
		return runSecretImport(rest, g, d, stdin, stdout, stderr)
	case "wizard":
		return runSecretWizard(rest, g, d, stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown secret command: %s\n", sub)
		return exitUsage
	}
}

type wizardResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func runSecretWizard(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret wizard", &g)
	var freeOnly, noBrowser bool
	var only, tier string
	fs.BoolVar(&freeOnly, "free-only", false, "include only free providers")
	fs.BoolVar(&noBrowser, "no-browser", false, "do not open provider key pages")
	fs.StringVar(&only, "only", "", "include only these comma-separated provider IDs")
	fs.StringVar(&tier, "tier", "", "include only providers in this catalog tier")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster secret wizard [--free-only] [--tier TIER] [--no-browser] [--only IDS]")
		return exitUsage
	}
	if tier != "" && tier != "permanent" && tier != "renewable" && tier != "trial" {
		fmt.Fprintln(stderr, "invalid --tier: must be permanent, renewable, or trial")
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
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
	allowed := map[string]bool{}
	if strings.TrimSpace(only) != "" {
		for _, id := range strings.Split(only, ",") {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if _, exists := cat.Get(id); !exists {
				fmt.Fprintf(stderr, "unknown provider: %s\n", id)
				return exitUsage
			}
			allowed[id] = true
		}
	}
	disabledPath := filepath.Join(dirs.State, "secret-wizard-disabled.json")
	disabled, err := readWizardDisabled(disabledPath)
	if err != nil {
		fmt.Fprintf(stderr, "reading wizard exclusions: %v\n", err)
		return exitError
	}
	providers := append([]config.Provider(nil), cat.Providers...)
	sort.Slice(providers, func(i, j int) bool {
		a, b := providers[i], providers[j]
		if (a.Cost == "free") != (b.Cost == "free") {
			return a.Cost == "free"
		}
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		if a.Strength != b.Strength {
			return a.Strength > b.Strength
		}
		return a.ID < b.ID
	})
	reader := bufio.NewReader(stdin)
	var results []wizardResult
	for _, p := range providers {
		if p.Kind != "api" || p.API == nil || p.API.Secret == "" || disabled[p.ID] {
			continue
		}
		if len(allowed) > 0 && !allowed[p.ID] {
			continue
		}
		if freeOnly && p.Cost != "free" {
			continue
		}
		if tier != "" && providerTier(p) != tier {
			continue
		}
		if _, err := sec.Get(p.API.Secret); err == nil {
			continue
		}
		fmt.Fprintf(stderr, "\n%s — %s (%s/%s/order %d)\n", p.ID, p.Description, p.Cost, p.DataPolicy, p.Order)
		if p.API.KeysURL != "" {
			fmt.Fprintf(stderr, "key: %s\n", p.API.KeysURL)
		}
		choice := "p"
		if !noBrowser {
			fmt.Fprint(stderr, "[o]pen browser [p]aste key [s]kip [d]isable [q]uit: ")
		} else {
			fmt.Fprint(stderr, "[p]aste key [s]kip [d]isable [q]uit: ")
		}
		line, readErr := reader.ReadString('\n')
		if readErr != nil && len(line) == 0 {
			break
		}
		choice = strings.ToLower(strings.TrimSpace(line))
		if choice == "q" {
			results = append(results, wizardResult{ID: p.ID, Status: "quit"})
			break
		}
		if choice == "s" || choice == "" {
			results = append(results, wizardResult{ID: p.ID, Status: "skipped"})
			continue
		}
		if choice == "d" {
			disabled[p.ID] = true
			if err := writeWizardDisabled(disabledPath, disabled); err != nil {
				fmt.Fprintf(stderr, "saving wizard exclusion: %v\n", err)
				return exitError
			}
			results = append(results, wizardResult{ID: p.ID, Status: "disabled"})
			continue
		}
		if choice == "o" && !noBrowser {
			if p.API.KeysURL == "" {
				fmt.Fprintln(stderr, "no key URL is configured; paste the key when ready")
			} else if err := d.openURL(p.API.KeysURL); err != nil {
				fmt.Fprintf(stderr, "opening browser failed: %v\n", err)
			}
			fmt.Fprintln(stderr, "Paste the key, then press Enter:")
		} else if choice != "p" {
			fmt.Fprintln(stderr, "choose o, p, s, d, or q")
			continue
		}
		var value []byte
		if f, isFile := realStdin(stdin); isFile && isStdinTerminal(f) {
			value, err = secret.ReadHidden(f, stderr, "Secret: ")
		} else {
			value, err = reader.ReadBytes('\n')
			value = []byte(strings.TrimRight(string(value), "\r\n"))
		}
		if err != nil {
			fmt.Fprintln(stderr, "could not read secret")
			results = append(results, wizardResult{ID: p.ID, Status: "input-error"})
			continue
		}
		if len(value) == 0 {
			fmt.Fprintln(stderr, "empty key; skipped")
			results = append(results, wizardResult{ID: p.ID, Status: "skipped"})
			continue
		}
		secretValue := string(value)
		if err := sec.Set(p.API.Secret, value); err != nil {
			fmt.Fprintf(stderr, "storing secret %s failed\n", p.API.Secret)
			results = append(results, wizardResult{ID: p.ID, Status: "store-error"})
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		client := api.New(p.API.BaseURL, secretValue, d.httpClient, "muster/"+version.Version)
		_, verifyErr := client.Models(ctx)
		cancel()
		for i := range value {
			value[i] = 0
		}
		if verifyErr != nil {
			fmt.Fprintf(stderr, "%s: stored; verification failed (%s)\n", p.ID, shortVerifyError(verifyErr, secretValue))
			results = append(results, wizardResult{ID: p.ID, Status: "verification-failed"})
		} else {
			fmt.Fprintf(stderr, "%s: stored and verified\n", p.ID)
			results = append(results, wizardResult{ID: p.ID, Status: "verified"})
		}
	}
	if g.JSON {
		return writeJSON(stdout, stderr, results)
	}
	return exitOK
}

func providerTier(p config.Provider) string {
	if strings.TrimSpace(p.Tier) != "" {
		return strings.TrimSpace(p.Tier)
	}
	switch p.Order {
	case 200:
		return "permanent"
	case 300:
		return "renewable"
	case 400:
		return "trial"
	default:
		return ""
	}
}

func readWizardDisabled(path string) (map[string]bool, error) {
	out := map[string]bool{}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(b, &ids); err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func writeWizardDisabled(path string, disabled map[string]bool) error {
	ids := make([]string, 0, len(disabled))
	for id := range disabled {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	b, err := json.MarshalIndent(ids, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

func runSecretSet(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret set", &g)
	var noCheck bool
	fs.BoolVar(&noCheck, "no-check", false, "skip verifying the key against the provider's /models endpoint")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: muster secret set [--no-check] NAME")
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

	var verified, verifyMsg string
	if !noCheck {
		if p, ok := findAPIProviderForSecret(cat, name); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			client := api.New(p.API.BaseURL, string(value), d.httpClient, "muster/"+version.Version)
			_, verr := client.Models(ctx)
			cancel()
			if verr != nil {
				verified = "error"
				verifyMsg = fmt.Sprintf("verified: failed (%s)", shortVerifyError(verr, string(value)))
			} else {
				verified = "ok"
				verifyMsg = "verified: ok"
			}
		}
	}

	if g.JSON {
		res := struct {
			Name     string `json:"name"`
			Status   string `json:"status"`
			Where    string `json:"where"`
			Verified string `json:"verified,omitempty"`
		}{
			Name:     name,
			Status:   "set",
			Where:    where,
			Verified: verified,
		}
		return writeJSON(stdout, stderr, res)
	}
	if where != "" {
		fmt.Fprintf(stdout, "stored %s in %s\n", name, where)
	} else {
		fmt.Fprintf(stdout, "stored %s\n", name)
	}
	if verifyMsg != "" {
		fmt.Fprintln(stdout, verifyMsg)
	}
	return exitOK
}

func findAPIProviderForSecret(cat config.Catalog, secretName string) (config.Provider, bool) {
	for _, p := range cat.Providers {
		if p.API != nil && p.API.Secret == secretName && p.API.BaseURL != "" {
			return p, true
		}
	}
	return config.Provider{}, false
}

// shortVerifyError formats a verification error without exposing secret values
// or HTTP response bodies.
func shortVerifyError(err error, secretVal string) string {
	var he *api.HTTPError
	if errors.As(err, &he) {
		return fmt.Sprintf("HTTP %d", he.Status)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	msg := err.Error()
	if secretVal != "" {
		msg = strings.ReplaceAll(msg, secretVal, "<redacted>")
	}
	if i := strings.IndexAny(msg, "\r\n"); i >= 0 {
		msg = msg[:i]
	}
	return msg
}

type missingSecretItem struct {
	ID         string `json:"id"`
	Secret     string `json:"secret"`
	Cost       string `json:"cost"`
	DataPolicy string `json:"data_policy"`
	Order      int    `json:"order"`
	Strength   int    `json:"strength"`
	Env        string `json:"env,omitempty"`
	KeysURL    string `json:"keys_url,omitempty"`
}

func runSecretMissing(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret missing", &g)
	var cost string
	var maxOrder int
	fs.StringVar(&cost, "cost", "", "filter by cost (free or paid)")
	fs.IntVar(&maxOrder, "order", -1, "include only providers with order <= `N`")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster secret missing [--cost free|paid] [--order N]")
		return exitUsage
	}
	if cost != "" && cost != "free" && cost != "paid" {
		fmt.Fprintf(stderr, "invalid --cost %q: must be free or paid\n", cost)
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
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
	items := make([]missingSecretItem, 0)
	for _, p := range cat.Providers {
		if p.API == nil || p.API.Secret == "" {
			continue
		}
		if cost != "" && p.Cost != cost {
			continue
		}
		if maxOrder >= 0 && p.Order > maxOrder {
			continue
		}
		if _, err := sec.Get(p.API.Secret); err == nil {
			continue
		}
		items = append(items, missingSecretItem{
			ID:         p.ID,
			Secret:     p.API.Secret,
			Cost:       p.Cost,
			DataPolicy: p.DataPolicy,
			Order:      p.Order,
			Strength:   p.Strength,
			Env:        strings.TrimSpace(cat.Secrets[p.API.Secret].Env),
			KeysURL:    p.API.KeysURL,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		if a.Strength != b.Strength {
			return a.Strength > b.Strength
		}
		return a.ID < b.ID
	})
	if g.JSON {
		return writeJSON(stdout, stderr, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "no missing secrets")
		return exitOK
	}
	tw := newTable(stdout)
	for _, it := range items {
		envCol := ""
		if it.Env != "" {
			envCol = "env=" + it.Env
		}
		hint := it.KeysURL
		if hint == "" {
			hint = "muster secret set " + it.Secret
		}
		fmt.Fprintf(tw, "%s\tsecret=%s\tcost=%s\torder=%d\t%s\t%s\n",
			it.ID, it.Secret, it.Cost, it.Order, envCol, hint)
	}
	_ = tw.Flush()
	return exitOK
}

type secretImportItem struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Status string `json:"status"`
}

func runSecretImport(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret import", &g)
	var fromEnv, dryRun, overwrite bool
	var dotenvPath, filePath, passphraseFile string
	fs.BoolVar(&fromEnv, "from-env", false, "import matching secrets from environment variables")
	fs.StringVar(&dotenvPath, "dotenv", "", "import matching secrets from a .env file at `PATH`")
	fs.StringVar(&filePath, "file", "", "import secrets from an encrypted bundle at `PATH`")
	fs.BoolVar(&dryRun, "dry-run", false, "show what would be imported without storing secrets")
	fs.BoolVar(&overwrite, "overwrite", false, "replace existing secrets when importing a bundle")
	fs.StringVar(&passphraseFile, "passphrase-file", "", "read the bundle passphrase from `PATH` (- for stdin)")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, secretImportUsage)
		return exitUsage
	}
	sources := b2i(fromEnv) + b2i(dotenvPath != "") + b2i(filePath != "")
	if sources != 1 {
		fmt.Fprintln(stderr, secretImportUsage)
		return exitUsage
	}
	if (overwrite || passphraseFile != "") && filePath == "" {
		fmt.Fprintln(stderr, "--overwrite and --passphrase-file are only valid with --file")
		fmt.Fprintln(stderr, secretImportUsage)
		return exitUsage
	}
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if filePath != "" {
		return runSecretImportBundle(filePath, overwrite, dryRun, passphraseFile, g, d, dirs, stdin, stdout, stderr)
	}
	cat, ok := loadCatalog(dirs, stderr)
	if !ok {
		return exitError
	}

	var lookup func(string) string
	var sourcePrefix string
	if fromEnv {
		lookup = os.Getenv
		sourcePrefix = "env "
	} else {
		envMap, err := parseDotenvFile(dotenvPath)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitError
		}
		lookup = func(k string) string { return envMap[k] }
		sourcePrefix = "dotenv "
	}

	names := collectKnownSecretNames(cat)
	type matchedSecret struct {
		name   string
		source string
		value  string
	}
	var matched []matchedSecret
	for _, name := range names {
		envAlias := strings.TrimSpace(cat.Secrets[name].Env)
		if envAlias != "" {
			if val := lookup(envAlias); val != "" {
				matched = append(matched, matchedSecret{
					name:   name,
					source: sourcePrefix + envAlias,
					value:  val,
				})
				continue
			}
		}
		fallback := secretEnvName(name)
		if val := lookup(fallback); val != "" {
			matched = append(matched, matchedSecret{
				name:   name,
				source: sourcePrefix + fallback,
				value:  val,
			})
		}
	}

	status := "imported"
	if dryRun {
		status = "would-import"
	} else if len(matched) > 0 {
		sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)
		for _, m := range matched {
			if err := sec.Set(m.name, []byte(m.value)); err != nil {
				fmt.Fprintf(stderr, "storing secret %s: %v\n", m.name, err)
				return exitError
			}
		}
	}

	items := make([]secretImportItem, 0, len(matched))
	for _, m := range matched {
		items = append(items, secretImportItem{
			Name:   m.name,
			Source: m.source,
			Status: status,
		})
	}
	if g.JSON {
		return writeJSON(stdout, stderr, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "no matching secrets found")
		return exitOK
	}
	tw := newTable(stdout)
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", it.Name, it.Source, it.Status)
	}
	_ = tw.Flush()
	return exitOK
}

func collectKnownSecretNames(cat config.Catalog) []string {
	seen := make(map[string]bool, len(cat.Secrets))
	for name := range cat.Secrets {
		if strings.TrimSpace(name) != "" {
			seen[name] = true
		}
	}
	for _, p := range cat.Providers {
		if p.API != nil && strings.TrimSpace(p.API.Secret) != "" {
			seen[p.API.Secret] = true
		}
		for _, v := range p.Env {
			if name, ok := strings.CutPrefix(v, "secret:"); ok && name != "" {
				seen[name] = true
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func secretEnvName(name string) string {
	upper := strings.ToUpper(name)
	upper = strings.ReplaceAll(upper, ".", "_")
	upper = strings.ReplaceAll(upper, "-", "_")
	return "MUSTER_SECRET_" + upper
}

// parseDotenvFile reads KEY=VALUE pairs from a .env file. Parse errors never
// include line contents or values.
func parseDotenvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	for i, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			line = strings.TrimSpace(line[len("export"):])
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			return nil, fmt.Errorf("%s:%d: invalid line (expected KEY=VALUE)", path, i+1)
		}
		key := strings.TrimSpace(line[:eq])
		if key == "" {
			return nil, fmt.Errorf("%s:%d: empty variable name", path, i+1)
		}
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if val == "" {
			continue
		}
		out[key] = val
	}
	return out, nil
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
		if len(r.Added) == 0 {
			fmt.Fprintf(w, "added missing secret metadata to %s\n", r.Path)
		} else if len(r.Added) <= 10 {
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
