package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/eggoor/muster/internal/config"
	"github.com/eggoor/muster/internal/paths"
	"github.com/eggoor/muster/internal/secret"
	"github.com/eggoor/muster/internal/secret/bundle"
)

const maxPassphraseBytes = 4096

const secretExportUsage = "usage: muster secret export [--all] [--force] [--dry-run] [--passphrase-file PATH] FILE [NAME...]"

const secretImportUsage = "usage: muster secret import (--from-env | --dotenv PATH | --file PATH) [--dry-run] [--overwrite] [--passphrase-file PATH]"

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

type secretExportItem struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Status string `json:"status"`
}

type secretExportResult struct {
	File    string             `json:"file"`
	DryRun  bool               `json:"dry_run,omitempty"`
	Items   []secretExportItem `json:"items"`
	Missing []string           `json:"missing,omitempty"`
}

type exportedSecret struct {
	name    string
	source  string
	value   []byte
	missing bool
}

func runSecretExport(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("secret export", &g)
	var all, force, dryRun bool
	var passphraseFile string
	fs.BoolVar(&all, "all", false, "export every known secret")
	fs.BoolVar(&force, "force", false, "overwrite an existing destination file")
	fs.BoolVar(&dryRun, "dry-run", false, "show what would be exported without writing a file")
	fs.StringVar(&passphraseFile, "passphrase-file", "", "read the passphrase from `PATH` (- for stdin)")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() < 1 {
		fmt.Fprintln(stderr, secretExportUsage)
		return exitUsage
	}
	dest := fs.Arg(0)
	explicitNames := fs.Args()[1:]
	if all {
		if len(explicitNames) > 0 {
			fmt.Fprintln(stderr, secretExportUsage)
			return exitUsage
		}
	} else if len(explicitNames) == 0 {
		fmt.Fprintln(stderr, secretExportUsage)
		return exitUsage
	}
	if dest == "-" {
		fmt.Fprintln(stderr, "refusing to write to stdout: FILE must be a file path")
		return exitError
	}
	if info, err := os.Stat(dest); err == nil {
		if info.IsDir() {
			fmt.Fprintf(stderr, "destination is a directory: %s\n", dest)
			return exitError
		}
		if !force && !dryRun {
			fmt.Fprintf(stderr, "destination already exists: %s (use --force to overwrite)\n", dest)
			return exitError
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "checking destination: %v\n", err)
		return exitError
	}

	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	var cat config.Catalog
	if all {
		var ok bool
		cat, ok = loadCatalog(dirs, stderr)
		if !ok {
			return exitError
		}
	} else {
		cat = loadCatalogOptional(dirs)
	}
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)

	names := explicitNames
	if all {
		names = collectKnownSecretNames(cat)
	} else {
		names = uniqueSortedNames(explicitNames)
	}

	resolved := make([]exportedSecret, 0, len(names))
	missing := make([]string, 0)
	for _, name := range names {
		val, getErr := sec.Get(name)
		if getErr != nil {
			if errors.Is(getErr, secret.ErrNotFound) {
				if all {
					resolved = append(resolved, exportedSecret{name: name, missing: true})
					missing = append(missing, name)
					continue
				}
				fmt.Fprintf(stderr, "secret %s is missing\n", name)
				return exitError
			}
			fmt.Fprintf(stderr, "secret %s: %v\n", name, getErr)
			return exitError
		}
		if val == "" {
			if all {
				resolved = append(resolved, exportedSecret{name: name, missing: true})
				missing = append(missing, name)
				continue
			}
			fmt.Fprintf(stderr, "secret %s is empty\n", name)
			return exitError
		}
		source, whereErr := sec.Where(name)
		if whereErr != nil {
			fmt.Fprintf(stderr, "secret %s: %v\n", name, whereErr)
			return exitError
		}
		rs := exportedSecret{name: name, source: source}
		if !dryRun {
			rs.value = []byte(val)
		}
		resolved = append(resolved, rs)
	}

	resolvedCount := 0
	for _, r := range resolved {
		if !r.missing {
			resolvedCount++
		}
	}
	if all && resolvedCount == 0 {
		fmt.Fprintln(stderr, "no secrets to export")
		return exitError
	}

	if dryRun {
		return outputSecretExport(stdout, stderr, g.JSON, dest, true, resolved, missing, resolvedCount)
	}

	pass, err := acquirePassphrase(passphraseFile, true, stdin, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		zeroExportedValues(resolved)
		return exitError
	}
	defer zeroBytes(pass)

	entries := make([]bundle.Entry, 0, resolvedCount)
	for _, r := range resolved {
		if r.missing {
			continue
		}
		entries = append(entries, bundle.Entry{Name: r.name, Value: r.value})
	}
	defer func() {
		for _, e := range entries {
			zeroBytes(e.Value)
		}
	}()

	data, err := bundle.Encrypt(pass, entries)
	if err != nil {
		fmt.Fprintf(stderr, "encrypting secrets: %s\n", describeBundleError(err))
		zeroExportedValues(resolved)
		return exitError
	}
	zeroBytes(pass)
	if err := writeSecretExportFile(dest, data, force); err != nil {
		fmt.Fprintf(stderr, "writing %s: %v\n", dest, err)
		zeroExportedValues(resolved)
		return exitError
	}
	zeroExportedValues(resolved)
	zeroBytes(data)

	return outputSecretExport(stdout, stderr, g.JSON, dest, false, resolved, missing, resolvedCount)
}

