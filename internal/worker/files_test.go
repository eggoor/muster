package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/workspace"
)

// newJob copies the given files into a new job.
func newJob(t *testing.T, content map[string]string) *workspace.Job {
	t.Helper()
	src := t.TempDir()
	for name, text := range content {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	noGit := false
	job, err := workspace.Create(src, filepath.Join(t.TempDir(), "job"), workspace.Options{UseGit: &noGit})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func newFiles(t *testing.T, content map[string]string) *files {
	t.Helper()
	f, err := openFiles(newJob(t, content))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.close() })
	return f
}

// try parses one action and carries it out.
func try(t *testing.T, f *files, tag string) (string, error) {
	t.Helper()
	actions, unclosed := parse(tag)
	if len(actions) != 1 || unclosed != "" {
		t.Fatalf("%q holds %d actions, unclosed %q", tag, len(actions), unclosed)
	}
	r, err := f.do(actions[0], maxResults)
	return r.text, err
}

func onDisk(t *testing.T, f *files, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.job.WorkDir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestActionsStayInTheCopy(t *testing.T) {
	f := newFiles(t, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"})
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths := []string{"", "../x.txt", "sub/../../x.txt", "/etc/passwd", secret, ".git/config", "sub/.GIT/hooks/x", ".git./x", ".git /x", "GIT~1/hooks/x", "."}
	if err := os.Symlink(outside, filepath.Join(f.job.WorkDir, "link")); err == nil {
		paths = append(paths, "link/secret.txt")
	}
	for _, p := range paths {
		for _, tag := range []string{
			`<read path="%s"/>`,
			"<write path=\"%s\">\nchanged\n</write>",
			"<edit path=\"%s\">\n<old>\nsecret\n</old>\n<new>\nchanged\n</new>\n</edit>",
			`<delete path="%s"/>`,
		} {
			tag = fmt.Sprintf(tag, p)
			if text, err := try(t, f, tag); err == nil {
				t.Errorf("%q was carried out: %q", tag, text)
			}
		}
	}
	if b, err := os.ReadFile(secret); err != nil || string(b) != "secret\n" {
		t.Fatalf("file outside the copy = %q, %v", b, err)
	}
	if changes, err := f.job.Changes(); err != nil || slices.ContainsFunc(changes, func(c workspace.Change) bool { return c.Path != "link" }) {
		t.Fatalf("changes = %v, %v", changes, err)
	}
}

func TestChangingFiles(t *testing.T) {
	f := newFiles(t, map[string]string{
		"dos.txt": "one\r\ntwo\r\n", "tool.sh": "echo a\n", "old.txt": "x\n", "bin.dat": "a\x00b", "target/kept.txt": "x\n",
	})
	if err := os.Chmod(filepath.Join(f.job.WorkDir, "tool.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	steps := []struct{ tag, wantErr string }{
		{"<edit path=\"dos.txt\">\n<old>\ntwo\n</old>\n<new>\n2\n3\n</new>\n</edit>", ""},
		{"<write path=\"tool.sh\">\necho b\n</write>", ""},
		{"<write path=\"new/deep/a.go\">\n```go\npackage a\n```\n</write>", ""},
		{"<write path=\"new/a.md\">\n```go\npackage a\n```\n</write>", ""},
		{"<delete path=\"old.txt\"/>", ""},
		{"<delete path=\"old.txt\"/>", "no such file"},
		{"<edit path=\"none.txt\">\n<old>\na\n</old>\n<new>\nb\n</new>\n</edit>", "no such file"},
		{"<edit path=\"bin.dat\">\n<old>\na\n</old>\n<new>\nb\n</new>\n</edit>", "not a text file"},
		{"<write path=\"node_modules/x.js\">\nx\n</write>", "does not keep changes"},
	}
	for _, s := range steps {
		_, err := try(t, f, s.tag)
		if (s.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), s.wantErr) {
			t.Fatalf("%q: error = %v, want %q", s.tag, err, s.wantErr)
		}
	}
	// A repeated edit is made once, unless the file has changed in between.
	add := "<edit path=\"list.txt\">\n<old>\na\n</old>\n<new>\na\nb\n</new>\n</edit>"
	for _, s := range []struct{ tag, want string }{
		{"<write path=\"list.txt\">\na\n</write>", "a\n"}, {add, "a\nb\n"}, {add, "a\nb\n"},
		{"<write path=\"list.txt\">\na\nc\n</write>", "a\nc\n"}, {add, "a\nb\nc\n"},
	} {
		if _, err := try(t, f, s.tag); err != nil || onDisk(t, f, "list.txt") != s.want {
			t.Fatalf("%q made %q, %v; want %q", s.tag, onDisk(t, f, "list.txt"), err, s.want)
		}
	}
	for name, want := range map[string]string{
		"dos.txt": "one\r\n2\r\n3\r\n", "tool.sh": "echo b\n", "new/deep/a.go": "package a\n", "new/a.md": "```go\npackage a\n```\n",
	} {
		if got := onDisk(t, f, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	info, err := os.Stat(filepath.Join(f.job.WorkDir, "tool.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if want, err := os.Stat(filepath.Join(f.job.WorkDir, "dos.txt")); err != nil || info.Mode() == want.Mode() && os.PathSeparator == '/' {
		t.Errorf("tool.sh lost its mode: %v (%v)", info.Mode(), err)
	}
}

func TestAskingForContent(t *testing.T) {
	long := strings.Repeat(strings.Repeat("x", 99)+"\n", 600) // 60 KB
	f := newFiles(t, map[string]string{
		"a.go": "package a\n\nfunc Load() {}\n", "sub/b.go": "package b\n// calls a.Load(\n", "long.txt": long,
		"empty.txt": "", "bin.dat": "Load\x00", "wide.txt": strings.Repeat("y", maxRead+1),
	})
	tests := []struct{ tag, want, wantErr string }{
		{`<read path="a.go"/>`, "--- a.go, lines 1-3 of 3 ---\npackage a\n\nfunc Load() {}\n--- end of a.go ---", ""},
		{`<read path="./sub\b.go" lines="2"/>`, "--- sub/b.go, lines 2-2 of 2 ---\n// calls a.Load(\n--- end of sub/b.go ---", ""},
		{`<read path="a.go" lines="3-90"/>`, "a.go, lines 3-3 of 3 ---", ""},
		{`<read path="long.txt"/>`, "(Cut here. Read on with lines=\"492-600\".)", ""},
		{`<read path="long.txt" lines="590-"/>`, "long.txt, lines 590-600 of 600 ---", ""},
		{`<read path="empty.txt"/>`, "empty.txt is empty.", ""},
		{`<read path="a.go" lines="9-12"/>`, "", "only 3 lines"},
		{`<read path="a.go" lines="x"/>`, "", "not a range"},
		{`<read path="a.go" lines="3-1"/>`, "", "not a range"},
		{`<read path="none.go"/>`, "", "no such file"},
		{`<read path="sub"/>`, "", "directory"},
		{`<read path="bin.dat"/>`, "", "not a text file"},
		{`<read path="wide.txt"/>`, "", "too long"},
		{`<search pattern="func \w+\("/>`, "a.go:3: func Load() {}", ""},
		{`<search pattern="Load("/>`, "a.go:3: func Load() {}\nsub/b.go:2: // calls a.Load(", ""}, // no valid regexp: literal
		{`<search pattern="Load" path="sub"/>`, "Lines matching \"Load\" in sub:\nsub/b.go:2: // calls a.Load(", ""},
		{`<search pattern="nothing"/>`, "(none)", ""},
		{`<search pattern="x" path="long.txt"/>`, "More lines match", ""},
		{`<search/>`, "", "pattern"},
		{`<list path="sub/"/>`, "Files in sub:\nsub/b.go", ""},
		{`<list/>`, "a.go\nbin.dat\nempty.txt\nlong.txt\nsub/b.go\nwide.txt", ""},
		{`<list path="none"/>`, "", "no files"},
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			got, err := try(t, f, tt.tag)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !strings.Contains(got, tt.want) {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestBriefing(t *testing.T) {
	f := newFiles(t, map[string]string{
		"AGENTS.md": "house rules\n", "a.go": "content of a\n", "sub/a.go": "content of sub a\n",
		"big.txt": strings.Repeat("big\n", 20000), "other.go": "content of other\n",
	})
	task, contents, err := f.briefing("Change `sub/a.go`, then sub/a.go again (see ./big.txt).\nLeave data.go alone.")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(task, "content of") {
		t.Errorf("the task holds file contents: %q", task)
	}
	got := task + contents
	for want, n := range map[string]int{
		"# Task\n\nChange `sub/a.go`": 1, "AGENTS.md\na.go\nbig.txt\nother.go\nsub/a.go\n": 1,
		"house rules": 1, "content of sub a": 1, "big.txt is not included, because it has 78 KB": 1,
		"content of a\n": 0, "content of other": 0, "big\nbig": 0,
	} {
		if c := strings.Count(got, want); c != n {
			t.Errorf("%q occurs %d times, want %d", want, c, n)
		}
	}
}

func TestListingOfManyFiles(t *testing.T) {
	var all []string
	for i := range 300 {
		all = append(all, fmt.Sprintf("src/part%d/deep/file%03d.go", i%3, i))
	}
	slices.Sort(all)
	all = append(all, "top.txt")
	if got := listing(all, 1<<20); strings.Count(got, "\n") != 300 {
		t.Fatalf("complete list has %d lines", strings.Count(got, "\n")+1)
	}
	got := listing(all, 400)
	want := "src/part0/deep/ (100 files)\nsrc/part1/deep/ (100 files)\nsrc/part2/deep/ (100 files)\ntop.txt"
	if !strings.HasSuffix(got, want) || len(got) > 400 {
		t.Fatalf("short list = %q", got)
	}
	if got := listing(all, 120); !strings.HasSuffix(got, "src/ (300 files)\ntop.txt") {
		t.Fatalf("shortest list = %q", got)
	}
}
