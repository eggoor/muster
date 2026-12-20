package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/eggoor/muster/internal/workspace"
)

type jobsItem struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	Provider     string `json:"provider,omitempty"`
	Duration     string `json:"duration,omitempty"`
	ChangesCount int    `json:"changes_count,omitempty"`
	Kind         string `json:"kind,omitempty"`
}

func runJobs(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("jobs", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: muster jobs")
		return exitUsage
	}
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	jobsDir := filepath.Join(dirs.State, "jobs")
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		if os.IsNotExist(err) {
			if g.JSON {
				return writeJSON(stdout, stderr, []jobsItem{})
			}
			fmt.Fprintln(stdout, "no jobs")
			return exitOK
		}
		fmt.Fprintln(stderr, err)
		return exitError
	}
	var items []jobsItem
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		id := e.Name()
		meta, err := loadJobMeta(filepath.Join(jobsDir, id))
		if err != nil {
			// skip broken job dirs
			continue
		}
		item := jobsItem{ID: meta.ID, Status: meta.Status, Provider: meta.Provider, Duration: meta.Duration, Kind: meta.Kind}
		if item.ID == "" {
			item.ID = id
		}
		if meta.Kind == "agent" {
			if j, err := workspace.Open(filepath.Join(jobsDir, id)); err == nil {
				if changes, err := j.Changes(); err == nil {
					item.ChangesCount = len(changes)
				}
			}
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	if g.JSON {
		return writeJSON(stdout, stderr, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "no jobs")
		return exitOK
	}
	tw := newTable(stdout)
	for _, it := range items {
		changes := fmt.Sprintf("%d", it.ChangesCount)
		if it.Kind == "api" {
			changes = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\tchanges=%s\n", it.ID, it.Status, it.Provider, it.Duration, changes)
	}
	_ = tw.Flush()
	return exitOK
}

type showResult struct {
	Job     jobMeta  `json:"job"`
	LogTail []string `json:"log_tail,omitempty"`
}

func runShow(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("show", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: muster show JOB")
		return exitUsage
	}
	jobID := fs.Arg(0)
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	jobDir := ensureJobDir(dirs.State, jobID)
	meta, err := loadJobMeta(jobDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	tail, _ := tailLines(filepath.Join(jobDir, "output.log"), 40)
	if g.JSON {
		return writeJSON(stdout, stderr, showResult{Job: meta, LogTail: tail})
	}
	// print job.json
	b, err := os.ReadFile(filepath.Join(jobDir, "job.json"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	fmt.Fprintln(stdout, string(b))
	if len(tail) > 0 {
		fmt.Fprintln(stdout, "--- output.log (tail) ---")
		for _, line := range tail {
			fmt.Fprintln(stdout, line)
		}
	}
	return exitOK
}

func runDiff(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("diff", &g)
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: muster diff JOB")
		return exitUsage
	}
	jobID := fs.Arg(0)
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	jobDir := ensureJobDir(dirs.State, jobID)
	j, err := workspace.Open(jobDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if g.JSON {
		var sb strings.Builder
		if err := j.Diff(&sb); err != nil {
			fmt.Fprintln(stderr, err)
			return exitError
		}
		return writeJSON(stdout, stderr, map[string]string{"job_id": jobID, "diff": sb.String()})
	}
	if err := j.Diff(stdout); err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	return exitOK
}

func runTake(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("take", &g)
	var force bool
	fs.BoolVar(&force, "force", false, "overwrite files that changed since the job started")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: muster take JOB [--force]")
		return exitUsage
	}
	jobID := fs.Arg(0)
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	jobDir := ensureJobDir(dirs.State, jobID)
	meta, err := loadJobMeta(jobDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	if meta.Repo == "" {
		fmt.Fprintln(stderr, "take: job has no repo")
		return exitError
	}
	j, err := workspace.Open(jobDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	changes, err := j.Take(meta.Repo, force)
	if err != nil {
		var ce *workspace.ConflictError
		if errors.As(err, &ce) {
			if g.JSON {
				_ = writeJSON(stdout, stderr, map[string]any{"job_id": jobID, "status": "conflict", "conflicts": ce.Paths, "exit_code": exitConflict})
			} else {
				fmt.Fprintf(stderr, "conflict: %s\n", strings.Join(ce.Paths, ", "))
			}
			return exitConflict
		}
		fmt.Fprintln(stderr, err)
		return exitError
	}
	meta.Status = "taken"
	_ = saveJobMeta(jobDir, meta)
	if g.JSON {
		paths := make([]string, 0, len(changes))
		for _, c := range changes {
			paths = append(paths, c.Path)
		}
		return writeJSON(stdout, stderr, map[string]any{"job_id": jobID, "status": "taken", "changes": paths})
	}
	fmt.Fprintf(stdout, "took %d changes from %s\n", len(changes), jobID)
	return exitOK
}

func runClean(args []string, g globalOptions, d deps, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("clean", &g)
	var olderThanStr string
	fs.StringVar(&olderThanStr, "older-than", "", "remove every job older than `DURATION`, e.g. 72h")
	if err := parseFlags(fs, args); err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	olderThan, err := parseDurationFlag(olderThanStr)
	if err != nil {
		fmt.Fprintln(stderr, "clean:", err)
		return exitUsage
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: muster clean [JOB | --older-than D]")
		return exitUsage
	}
	dirs, err := resolveDirs(g)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitError
	}
	jobsDir := filepath.Join(dirs.State, "jobs")

	var targets []string
	if fs.NArg() == 1 {
		targets = []string{fs.Arg(0)}
	} else {
		entries, err := os.ReadDir(jobsDir)
		if err != nil {
			if os.IsNotExist(err) {
				if g.JSON {
					return writeJSON(stdout, stderr, map[string]any{"removed": []string{}, "kept": []cleanKept{}})
				}
				fmt.Fprintln(stdout, "no jobs")
				return exitOK
			}
			fmt.Fprintln(stderr, err)
			return exitError
		}
		for _, e := range entries {
			if e.IsDir() {
				targets = append(targets, e.Name())
			}
		}
	}

	now := d.now().UTC()
	removed := []string{}
	kept := []cleanKept{}
	for _, id := range targets {
		jobDir := filepath.Join(jobsDir, id)
		meta, metaErr := loadJobMeta(jobDir)
		// Check older-than filter when scanning all
		if olderThan > 0 && fs.NArg() == 0 {
			created, ok := jobCreatedTime(jobDir, meta, metaErr)
			if !ok || now.Sub(created) < olderThan {
				continue
			}
		}
		// A bare clean removes only finished jobs; results not yet taken stay.
		if olderThan == 0 && fs.NArg() == 0 {
			if reason := unfinishedReason(jobDir, meta, metaErr, now); reason != "" {
				kept = append(kept, cleanKept{ID: id, Reason: reason})
				continue
			}
		}
		// refuse running job unless job.json older than 24h
		if metaErr == nil && meta.Status == "running" {
			created, ok := jobCreatedTime(jobDir, meta, nil)
			if !ok || now.Sub(created) < 24*time.Hour {
				fmt.Fprintf(stderr, "clean: refusing to remove running job %s\n", id)
				return exitError
			}
		}
		if err := os.RemoveAll(jobDir); err != nil {
			fmt.Fprintln(stderr, err)
			return exitError
		}
		removed = append(removed, id)
	}

	if g.JSON {
		return writeJSON(stdout, stderr, map[string]any{"removed": removed, "kept": kept})
	}
	for _, id := range removed {
		fmt.Fprintf(stdout, "removed %s\n", id)
	}
	for _, k := range kept {
		fmt.Fprintf(stdout, "kept %s: %s\n", k.ID, k.Reason)
	}
	if len(removed) == 0 && len(kept) == 0 {
		fmt.Fprintln(stdout, "nothing to clean")
	}
	return exitOK
}

type cleanKept struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// unfinishedReason says why a bare `muster clean` keeps a job, or "" when the
// job is finished and can go: taken, an API job, or an agent job that left no
// changes. Running jobs (job.json younger than 24h), agent jobs with changes
// not yet taken, and jobs muster cannot read are kept.
func unfinishedReason(jobDir string, meta jobMeta, metaErr error, now time.Time) string {
	if metaErr != nil {
		return "cannot read job.json; remove it with muster clean " + filepath.Base(jobDir)
	}
	if meta.Status == "running" {
		created, ok := jobCreatedTime(jobDir, meta, nil)
		if !ok || now.Sub(created) < 24*time.Hour {
			return "running"
		}
	}
	if meta.Status == "taken" || meta.Kind == "api" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(jobDir, "base.json")); os.IsNotExist(err) {
		return "" // no workspace was created, so there is nothing to take
	}
	j, err := workspace.Open(jobDir)
	if err != nil {
		return "cannot read workspace: " + err.Error()
	}
	changes, err := j.Changes()
	if err != nil {
		return "cannot list changes: " + err.Error()
	}
	if len(changes) > 0 {
		id := filepath.Base(jobDir)
		noun := "changes"
		if len(changes) == 1 {
			noun = "change"
		}
		return fmt.Sprintf("%d %s not taken; muster take %s, or muster clean %s", len(changes), noun, id, id)
	}
	return ""
}

func jobCreatedTime(jobDir string, meta jobMeta, metaErr error) (time.Time, bool) {
	if metaErr == nil && meta.CreatedAt != "" {
		if t, err := time.Parse(time.RFC3339, meta.CreatedAt); err == nil {
			return t, true
		}
	}
	info, err := os.Stat(filepath.Join(jobDir, "job.json"))
	if err == nil {
		return info.ModTime().UTC(), true
	}
	info, err = os.Stat(jobDir)
	if err == nil {
		return info.ModTime().UTC(), true
	}
	return time.Time{}, false
}
