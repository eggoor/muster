package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, p, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func boolPtr(v bool) *bool { return &v }

func TestCreateChangesTakeRoundTrip(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "keep.txt"), "keep\n", 0o644)
	writeTestFile(t, filepath.Join(src, "mod.txt"), "old\n", 0o644)
	writeTestFile(t, filepath.Join(src, "del.txt"), "bye\n", 0o644)
	writeTestFile(t, filepath.Join(src, "sub", "nested.txt"), "nested\n", 0o644)

	job, err := Create(src, jobDir, Options{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if job.Source != src && job.Source != mustAbs(t, src) {
		t.Errorf("Source = %q, want %q", job.Source, src)
	}
	if job.WorkDir != filepath.Join(jobDir, "work") {
		t.Errorf("WorkDir = %q", job.WorkDir)
	}
	for rel, want := range map[string]string{
		"keep.txt":       "keep\n",
		"mod.txt":        "old\n",
		"del.txt":        "bye\n",
		"sub/nested.txt": "nested\n",
	} {
		if got := readTestFile(t, filepath.Join(job.WorkDir, filepath.FromSlash(rel))); got != want {
			t.Errorf("work %s = %q, want %q", rel, got, want)
		}
	}

	data, err := os.ReadFile(filepath.Join(jobDir, "base.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Source    string              `json:"source"`
		CreatedAt string              `json:"created_at"`
		Files     map[string]FileInfo `json:"files"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Source != mustAbs(t, src) {
		t.Errorf("base source = %q", raw.Source)
	}
	if _, err := time.Parse(time.RFC3339Nano, raw.CreatedAt); err != nil {
		t.Errorf("created_at %q: %v", raw.CreatedAt, err)
	}
	if len(raw.Files) != 4 {
		t.Errorf("base files = %d, want 4", len(raw.Files))
	}
	keepInfo := raw.Files["keep.txt"]
	// Windows does not keep Unix permission bits; a writable file reports 0666.
	wantMode := uint32(0o644)
	if runtime.GOOS == "windows" {
		wantMode = 0o666
	}
	if keepInfo.Size != int64(len("keep\n")) || keepInfo.SHA256 == "" || keepInfo.Mode != wantMode {
		t.Errorf("keep base = %+v", keepInfo)
	}

	if _, err := Create(src, jobDir, Options{}); err == nil {
		t.Fatal("Create over existing work dir succeeded")
	}

	opened, err := Open(jobDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	changes, err := opened.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("initial changes = %v", changes)
	}

	writeTestFile(t, filepath.Join(job.WorkDir, "mod.txt"), "new\n", 0o644)
	writeTestFile(t, filepath.Join(job.WorkDir, "added.txt"), "added\n", 0o644)
	writeTestFile(t, filepath.Join(job.WorkDir, "sub", "added2.txt"), "added2\n", 0o644)
	if err := os.Remove(filepath.Join(job.WorkDir, "del.txt")); err != nil {
		t.Fatal(err)
	}

	wantChanges := []Change{
		{Path: "added.txt", Kind: KindAdded},
		{Path: "del.txt", Kind: KindDeleted},
		{Path: "mod.txt", Kind: KindModified},
		{Path: "sub/added2.txt", Kind: KindAdded},
	}
	changes, err = opened.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(changes, wantChanges) {
		t.Fatalf("changes = %v, want %v", changes, wantChanges)
	}
	// Changes must agree after reopening too.
	reopened, err := Open(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	changes2, err := reopened.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(changes2, wantChanges) {
		t.Fatalf("reopened changes = %v, want %v", changes2, wantChanges)
	}

	applied, err := reopened.Take(src, false)
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	if !reflect.DeepEqual(applied, wantChanges) {
		t.Fatalf("applied = %v, want %v", applied, wantChanges)
	}
	if got := readTestFile(t, filepath.Join(src, "keep.txt")); got != "keep\n" {
		t.Errorf("keep = %q", got)
	}
	if got := readTestFile(t, filepath.Join(src, "mod.txt")); got != "new\n" {
		t.Errorf("mod = %q", got)
	}
	if got := readTestFile(t, filepath.Join(src, "added.txt")); got != "added\n" {
		t.Errorf("added = %q", got)
	}
	if got := readTestFile(t, filepath.Join(src, "sub", "added2.txt")); got != "added2\n" {
		t.Errorf("sub/added2 = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(src, "del.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("del.txt still exists: %v", err)
	}
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestChangesEmptyWorkDirAndDeleted(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "a.txt"), "abc", 0o644)
	job, err := Create(src, jobDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(job.WorkDir, "a.txt")); err != nil {
		t.Fatal(err)
	}
	changes, err := job.Changes()
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{{Path: "a.txt", Kind: KindDeleted}}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
}

func TestTakeConflictsAndForce(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "a.txt"), "base-a\n", 0o644)
	writeTestFile(t, filepath.Join(src, "b.txt"), "base-b\n", 0o644)
	writeTestFile(t, filepath.Join(src, "c.txt"), "base-c\n", 0o644)
	job, err := Create(src, jobDir, Options{})
	if err != nil {
		t.Fatal(err)
	}

	// Changes in work: modify a, delete b, add new.txt.
	writeTestFile(t, filepath.Join(job.WorkDir, "a.txt"), "work-a\n", 0o644)
	if err := os.Remove(filepath.Join(job.WorkDir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(job.WorkDir, "new.txt"), "work-new\n", 0o644)

	// Conflicting external changes in src.
	writeTestFile(t, filepath.Join(src, "a.txt"), "external-a\n", 0o644)
	writeTestFile(t, filepath.Join(src, "b.txt"), "external-b\n", 0o644)
	writeTestFile(t, filepath.Join(src, "new.txt"), "existing-new\n", 0o644)

	_, err = job.Take(src, false)
	var conflict *ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("Take error = %v, want *ConflictError", err)
	}
	wantPaths := []string{"a.txt", "b.txt", "new.txt"}
	if !reflect.DeepEqual(conflict.Paths, wantPaths) {
		t.Fatalf("conflict paths = %v, want %v", conflict.Paths, wantPaths)
	}
	if got := readTestFile(t, filepath.Join(src, "a.txt")); got != "external-a\n" {
		t.Errorf("src a changed: %q", got)
	}
	if got := readTestFile(t, filepath.Join(src, "b.txt")); got != "external-b\n" {
		t.Errorf("src b changed: %q", got)
	}
	if got := readTestFile(t, filepath.Join(src, "new.txt")); got != "existing-new\n" {
		t.Errorf("src new changed: %q", got)
	}
	if got := readTestFile(t, filepath.Join(job.WorkDir, "a.txt")); got != "work-a\n" {
		t.Errorf("work a changed: %q", got)
	}

	applied, err := job.Take(src, true)
	if err != nil {
		t.Fatalf("forced Take: %v", err)
	}
	wantChanges := []Change{
		{Path: "a.txt", Kind: KindModified},
		{Path: "b.txt", Kind: KindDeleted},
		{Path: "new.txt", Kind: KindAdded},
	}
	if !reflect.DeepEqual(applied, wantChanges) {
		t.Fatalf("applied = %v, want %v", applied, wantChanges)
	}
	if got := readTestFile(t, filepath.Join(src, "a.txt")); got != "work-a\n" {
		t.Errorf("forced src a = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(src, "b.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("forced src b still exists: %v", err)
	}
	if got := readTestFile(t, filepath.Join(src, "new.txt")); got != "work-new\n" {
		t.Errorf("forced src new = %q", got)
	}
	if got := readTestFile(t, filepath.Join(src, "c.txt")); got != "base-c\n" {
		t.Errorf("src c = %q", got)
	}
}

func TestTakeModifiedMissingConflict(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "gone.txt"), "base\n", 0o644)
	job, err := Create(src, jobDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(job.WorkDir, "gone.txt"), "work\n", 0o644)
	if err := os.Remove(filepath.Join(src, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	_, err = job.Take(src, false)
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !reflect.DeepEqual(conflict.Paths, []string{"gone.txt"}) {
		t.Fatalf("Take error = %v", err)
	}
}

func TestExecBitPreserved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exec bit not supported on Windows")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	writeTestFile(t, filepath.Join(src, "plain.txt"), "plain\n", 0o644)
	job, err := Create(src, jobDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	workRun := filepath.Join(job.WorkDir, "run.sh")
	info, err := os.Stat(workRun)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("work run.sh mode = %o, want exec bits", info.Mode().Perm())
	}
	writeTestFile(t, workRun, "#!/bin/sh\necho bye\n", 0o755)
	applied, err := job.Take(src, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 || applied[0].Path != "run.sh" {
		t.Fatalf("applied = %v", applied)
	}
	info, err = os.Stat(filepath.Join(src, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("src run.sh mode = %o, want 755", info.Mode().Perm())
	}
	if got := readTestFile(t, filepath.Join(src, "run.sh")); got != "#!/bin/sh\necho bye\n" {
		t.Errorf("src run.sh content = %q", got)
	}
}

func TestSymlink(t *testing.T) {
	root := t.TempDir()
	probe := filepath.Join(root, "probe-link")
	if err := os.Symlink("target", probe); err != nil {
		t.Skipf("symlinks not permitted: %v", err)
	}
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "target.txt"), "target\n", 0o644)
	if err := os.Symlink("target.txt", filepath.Join(src, "link.txt")); err != nil {
		t.Fatal(err)
	}
	job, err := Create(src, jobDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	workLink := filepath.Join(job.WorkDir, "link.txt")
	info, err := os.Lstat(workLink)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("work link mode = %v, want symlink", info.Mode())
	}
	if target, err := os.Readlink(workLink); err != nil || target != "target.txt" {
		t.Fatalf("work link target = %q, err %v", target, err)
	}
	changes, err := job.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("initial changes = %v", changes)
	}

	writeTestFile(t, filepath.Join(job.WorkDir, "target.txt"), "target2\n", 0o644)
	changes, err = job.Changes()
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{{Path: "target.txt", Kind: KindModified}}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
	if _, err := job.Take(src, false); err != nil {
		t.Fatalf("Take: %v", err)
	}
	if got := readTestFile(t, filepath.Join(src, "target.txt")); got != "target2\n" {
		t.Errorf("src target = %q", got)
	}
	if target, err := os.Readlink(filepath.Join(src, "link.txt")); err != nil || target != "target.txt" {
		t.Fatalf("src link target = %q, err %v", target, err)
	}

	// Retarget the symlink in a fresh job and take it back.
	job2, err := Create(src, filepath.Join(root, "job2"), Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	workLink2 := filepath.Join(job2.WorkDir, "link.txt")
	if err := os.Remove(workLink2); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.txt", workLink2); err != nil {
		t.Fatal(err)
	}
	changes, err = job2.Changes()
	if err != nil {
		t.Fatal(err)
	}
	want = []Change{{Path: "link.txt", Kind: KindModified}}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("retarget changes = %v, want %v", changes, want)
	}
	var diff strings.Builder
	if err := job2.Diff(&diff); err != nil {
		t.Fatal(err)
	}
	wantDiff := "diff --git a/link.txt b/link.txt\n--- a/link.txt\n+++ b/link.txt\n@@ -1,1 +1,1 @@\n-target.txt\n\\ No newline at end of file\n+other.txt\n\\ No newline at end of file\n"
	if diff.String() != wantDiff {
		t.Fatalf("symlink diff =\n%q\nwant\n%q", diff.String(), wantDiff)
	}
	if _, err := job2.Take(src, false); err != nil {
		t.Fatalf("Take symlink: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(src, "link.txt")); err != nil || target != "other.txt" {
		t.Fatalf("src retargeted link = %q, err %v", target, err)
	}
}

func TestExcludeGlobsAndDefaultSkipDirs(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	include := []string{
		"keep.txt",
		"sub/keep2.txt",
		"a..b.txt",
		"docs.txt",
	}
	skip := []string{
		"skip.log",
		"sub/deep.log",
		"ignored.txt",
		"docs/readme.md",
		"docs/nested/notes.txt",
		".git/config",
		"node_modules/pkg/index.js",
		"target/debug/app",
		".venv/bin/python",
		"__pycache__/mod.pyc",
	}
	for _, p := range include {
		writeTestFile(t, filepath.Join(src, filepath.FromSlash(p)), p+"\n", 0o644)
	}
	for _, p := range skip {
		writeTestFile(t, filepath.Join(src, filepath.FromSlash(p)), p+"\n", 0o644)
	}
	opts := Options{Exclude: []string{"*.log", "ignored.txt", "docs"}, UseGit: boolPtr(false)}
	job, err := Create(src, jobDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range include {
		if _, err := os.Stat(filepath.Join(job.WorkDir, filepath.FromSlash(p))); err != nil {
			t.Errorf("included %s missing: %v", p, err)
		}
	}
	for _, p := range skip {
		if _, err := os.Lstat(filepath.Join(job.WorkDir, filepath.FromSlash(p))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("excluded %s exists in work (err=%v)", p, err)
		}
	}
	changes, err := job.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("initial changes = %v", changes)
	}

	// Excludes are remembered across Open and Changes ignores excluded new files.
	reopened, err := Open(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(reopened.WorkDir, "agent.log"), "log\n", 0o644)
	writeTestFile(t, filepath.Join(reopened.WorkDir, "ignored.txt"), "ignored\n", 0o644)
	writeTestFile(t, filepath.Join(reopened.WorkDir, "agent-added.txt"), "new\n", 0o644)
	changes, err = reopened.Changes()
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{{Path: "agent-added.txt", Kind: KindAdded}}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes = %v, want %v", changes, want)
	}
}

func TestGitDetectionInjectedAndWalkMode(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	writeTestFile(t, filepath.Join(src, "a.txt"), "a\n", 0o644)
	writeTestFile(t, filepath.Join(src, ".git", "config"), "gitdir\n", 0o644)
	writeTestFile(t, filepath.Join(src, "node_modules", "x.js"), "x\n", 0o644)

	old := detectGit
	t.Cleanup(func() { detectGit = old })
	called := false
	detectGit = func(s string) bool {
		called = true
		if s != src {
			t.Errorf("detectGit src = %q, want %q", s, src)
		}
		return false
	}
	job, err := Create(src, filepath.Join(root, "job"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("detectGit was not consulted")
	}
	files := keysOf(job.Files)
	want := []string{"a.txt"}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("walk files = %v, want %v", files, want)
	}
}

func keysOf(m map[string]FileInfo) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGitMode(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, src, "init", "-q")
	writeTestFile(t, filepath.Join(src, ".gitignore"), "ignored.txt\n", 0o644)
	writeTestFile(t, filepath.Join(src, "tracked.txt"), "tracked\n", 0o644)
	writeTestFile(t, filepath.Join(src, "deleted.txt"), "deleted\n", 0o644)
	writeTestFile(t, filepath.Join(src, "untracked.txt"), "untracked\n", 0o644)
	writeTestFile(t, filepath.Join(src, "sub", "untracked2.txt"), "u2\n", 0o644)
	runGit(t, src, "add", ".gitignore", "tracked.txt", "deleted.txt")
	if err := os.Remove(filepath.Join(src, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(src, "ignored.txt"), "ignored\n", 0o644)

	old := detectGit
	t.Cleanup(func() { detectGit = old })
	detectGit = defaultDetectGit

	job, err := Create(src, filepath.Join(root, "job"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	files := keysOf(job.Files)
	want := []string{".gitignore", "sub/untracked2.txt", "tracked.txt", "untracked.txt"}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("git files = %v, want %v", files, want)
	}
	if _, err := os.Lstat(filepath.Join(job.WorkDir, "ignored.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ignored.txt was copied: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(job.WorkDir, "deleted.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("deleted.txt was copied: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(job.WorkDir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".git was copied: %v", err)
	}

	// Explicitly disabling git uses walk mode, which includes ignored files.
	walkJob, err := Create(src, filepath.Join(root, "job-walk"), Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	walkFiles := keysOf(walkJob.Files)
	wantWalk := []string{".gitignore", "ignored.txt", "sub/untracked2.txt", "tracked.txt", "untracked.txt"}
	if !reflect.DeepEqual(walkFiles, wantWalk) {
		t.Fatalf("walk files in git repo = %v, want %v", walkFiles, wantWalk)
	}
}

func TestPathEscapeRefusal(t *testing.T) {
	tests := []struct {
		name string
		path string
		ok   bool
	}{
		{"simple", "a.txt", true},
		{"nested", "a/b.txt", true},
		{"dots in name", "a..b.txt", true},
		{"parent", "../escape.txt", false},
		{"nested parent", "a/../../escape.txt", false},
		{"absolute unix", "/tmp/escape.txt", false},
		{"absolute backslash", "\\tmp\\escape.txt", false},
		{"drive", "C:/escape.txt", false},
		{"empty", "", false},
		{"dot", ".", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRelPath(tt.path)
			if tt.ok && err != nil {
				t.Fatalf("validateRelPath(%q) = %v, want nil", tt.path, err)
			}
			if !tt.ok && err == nil {
				t.Fatalf("validateRelPath(%q) = nil, want error", tt.path)
			}
		})
	}

	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "keep.txt"), "keep\n", 0o644)
	if _, err := Create(src, jobDir, Options{}); err != nil {
		t.Fatal(err)
	}
	// Tamper base.json with escaping paths.
	basePath := filepath.Join(jobDir, "base.json")
	data, err := os.ReadFile(basePath)
	if err != nil {
		t.Fatal(err)
	}
	var base map[string]any
	if err := json.Unmarshal(data, &base); err != nil {
		t.Fatal(err)
	}
	files := base["files"].(map[string]any)
	for _, bad := range []string{"../escape.txt", filepath.ToSlash(filepath.Join(src, "abs.txt"))} {
		files[bad] = map[string]any{"sha256": strings.Repeat("0", 64), "size": 0, "mode": 420}
	}
	encoded, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePath, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	job, err := Open(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = job.Take(src, true)
	if err == nil {
		t.Fatal("Take with escaping base path succeeded")
	}
	if strings.Contains(err.Error(), "already exists") {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := readTestFile(t, filepath.Join(src, "keep.txt")); got != "keep\n" {
		t.Errorf("src keep changed: %q", got)
	}
}

func TestJobHelpers(t *testing.T) {
	loc := time.FixedZone("X", 5*3600)
	now := time.Date(2026, 1, 2, 8, 4, 5, 0, loc)
	if got := NewJobID(now, "name"); got != "20260102-030405-name" {
		t.Errorf("NewJobID named = %q", got)
	}
	if got := NewJobID(now, "my job/one"); got != "20260102-030405-my-job-one" {
		t.Errorf("NewJobID sanitized = %q", got)
	}
	re := regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{6}$`)
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		id := NewJobID(now, "")
		if !re.MatchString(id) {
			t.Fatalf("NewJobID random = %q", id)
		}
		seen[id] = true
	}
	if len(seen) < 2 {
		t.Errorf("NewJobID random ids did not vary: %v", seen)
	}
	wantDir := filepath.Join("/state", "jobs", "id-1")
	if got := JobDir("/state", "id-1"); got != wantDir {
		t.Errorf("JobDir = %q, want %q", got, wantDir)
	}
}

// A repository may track files in a folder that is named like a build folder.
// They must not show up as deleted, or Take would delete them in the source.
func TestTrackedFilesInBuildFolders(t *testing.T) {
	src := t.TempDir()
	tracked := []string{"a.txt", "node_modules/own/x.js", "target/keep.txt"}
	for _, name := range tracked {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	job, err := Create(src, filepath.Join(t.TempDir(), "job"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Create passes over these folders without git; git lists what is tracked.
	for _, name := range tracked[1:] {
		for _, dir := range []string{job.WorkDir, job.BaseDir} {
			if err := copyEntry(filepath.Join(src, filepath.FromSlash(name)), filepath.Join(dir, filepath.FromSlash(name)), true); err != nil {
				t.Fatal(err)
			}
		}
		if job.Files[name], err = statEntry(filepath.Join(job.WorkDir, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if changes, err := job.Changes(); err != nil || len(changes) != 0 {
		t.Fatalf("changes of an untouched job = %v, %v", changes, err)
	}
	if files, err := job.List(); err != nil || strings.Join(files, " ") != strings.Join(tracked, " ") {
		t.Fatalf("files = %v, %v", files, err)
	}

	for name, want := range map[string]bool{
		"a.txt": false, "target/new.txt": false, "node_modules/own/y.js": false, "target": false,
		"sub/target/x": true, ".venv/lib/x.py": true, "sub/__pycache__/x": true,
	} {
		if got := job.Ignored(name); got != want {
			t.Errorf("Ignored(%q) = %v, want %v", name, got, want)
		}
	}
	for _, name := range []string{"target/new.txt", ".venv/x.py"} {
		p := filepath.Join(job.WorkDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("y\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := job.Take(src, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"target/keep.txt": true, "node_modules/own/x.js": true, "target/new.txt": true, ".venv/x.py": false} {
		if _, err := os.Stat(filepath.Join(src, filepath.FromSlash(name))); (err == nil) != want {
			t.Errorf("after take, %s exists = %v, want %v", name, err == nil, want)
		}
	}
}