func zeroExportedValues(resolved []exportedSecret) {
	for i := range resolved {
		zeroBytes(resolved[i].value)
	}
}

func uniqueSortedNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func outputSecretExport(stdout, stderr io.Writer, jsonMode bool, file string, dryRun bool, resolved []exportedSecret, missing []string, count int) int {
	items := make([]secretExportItem, 0, len(resolved))
	for _, r := range resolved {
		if r.missing {
			items = append(items, secretExportItem{Name: r.name, Source: r.source, Status: "missing"})
			continue
		}
		status := "exported"
		if dryRun {
			status = "would-export"
		}
		items = append(items, secretExportItem{Name: r.name, Source: r.source, Status: status})
	}
	if jsonMode {
		res := secretExportResult{File: file, DryRun: dryRun, Items: items}
		if len(missing) > 0 {
			res.Missing = missing
		}
		return writeJSON(stdout, stderr, res)
	}
	for _, it := range items {
		switch it.Status {
		case "missing":
			fmt.Fprintf(stdout, "missing %s\n", it.Name)
		case "would-export":
			fmt.Fprintf(stdout, "would export %s from %s\n", it.Name, it.Source)
		case "exported":
			fmt.Fprintf(stdout, "exported %s from %s\n", it.Name, it.Source)
		}
	}
	if dryRun {
		fmt.Fprintf(stdout, "would write %s (%d secrets)\n", file, count)
	} else {
		fmt.Fprintf(stdout, "wrote %s (%d secrets)\n", file, count)
	}
	return exitOK
}

