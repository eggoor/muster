// Package workspace implements isolated working copies of a source directory
// for a muster job, change detection, diffs, and applying changes back.
package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Options controls file enumeration for a workspace.
type Options struct {
	// Exclude holds glob patterns matched against the slash-separated
	// relative path and against each individual path element.
	Exclude []string
	// UseGit forces (true) or disables (false) git-based enumeration.
	// When nil, git is used automatically if available and src is a work tree.
	UseGit *bool
}

// Change kinds reported by Changes.
const (
	KindAdded    = "added"
	KindModified = "modified"
	KindDeleted  = "deleted"
)

// Change describes one difference between the work tree and base.json.
type Change struct {
	Path string
	Kind string
}

// FileInfo is the base.json metadata recorded for one file.
type FileInfo struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   uint32 `json:"mode"`
}

// ConflictError reports all source paths that no longer match the base.
type ConflictError struct {
	Paths []string
}

func (e *ConflictError) Error() string {
	return "workspace conflict: " + strings.Join(e.Paths, ", ")
}

// Job is an isolated copy of a source directory.
type Job struct {
	Dir       string
	Source    string
	WorkDir   string
	BaseDir   string
	CreatedAt time.Time
	Files     map[string]FileInfo

	exclude []string
}

type baseFile struct {
	Source    string              `json:"source"`
	CreatedAt string              `json:"created_at"`
	Files     map[string]FileInfo `json:"files"`
	Exclude   []string            `json:"exclude,omitempty"`
}

// detectGit is replaceable in tests.
var detectGit = defaultDetectGit

func defaultDetectGit(src string) bool {
	if _, err := exec.LookPath("git"); err != nil {
		return false
	}
	cmd := exec.Command("git", "-C", src, "rev-parse", "--is-inside-work-tree")
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) == "true"
}

func wantGit(src string, opts Options) bool {
	if opts.UseGit != nil {
		return *opts.UseGit
	}
	if detectGit == nil {
		return false
	}
	return detectGit(src)
}

var defaultSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"target":       true,
	".venv":        true,
	"__pycache__":  true,
}

// listFiles enumerates regular files and symlinks relative to root using
// slash-separated paths, sorted lexicographically.
func listFiles(root string, opts Options, allowGit bool) ([]string, error) {
	if allowGit && wantGit(root, opts) {
		files, err := gitFiles(root)
		if err == nil {
			return filterExcluded(files, opts.Exclude), nil
		}
		if opts.UseGit != nil {
			return nil, err
		}
		// Auto-detection said git, but the command failed. Fall back to walk.
	}
	return walkFiles(root, opts.Exclude, nil)
}

func gitFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "-co", "--exclude-standard")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var files []string
	for _, raw := range strings.Split(string(out), "\x00") {
		if raw == "" {
			continue
		}
		rel := filepath.ToSlash(raw)
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if info.IsDir() {
			continue
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		files = append(files, rel)
	}
	sort.Strings(files)
	return uniqueStrings(files), nil
}

func uniqueStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	out := in[:1]
	for _, s := range in[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}

func filterExcluded(files, exclude []string) []string {
	if len(exclude) == 0 {
		return files
	}
	out := make([]string, 0, len(files))
	for _, rel := range files {
		if !excluded(rel, exclude) {
			out = append(out, rel)
		}
	}
	return out
}

// walkFiles lists the files below root. It passes over excluded paths and over
// build and dependency folders, except the folders in keep.
func walkFiles(root string, exclude []string, keep map[string]bool) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if (defaultSkipDirs[d.Name()] && !keep[rel]) || excluded(rel, exclude) {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		if excluded(rel, exclude) {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func excluded(rel string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	elements := strings.Split(rel, "/")
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		if matchGlob(pattern, rel) {
			return true
		}
		for _, elem := range elements {
			if matchGlob(pattern, elem) {
				return true
			}
		}
	}
	return false
}

func matchGlob(pattern, s string) bool {
	ok, err := path.Match(pattern, s)
	return err == nil && ok
}

func isSymlinkMode(mode uint32) bool {
	return os.FileMode(mode)&os.ModeSymlink != 0
}

func permMode(mode uint32) os.FileMode {
	return os.FileMode(mode) & os.ModePerm
}

// statEntry returns the metadata of a file, or of a symlink itself (hashing
// the link target string rather than following it).
func statEntry(p string) (FileInfo, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return FileInfo{}, err
	}
	mode := uint32(info.Mode().Perm())
	if info.Mode()&os.ModeSymlink != 0 {
		mode |= uint32(os.ModeSymlink)
		target, err := os.Readlink(p)
		if err != nil {
			return FileInfo{}, err
		}
		sum := sha256.Sum256([]byte(target))
		return FileInfo{
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(target)),
			Mode:   mode,
		}, nil
	}
	if !info.Mode().IsRegular() {
		return FileInfo{}, fmt.Errorf("workspace: unsupported file type: %s", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return FileInfo{}, err
	}
	h := sha256.New()
	n, copyErr := io.Copy(h, f)
	closeErr := f.Close()
	if copyErr != nil {
		return FileInfo{}, copyErr
	}
	if closeErr != nil {
		return FileInfo{}, closeErr
	}
	return FileInfo{
		SHA256: hex.EncodeToString(h.Sum(nil)),
		Size:   n,
		Mode:   mode,
	}, nil
}

