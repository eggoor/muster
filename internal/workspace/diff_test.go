package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiffGolden(t *testing.T) {
	smallOld := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	smallNew := "one\ntwo\nthree\nfour\nFIVE\nsix\nseven\neight\nnine\nten\n"
	twoHunksOld := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n"
	twoHunksNew := "1\ntwo\n3\n4\n5\n6\n7\n8\n9\n10\neleven\n12\n"

	tests := []struct {
		name      string
		path      string
		oldExists bool
		old       string
		newExists bool
		new       string
		want      string
	}{
		{
			name:      "small change",
			path:      "f.txt",
			oldExists: true,
			old:       smallOld,
			newExists: true,
			new:       smallNew,
			want: "diff --git a/f.txt b/f.txt\n" +
				"--- a/f.txt\n+++ b/f.txt\n" +
				"@@ -2,7 +2,7 @@\n" +
				" two\n three\n four\n-five\n+FIVE\n six\n seven\n eight\n",
		},
		{
			name:      "insertion at start",
			path:      "f.txt",
			oldExists: true,
			old:       "a\nb\nc\n",
			newExists: true,
			new:       "zero\na\nb\nc\n",
			want: "diff --git a/f.txt b/f.txt\n" +
				"--- a/f.txt\n+++ b/f.txt\n" +
				"@@ -1,3 +1,4 @@\n" +
				"+zero\n a\n b\n c\n",
		},
		{
			name:      "insertion at end",
			path:      "f.txt",
			oldExists: true,
			old:       "a\nb\n",
			newExists: true,
			new:       "a\nb\nc\n",
			want: "diff --git a/f.txt b/f.txt\n" +
				"--- a/f.txt\n+++ b/f.txt\n" +
				"@@ -1,2 +1,3 @@\n" +
				" a\n b\n+c\n",
		},
		{
			name:      "two hunks",
			path:      "f.txt",
			oldExists: true,
			old:       twoHunksOld,
			newExists: true,
			new:       twoHunksNew,
			want: "diff --git a/f.txt b/f.txt\n" +
				"--- a/f.txt\n+++ b/f.txt\n" +
				"@@ -1,5 +1,5 @@\n" +
				" 1\n-2\n+two\n 3\n 4\n 5\n" +
				"@@ -8,5 +8,5 @@\n" +
				" 8\n 9\n 10\n-11\n+eleven\n 12\n",
		},
		{
			name:      "no trailing newline both",
			path:      "f.txt",
			oldExists: true,
			old:       "a\nb",
			newExists: true,
			new:       "a\nc",
			want: "diff --git a/f.txt b/f.txt\n" +
				"--- a/f.txt\n+++ b/f.txt\n" +
				"@@ -1,2 +1,2 @@\n" +
				" a\n-b\n\\ No newline at end of file\n+c\n\\ No newline at end of file\n",
		},
		{
			name:      "final newline removed",
			path:      "f.txt",
			oldExists: true,
			old:       "a\nb\n",
			newExists: true,
			new:       "a\nb",
			want: "diff --git a/f.txt b/f.txt\n" +
				"--- a/f.txt\n+++ b/f.txt\n" +
				"@@ -1,2 +1,2 @@\n" +
				" a\n-b\n+b\n\\ No newline at end of file\n",
		},
		{
			name:      "added file",
			path:      "added.txt",
			oldExists: false,
			newExists: true,
			new:       "new1\nnew2\n",
			want: "diff --git a/added.txt b/added.txt\n" +
				"new file mode 100644\n" +
				"--- /dev/null\n" +
				"+++ b/added.txt\n" +
				"@@ -0,0 +1,2 @@\n" +
				"+new1\n+new2\n",
		},
		{
			name:      "deleted file",
			path:      "gone.txt",
			oldExists: true,
			old:       "old1\n",
			newExists: false,
			want: "diff --git a/gone.txt b/gone.txt\n" +
				"deleted file mode 100644\n" +
				"--- a/gone.txt\n" +
				"+++ /dev/null\n" +
				"@@ -1,1 +0,0 @@\n" +
				"-old1\n",
		},
		{
			name:      "binary nul byte",
			path:      "f.bin",
			oldExists: true,
			old:       "abc\n",
			newExists: true,
			new:       "a\x00c\n",
			want:      "Binary file f.bin changed\n",
		},
		{
			name:      "binary added",
			path:      "f.bin",
			oldExists: false,
			newExists: true,
			new:       "\x00\x01\x02",
			want:      "Binary file f.bin changed\n",
		},
		{
			name:      "over two MiB is binary",
			path:      "big.bin",
			oldExists: true,
			old:       "a\n",
			newExists: true,
			new:       strings.Repeat("a", diffMaxFile+1),
			want:      "Binary file big.bin changed\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "src")
			jobDir := filepath.Join(root, "job")
			if tt.oldExists {
				writeTestFile(t, filepath.Join(src, filepath.FromSlash(tt.path)), tt.old, 0o644)
			} else {
				if err := os.MkdirAll(src, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			job, err := Create(src, jobDir, Options{UseGit: boolPtr(false)})
			if err != nil {
				t.Fatal(err)
			}
			var buf strings.Builder
			if err := job.Diff(&buf); err != nil {
				t.Fatal(err)
			}
			if buf.Len() != 0 {
				t.Fatalf("Diff before change = %q, want empty", buf.String())
			}
			workPath := filepath.Join(job.WorkDir, filepath.FromSlash(tt.path))
			if tt.newExists {
				writeTestFile(t, workPath, tt.new, 0o644)
			} else if err := os.Remove(workPath); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			buf.Reset()
			if err := job.Diff(&buf); err != nil {
				t.Fatal(err)
			}
			if got := buf.String(); got != tt.want {
				t.Fatalf("Diff mismatch\ngot:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestDiffMultipleChangesSorted(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	writeTestFile(t, filepath.Join(src, "b.txt"), "b\n", 0o644)
	writeTestFile(t, filepath.Join(src, "a.txt"), "a\n", 0o644)
	job, err := Create(src, filepath.Join(root, "job"), Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(job.WorkDir, "a.txt"), "A\n", 0o644)
	writeTestFile(t, filepath.Join(job.WorkDir, "b.txt"), "B\n", 0o644)
	writeTestFile(t, filepath.Join(job.WorkDir, "c.txt"), "C\n", 0o644)
	var buf strings.Builder
	if err := job.Diff(&buf); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	ia := strings.Index(got, "diff --git a/a.txt b/a.txt")
	ib := strings.Index(got, "diff --git a/b.txt b/b.txt")
	ic := strings.Index(got, "diff --git a/c.txt b/c.txt")
	if ia < 0 || ib < 0 || ic < 0 || !(ia < ib && ib < ic) {
		t.Fatalf("unexpected diff order/content:\n%s", got)
	}
	if strings.Contains(got, "\\ No newline") {
		t.Fatalf("unexpected no-newline marker:\n%s", got)
	}
}

func TestDiffRejectsUnsafeBasePath(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "a.txt"), "a\n", 0o644)
	if _, err := Create(src, jobDir, Options{UseGit: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	job, err := Open(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	job.Files["../escape.txt"] = FileInfo{SHA256: strings.Repeat("0", 64), Mode: 0o644}
	var buf strings.Builder
	if err := job.Diff(&buf); err == nil {
		t.Fatal("Diff with escaping base path succeeded")
	}
}

func TestDiffUsesPristineBaseCopy(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "f.txt"), "old\n", 0o644)
	job, err := Create(src, jobDir, Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if got := readTestFile(t, filepath.Join(job.BaseDir, "f.txt")); got != "old\n" {
		t.Fatalf("base copy = %q, want %q", got, "old\n")
	}
	writeTestFile(t, filepath.Join(job.WorkDir, "f.txt"), "new\n", 0o644)
	want := "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1,1 +1,1 @@\n-old\n+new\n"

	// The source changing after Create must not affect the diff.
	writeTestFile(t, filepath.Join(src, "f.txt"), "source changed\n", 0o644)
	var buf strings.Builder
	if err := job.Diff(&buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != want {
		t.Fatalf("diff after source change =\n%q\nwant\n%q", got, want)
	}

	// Even removing the source file leaves the recorded base usable.
	if err := os.Remove(filepath.Join(src, "f.txt")); err != nil {
		t.Fatal(err)
	}
	opened, err := Open(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := opened.Diff(&buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != want {
		t.Fatalf("diff after source removal =\n%q\nwant\n%q", got, want)
	}
}

func TestDiffBaseFallback(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "f.txt"), "old\n", 0o644)
	job, err := Create(src, jobDir, Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(job.WorkDir, "f.txt"), "new\n", 0o644)
	if err := os.RemoveAll(filepath.Join(jobDir, "base")); err != nil {
		t.Fatal(err)
	}

	// With the source still matching the recorded hash the diff works.
	want := "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1,1 +1,1 @@\n-old\n+new\n"
	var buf strings.Builder
	if err := job.Diff(&buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != want {
		t.Fatalf("fallback diff =\n%q\nwant\n%q", got, want)
	}

	// Once the source no longer matches, the before side is unavailable.
	writeTestFile(t, filepath.Join(src, "f.txt"), "source changed\n", 0o644)
	buf.Reset()
	if err := job.Diff(&buf); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "base content unavailable for f.txt\n"; got != want {
		t.Fatalf("unavailable diff = %q, want %q", got, want)
	}
}

func TestChangesIgnoresBaseDir(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	jobDir := filepath.Join(root, "job")
	writeTestFile(t, filepath.Join(src, "a.txt"), "a\n", 0o644)
	job, err := Create(src, jobDir, Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	// base/ lives next to work/, so extra content there is not a change.
	writeTestFile(t, filepath.Join(job.BaseDir, "extra.txt"), "extra\n", 0o644)
	changes, err := job.Changes()
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Fatalf("changes = %v, want none", changes)
	}
}

func TestDiffGitApplyCheck(t *testing.T) {
	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "modified.txt"), []byte("old\nline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "deleted.txt"), []byte("gone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	job, err := Create(src, filepath.Join(root, "job"), Options{UseGit: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(job.WorkDir, "modified.txt"), []byte("new\nline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(job.WorkDir, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(job.WorkDir, "added.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	if err := job.Diff(&buf); err != nil {
		t.Fatal(err)
	}
	diff := buf.String()

	applyDir := filepath.Join(root, "apply")
	if err := os.MkdirAll(applyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"modified.txt", "deleted.txt"} {
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(applyDir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command(gitExe, append([]string{"-C", applyDir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	patch := filepath.Join(root, "change.patch")
	if err := os.WriteFile(patch, []byte(diff), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(gitExe, "-C", applyDir, "apply", "--check", patch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git apply --check failed: %v\n%s\npatch:\n%s", err, out, diff)
	}
}