func writeSecretExportFile(path string, data []byte, force bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	f, err := os.CreateTemp(dir, ".muster-export-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tmp := f.Name()
	closed := false
	moved := false
	defer func() {
		if !closed {
			_ = f.Close()
		}
		if !moved {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return fmt.Errorf("set permissions: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync file: %w", err)
	}
	if err := f.Close(); err != nil {
		closed = true
		return fmt.Errorf("close file: %w", err)
	}
	closed = true
	if err := renameSecretExport(tmp, path, force); err != nil {
		return fmt.Errorf("replace destination: %w", err)
	}
	moved = true
	_ = os.Chmod(path, 0o600)
	return nil
}

func renameSecretExport(tmp, dest string, force bool) error {
	err := os.Rename(tmp, dest)
	if err == nil {
		return nil
	}
	if !force || runtime.GOOS != "windows" {
		return err
	}
	// Windows can refuse to replace an existing file in some cases.
	if rmErr := os.Remove(dest); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return err
	}
	return os.Rename(tmp, dest)
}

func acquirePassphrase(passphraseFile string, confirm bool, stdin io.Reader, stderr io.Writer) ([]byte, error) {
	if passphraseFile != "" {
		var raw []byte
		if passphraseFile == "-" {
			b, err := readPassphraseLine(stdin)
			if err != nil {
				return nil, fmt.Errorf("reading passphrase from stdin: %w", err)
			}
			raw = b
		} else {
			info, err := os.Stat(passphraseFile)
			if err != nil {
				return nil, fmt.Errorf("reading passphrase file: %w", err)
			}
			if info.IsDir() {
				return nil, fmt.Errorf("passphrase file %s is a directory", passphraseFile)
			}
			if runtime.GOOS != "windows" {
				perm := info.Mode().Perm()
				if perm&0o077 != 0 {
					return nil, fmt.Errorf("passphrase file %s has permissions %04o; run: chmod 600 %s", passphraseFile, perm, passphraseFile)
				}
			}
			f, err := os.Open(passphraseFile)
			if err != nil {
				return nil, fmt.Errorf("reading passphrase file: %w", err)
			}
			b, readErr := io.ReadAll(io.LimitReader(f, maxPassphraseBytes+3))
			closeErr := f.Close()
			if readErr != nil {
				return nil, fmt.Errorf("reading passphrase file: %w", readErr)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("reading passphrase file: %w", closeErr)
			}
			if len(b) > maxPassphraseBytes+2 {
				zeroBytes(b)
				return nil, errors.New("passphrase is too long")
			}
			raw = bytes.TrimRight(b, "\r\n")
		}
		if len(raw) > maxPassphraseBytes {
			zeroBytes(raw)
			return nil, errors.New("passphrase is too long")
		}
		if len(raw) == 0 {
			zeroBytes(raw)
			return nil, errors.New("passphrase is empty")
		}
		return raw, nil
	}

	f, ok := realStdin(stdin)
	if !ok || !isStdinTerminal(f) {
		return nil, errors.New("passphrase required: stdin is not a terminal; use --passphrase-file PATH")
	}
	pass, err := secret.ReadHidden(f, stderr, "Passphrase: ")
	if err != nil {
		return nil, fmt.Errorf("reading passphrase: %w", err)
	}
	if len(pass) > maxPassphraseBytes {
		zeroBytes(pass)
		return nil, errors.New("passphrase is too long")
	}
	if confirm {
		again, err := secret.ReadHidden(f, stderr, "Repeat passphrase: ")
		if err != nil {
			zeroBytes(pass)
			return nil, fmt.Errorf("reading passphrase: %w", err)
		}
		if len(again) > maxPassphraseBytes {
			zeroBytes(again)
			zeroBytes(pass)
			return nil, errors.New("passphrase is too long")
		}
		if !bytes.Equal(pass, again) {
			zeroBytes(again)
			zeroBytes(pass)
			return nil, errors.New("passphrases do not match")
		}
		zeroBytes(again)
	}
	if len(pass) == 0 {
		zeroBytes(pass)
		return nil, errors.New("passphrase is empty")
	}
	return pass, nil
}

func readPassphraseLine(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, io.EOF
	}
	var buf []byte
	one := make([]byte, 1)
	readAny := false
	for {
		n, err := r.Read(one)
		if n > 0 {
			readAny = true
			if one[0] == '\n' {
				break
			}
			buf = append(buf, one[0])
			if len(buf) > maxPassphraseBytes+1 {
				return nil, errors.New("passphrase is too long")
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if !readAny {
					return nil, io.EOF
				}
				break
			}
			return nil, err
		}
	}
	buf = bytes.TrimRight(buf, "\r\n")
	if len(buf) > maxPassphraseBytes {
		return nil, errors.New("passphrase is too long")
	}
	return buf, nil
}

func describeBundleError(err error) string {
	switch {
	case errors.Is(err, bundle.ErrWeakPassphrase):
		return "passphrase is weak; use at least 12 characters"
	case errors.Is(err, bundle.ErrDecrypt):
		return "wrong passphrase or corrupted file"
	case errors.Is(err, bundle.ErrUnsupported):
		return "unsupported secret bundle"
	case errors.Is(err, bundle.ErrInvalid):
		return "invalid secret bundle"
	default:
		return "secret bundle operation failed"
	}
}