// copyEntry copies src to dst, preserving mode bits and symlinks. When
// replacing, an existing dst is removed first. If creating a symlink fails,
// the target's content is copied as a regular file.
func copyEntry(src, dst string, replace bool) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if replace {
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := os.Symlink(target, dst); err == nil {
			return nil
		} else {
			tinfo, serr := os.Stat(src)
			if serr != nil {
				return serr
			}
			if !tinfo.Mode().IsRegular() {
				return fmt.Errorf("workspace: cannot copy symlink %s: %w", src, err)
			}
			return copyRegular(src, dst, tinfo.Mode().Perm(), false)
		}
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("workspace: unsupported file type: %s", src)
	}
	return copyRegular(src, dst, info.Mode().Perm(), replace)
}

func copyRegular(src, dst string, perm os.FileMode, replace bool) error {
	if replace {
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm&os.ModePerm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(dst, perm&os.ModePerm)
}

// Create copies the enumerated files from src into <jobDir>/work and writes
// <jobDir>/base.json. It refuses if <jobDir>/work already exists.
func Create(src, jobDir string, opts Options) (*Job, error) {
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absSrc)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace: source %s is not a directory", absSrc)
	}
	workDir := filepath.Join(jobDir, "work")
	if _, err := os.Lstat(workDir); err == nil {
		return nil, fmt.Errorf("workspace: %s already exists", workDir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	baseDir := filepath.Join(jobDir, "base")
	files, err := listFiles(absSrc, opts, true)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(workDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(baseDir, 0o755); err != nil {
		_ = os.Remove(workDir)
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(workDir)
			_ = os.RemoveAll(baseDir)
		}
	}()
	createdAt := time.Now().UTC().Format(time.RFC3339Nano)
	base := baseFile{
		Source:    absSrc,
		CreatedAt: createdAt,
		Files:     make(map[string]FileInfo, len(files)),
		Exclude:   append([]string(nil), opts.Exclude...),
	}
	for _, rel := range files {
		sp := filepath.Join(absSrc, filepath.FromSlash(rel))
		dp := filepath.Join(workDir, filepath.FromSlash(rel))
		if err := copyEntry(sp, dp, false); err != nil {
			return nil, err
		}
		bp := filepath.Join(baseDir, filepath.FromSlash(rel))
		if err := copyEntry(sp, bp, false); err != nil {
			return nil, err
		}
		fi, err := statEntry(dp)
		if err != nil {
			return nil, err
		}
		base.Files[rel] = fi
	}
	data, err := json.MarshalIndent(base, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(jobDir, "base.json"), data, 0o644); err != nil {
		return nil, err
	}
	cleanup = false
	parsed, _ := time.Parse(time.RFC3339Nano, createdAt)
	return &Job{
		Dir:       jobDir,
		Source:    absSrc,
		WorkDir:   workDir,
		BaseDir:   baseDir,
		CreatedAt: parsed,
		Files:     base.Files,
		exclude:   append([]string(nil), opts.Exclude...),
	}, nil
}

// Open reopens a job previously created with Create.
func Open(jobDir string) (*Job, error) {
	data, err := os.ReadFile(filepath.Join(jobDir, "base.json"))
	if err != nil {
		return nil, err
	}
	var base baseFile
	if err := json.Unmarshal(data, &base); err != nil {
		return nil, fmt.Errorf("workspace: read base.json: %w", err)
	}
	if base.Files == nil {
		base.Files = make(map[string]FileInfo)
	}
	created, _ := time.Parse(time.RFC3339Nano, base.CreatedAt)
	return &Job{
		Dir:       jobDir,
		Source:    base.Source,
		WorkDir:   filepath.Join(jobDir, "work"),
		BaseDir:   filepath.Join(jobDir, "base"),
		CreatedAt: created,
		Files:     base.Files,
		exclude:   append([]string(nil), base.Exclude...),
	}, nil
}

// Changes lists added, modified and deleted files in the work tree versus
// base, sorted by path. It always uses walk-mode enumeration.
func (j *Job) Changes() ([]Change, error) {
	current, err := j.currentFiles()
	if err != nil {
		return nil, err
	}
	var changes []Change
	for p, old := range j.Files {
		cur, ok := current[p]
		if !ok {
			changes = append(changes, Change{Path: p, Kind: KindDeleted})
			continue
		}
		if cur.SHA256 != old.SHA256 || cur.Size != old.Size || cur.Mode != old.Mode {
			changes = append(changes, Change{Path: p, Kind: KindModified})
		}
	}
	for p := range current {
		if _, ok := j.Files[p]; !ok {
			changes = append(changes, Change{Path: p, Kind: KindAdded})
		}
	}
	sort.Slice(changes, func(i, k int) bool { return changes[i].Path < changes[k].Path })
	return changes, nil
}

// List returns the files now in the work tree as sorted slash-separated paths,
// without those that Ignored reports.
func (j *Job) List() ([]string, error) {
	return walkFiles(j.WorkDir, j.exclude, j.baseDirs())
}

// Ignored reports whether Changes passes over the relative path rel, so that a
// change there would be lost: it is excluded, or in a build or dependency
// folder that held no file when the job started.
func (j *Job) Ignored(rel string) bool {
	if excluded(rel, j.exclude) {
		return true
	}
	base := j.baseDirs()
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if defaultSkipDirs[path.Base(dir)] && !base[dir] {
			return true
		}
	}
	return false
}

