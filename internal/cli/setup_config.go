package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/eggoor/muster/internal/config"
)

// How setup treats an existing user providers.json.
const (
	configModeAsk       = ""
	configModeMerge     = "merge"
	configModeOverwrite = "overwrite"
	configModeSkip      = "skip"
)

// setupConfigResult reports what setup did to the user providers.json.
type setupConfigResult struct {
	Path string `json:"path"`
	// Action is created, merged, unchanged, overwritten or skipped; with
	// --dry-run, would-create, would-ask or skipped.
	Action string   `json:"action"`
	Backup string   `json:"backup,omitempty"`
	Added  []string `json:"added,omitempty"`
}

// setupConfig writes the built-in catalog to path. When path exists it merges
// (adds the built-in providers whose id the file lacks, leaving everything
// else byte-for-byte as parsed) or overwrites it after renaming the old file
// to a timestamped backup, or skips it and leaves the file as it is. mode
// configModeAsk asks on prompt/stdin; an empty answer merges.
func setupConfig(path, mode string, dryRun bool, now time.Time, stdin io.Reader, prompt io.Writer) (setupConfigResult, error) {
	builtin, err := builtinCatalog()
	if err != nil {
		return setupConfigResult{}, err
	}
	// builtinCatalog() in commands.go does not copy Example().Secrets; fill it
	// here so both creation and merge include built-in secret metadata.
	if len(builtin.Secrets) == 0 {
		if exSecrets := config.Example().Secrets; len(exSecrets) > 0 {
			builtin.Secrets = make(map[string]config.SecretSpec, len(exSecrets))
			for k, v := range exSecrets {
				builtin.Secrets[k] = v
			}
		}
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		res := setupConfigResult{Path: path, Action: "created", Added: providerIDs(builtin.Providers)}
		if dryRun {
			res.Action = "would-create"
			return res, nil
		}
		return res, config.Save(path, builtin)
	}
	if err != nil {
		return setupConfigResult{}, fmt.Errorf("reading config %s: %w", path, err)
	}
	if mode == configModeSkip {
		return setupConfigResult{Path: path, Action: "skipped"}, nil
	}
	merged, added, err := mergeProviders(raw, builtin.Providers)
	if err != nil {
		return setupConfigResult{}, fmt.Errorf("reading config %s: %w", path, err)
	}
	merged, addedSecrets, err := mergeSecrets(merged, builtin.Secrets)
	if err != nil {
		return setupConfigResult{}, fmt.Errorf("reading config %s: %w", path, err)
	}
	if dryRun {
		return setupConfigResult{Path: path, Action: "would-ask", Added: added}, nil
	}
	backup := path + ".bak-" + now.Format("20060102-150405")
	if mode == configModeAsk {
		mode, err = askConfigMode(stdin, prompt, path, backup, len(added))
		if err != nil {
			return setupConfigResult{}, err
		}
	}
	if mode == configModeSkip {
		return setupConfigResult{Path: path, Action: "skipped"}, nil
	}
	if mode == configModeOverwrite {
		if _, err := os.Lstat(backup); err == nil {
			return setupConfigResult{}, fmt.Errorf("backup %s already exists", backup)
		}
		if err := os.Rename(path, backup); err != nil {
			return setupConfigResult{}, fmt.Errorf("saving backup: %w", err)
		}
		if err := config.Save(path, builtin); err != nil {
			_ = os.Rename(backup, path)
			return setupConfigResult{}, err
		}
		return setupConfigResult{Path: path, Action: "overwritten", Backup: backup, Added: providerIDs(builtin.Providers)}, nil
	}
	if len(added) == 0 && len(addedSecrets) == 0 {
		return setupConfigResult{Path: path, Action: "unchanged"}, nil
	}
	if err := config.SaveBytes(path, merged); err != nil {
		return setupConfigResult{}, err
	}
	return setupConfigResult{Path: path, Action: "merged", Added: added}, nil
}