func runSecretImportBundle(filePath string, overwrite, dryRun bool, passphraseFile string, g globalOptions, d deps, dirs paths.Dirs, stdin io.Reader, stdout, stderr io.Writer) int {
	cat := loadCatalogOptional(dirs)
	sec := d.newSecret(cat.Secrets, dirs.UserConfig, os.Getenv)

	data, err := readBundleFile(filePath)
	if err != nil {
		fmt.Fprintf(stderr, "reading %s: %v\n", filePath, err)
		return exitError
	}
	defer zeroBytes(data)

	pass, err := acquirePassphrase(passphraseFile, false, stdin, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	defer zeroBytes(pass)

	entries, err := bundle.Decrypt(pass, data)
	if err != nil {
		fmt.Fprintf(stderr, "decrypting %s: %s\n", filePath, describeBundleError(err))
		return exitError
	}
	defer func() {
		for _, e := range entries {
			zeroBytes(e.Value)
		}
	}()

	seenNames := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.Name == "" || seenNames[e.Name] {
			fmt.Fprintf(stderr, "decrypting %s: invalid secret bundle\n", filePath)
			return exitError
		}
		seenNames[e.Name] = true
	}

	type importPlan struct {
		entry  bundle.Entry
		status string
		write  bool
	}
	plans := make([]importPlan, 0, len(entries))
	for _, e := range entries {
		_, getErr := sec.Get(e.Name)
		exists := false
		if getErr == nil {
			exists = true
		} else if !errors.Is(getErr, secret.ErrNotFound) {
			fmt.Fprintf(stderr, "checking secret %s: %v\n", e.Name, getErr)
			return exitError
		}
		p := importPlan{entry: e}
		if dryRun {
			switch {
			case exists && overwrite:
				p.status = "would-overwrite"
			case exists:
				p.status = "skipped"
			default:
				p.status = "would-import"
			}
		} else {
			switch {
			case exists && overwrite:
				p.status = "overwritten"
				p.write = true
			case exists:
				p.status = "skipped"
			default:
				p.status = "imported"
				p.write = true
			}
		}
		plans = append(plans, p)
	}

	failedAt := -1
	if !dryRun {
		for i := range plans {
			if !plans[i].write {
				continue
			}
			if err := sec.Set(plans[i].entry.Name, plans[i].entry.Value); err != nil {
				plans[i].status = "failed"
				failedAt = i
				for j := i + 1; j < len(plans); j++ {
					if plans[j].write {
						plans[j].status = "not-attempted"
						plans[j].write = false
					}
				}
				break
			}
		}
	}

	source := "file " + filePath
	items := make([]secretImportItem, 0, len(plans))
	for _, p := range plans {
		items = append(items, secretImportItem{Name: p.entry.Name, Source: source, Status: p.status})
	}

	for _, p := range plans {
		if p.status == "failed" || p.status == "not-attempted" {
			continue
		}
		if where, err := sec.Where(p.entry.Name); err == nil && strings.Contains(where, "environment variable") {
			fmt.Fprintf(stderr, "note: %s: environment variable still takes precedence\n", p.entry.Name)
		}
	}

	if failedAt >= 0 {
		fmt.Fprintf(stderr, "storing secret %s failed\n", plans[failedAt].entry.Name)
	}
	if g.JSON {
		code := writeJSON(stdout, stderr, items)
		if failedAt >= 0 && code == exitOK {
			return exitError
		}
		return code
	}
	tw := newTable(stdout)
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", it.Name, it.Source, it.Status)
	}
	_ = tw.Flush()
	if failedAt >= 0 {
		return exitError
	}
	return exitOK
}

func readBundleFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	if info.Size() > bundle.MaxFileBytes {
		return nil, errors.New("bundle file is too large")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, bundle.MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > bundle.MaxFileBytes {
		zeroBytes(data)
		return nil, errors.New("bundle file is too large")
	}
	return data, nil
}