// baseDirs returns the folders that held files when the job started. A
// repository may track files in a folder with a build folder's name; passing
// over it would report those files as deleted.
func (j *Job) baseDirs() map[string]bool {
	dirs := map[string]bool{}
	for p := range j.Files {
		for dir := path.Dir(p); dir != "." && dir != "/" && !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	return dirs
}

func (j *Job) currentFiles() (map[string]FileInfo, error) {
	files, err := j.List()
	if err != nil {
		return nil, err
	}
	out := make(map[string]FileInfo, len(files))
	for _, rel := range files {
		fi, err := statEntry(filepath.Join(j.WorkDir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		out[rel] = fi
	}
	return out, nil
}

// validateRelPath rejects empty, absolute and parent-escaping paths.
func validateRelPath(rel string) error {
	if rel == "" {
		return errors.New("empty path")
	}
	if strings.ContainsRune(rel, '\x00') {
		return errors.New("path contains NUL")
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
		return errors.New("absolute path")
	}
	if len(rel) >= 2 && rel[1] == ':' {
		return errors.New("absolute path")
	}
	if path.IsAbs(rel) || filepath.IsAbs(filepath.FromSlash(rel)) {
		return errors.New("absolute path")
	}
	for _, elem := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if elem == ".." {
			return errors.New("path contains ..")
		}
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return errors.New("path escapes root")
	}
	if filepath.VolumeName(filepath.FromSlash(rel)) != "" {
		return errors.New("absolute path")
	}
	return nil
}

func safeJoin(root, rel string) (string, error) {
	if err := validateRelPath(rel); err != nil {
		return "", err
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(rootAbs, filepath.FromSlash(rel))
	r, err := filepath.Rel(rootAbs, target)
	if err != nil {
		return "", err
	}
	if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", errors.New("path escapes root")
	}
	return target, nil
}

// Take applies the work tree changes to src. Unless force is true, it first
// checks that every affected source file still matches the base and returns
// *ConflictError without modifying anything on conflict.
func (j *Job) Take(src string, force bool) ([]Change, error) {
	changes, err := j.Changes()
	if err != nil {
		return nil, err
	}
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	for _, ch := range changes {
		if _, err := safeJoin(absSrc, ch.Path); err != nil {
			return nil, fmt.Errorf("workspace: refusing path %q: %w", ch.Path, err)
		}
	}
	if !force {
		var conflicts []string
		for _, ch := range changes {
			dst, _ := safeJoin(absSrc, ch.Path)
			switch ch.Kind {
			case KindAdded:
				_, err := os.Lstat(dst)
				if err == nil {
					conflicts = append(conflicts, ch.Path)
				} else if !errors.Is(err, os.ErrNotExist) {
					return nil, err
				}
			case KindModified, KindDeleted:
				old, ok := j.Files[ch.Path]
				if !ok {
					return nil, fmt.Errorf("workspace: missing base entry for %s", ch.Path)
				}
				info, err := os.Lstat(dst)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						conflicts = append(conflicts, ch.Path)
						continue
					}
					return nil, err
				}
				if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
					conflicts = append(conflicts, ch.Path)
					continue
				}
				cur, err := statEntry(dst)
				if err != nil {
					return nil, err
				}
				if cur.SHA256 != old.SHA256 {
					conflicts = append(conflicts, ch.Path)
				}
			default:
				return nil, fmt.Errorf("workspace: unknown change kind %q", ch.Kind)
			}
		}
		if len(conflicts) > 0 {
			return nil, &ConflictError{Paths: conflicts}
		}
	}
	applied := make([]Change, 0, len(changes))
	for _, ch := range changes {
		dst, err := safeJoin(absSrc, ch.Path)
		if err != nil {
			return applied, fmt.Errorf("workspace: refusing path %q: %w", ch.Path, err)
		}
		switch ch.Kind {
		case KindAdded, KindModified:
			srcPath, err := safeJoin(j.WorkDir, ch.Path)
			if err != nil {
				return applied, fmt.Errorf("workspace: refusing path %q: %w", ch.Path, err)
			}
			if err := copyEntry(srcPath, dst, true); err != nil {
				return applied, err
			}
		case KindDeleted:
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return applied, err
			}
		default:
			return applied, fmt.Errorf("workspace: unknown change kind %q", ch.Kind)
		}
		applied = append(applied, ch)
	}
	return applied, nil
}