func askConfigMode(stdin io.Reader, w io.Writer, path, backup string, missing int) (string, error) {
	fmt.Fprintf(w, "%s already exists.\n", path)
	fmt.Fprintf(w, "  m  merge: add the %s it lacks and keep the rest as it is\n", builtinCount(missing))
	fmt.Fprintf(w, "  o  overwrite: replace it with the built-in catalog, keeping the old file as %s\n", backup)
	fmt.Fprintln(w, "  s  skip: leave it as it is")
	fmt.Fprint(w, "Merge, overwrite or skip? [M/o/s] ")
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if !strings.HasSuffix(line, "\n") {
		fmt.Fprintln(w)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "o", "overwrite":
		return configModeOverwrite, nil
	case "s", "skip":
		return configModeSkip, nil
	case "", "m", "merge":
		return configModeMerge, nil
	default:
		fmt.Fprintln(w, "Not m, o or s; merging, which changes nothing you have.")
		return configModeMerge, nil
	}
}

// mergeProviders appends the providers whose id raw lacks to raw's providers
// array. Entries already in raw, including {"id": ..., "remove": true}, and
// every other field are kept as they are, unknown fields included.
func mergeProviders(raw []byte, builtin []config.Provider) ([]byte, []string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, nil, err
	}
	if top == nil {
		return nil, nil, errors.New("not a JSON object")
	}
	var list []json.RawMessage
	if p, ok := top["providers"]; ok {
		if err := json.Unmarshal(p, &list); err != nil {
			return nil, nil, fmt.Errorf("providers: %w", err)
		}
	}
	have := make(map[string]bool, len(list))
	for _, r := range list {
		var e struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(r, &e); err != nil {
			return nil, nil, fmt.Errorf("providers: %w", err)
		}
		have[e.ID] = true
	}
	var added []string
	for _, p := range builtin {
		if have[p.ID] {
			continue
		}
		b, err := json.Marshal(p)
		if err != nil {
			return nil, nil, err
		}
		list = append(list, b)
		added = append(added, p.ID)
	}
	if len(added) == 0 {
		return raw, nil, nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil, nil, err
	}
	top["providers"] = b
	if _, ok := top["schema"]; !ok {
		top["schema"] = json.RawMessage("1")
	}
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(out, '\n'), added, nil
}

// mergeSecrets adds the built-in secret specs whose keys raw lacks to raw's
// secrets object. Existing secret entries and every other field are kept as
// they are, unknown fields included. Added keys are returned sorted.
func mergeSecrets(raw []byte, builtin map[string]config.SecretSpec) ([]byte, []string, error) {
	if len(builtin) == 0 {
		return raw, nil, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, nil, err
	}
	if top == nil {
		return nil, nil, errors.New("not a JSON object")
	}
	secrets := map[string]json.RawMessage{}
	if s, ok := top["secrets"]; ok {
		if err := json.Unmarshal(s, &secrets); err != nil {
			return nil, nil, fmt.Errorf("secrets: %w", err)
		}
		if secrets == nil {
			secrets = map[string]json.RawMessage{}
		}
	}
	keys := make([]string, 0, len(builtin))
	for k := range builtin {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var added []string
	for _, k := range keys {
		if _, exists := secrets[k]; exists {
			continue
		}
		b, err := json.Marshal(builtin[k])
		if err != nil {
			return nil, nil, err
		}
		secrets[k] = b
		added = append(added, k)
	}
	if len(added) == 0 {
		return raw, nil, nil
	}
	b, err := json.Marshal(secrets)
	if err != nil {
		return nil, nil, err
	}
	top["secrets"] = b
	if _, ok := top["schema"]; !ok {
		top["schema"] = json.RawMessage("1")
	}
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(out, '\n'), added, nil
}

// builtinCount says "1 built-in provider" or "N built-in providers".
func builtinCount(n int) string {
	if n == 1 {
		return "1 built-in provider"
	}
	return fmt.Sprintf("%d built-in providers", n)
}

func providerIDs(ps []config.Provider) []string {
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.ID)
	}
	return ids
}
