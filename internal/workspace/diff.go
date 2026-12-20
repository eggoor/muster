package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	diffContext    = 3
	diffMaxFile    = 2 << 20 // 2 MiB
	diffBinaryScan = 8 << 10 // first 8 KiB
)

// errBaseUnavailable reports that neither the pristine base copy nor a
// still-matching source file can provide the "before" side of a diff.
var errBaseUnavailable = errors.New("workspace: base content unavailable")

// Diff writes a unified diff for every change in the work tree versus base.
func (j *Job) Diff(w io.Writer) error {
	if w == nil {
		return errors.New("workspace: nil diff writer")
	}
	changes, err := j.Changes()
	if err != nil {
		return err
	}
	for _, ch := range changes {
		if err := j.diffChange(w, ch); err != nil {
			return err
		}
	}
	return nil
}

func (j *Job) diffChange(w io.Writer, ch Change) error {
	if err := validateRelPath(ch.Path); err != nil {
		return fmt.Errorf("workspace: refusing path %q: %w", ch.Path, err)
	}
	var oldData, newData []byte
	var err error
	var oldMode, newMode uint32
	switch ch.Kind {
	case KindAdded:
		newData, err = j.readWorkContent(ch.Path)
		if err == nil {
			fi, statErr := statEntry(filepath.Join(j.WorkDir, filepath.FromSlash(ch.Path)))
			if statErr != nil {
				err = statErr
			} else {
				newMode = fi.Mode
			}
		}
	case KindDeleted:
		oldData, err = j.readBaseContent(ch.Path)
		if err == nil {
			if old, ok := j.Files[ch.Path]; ok {
				oldMode = old.Mode
			}
		}
	case KindModified:
		oldData, err = j.readBaseContent(ch.Path)
		if err == nil {
			newData, err = j.readWorkContent(ch.Path)
		}
	default:
		return fmt.Errorf("workspace: unknown change kind %q", ch.Kind)
	}
	if err != nil {
		if errors.Is(err, errBaseUnavailable) {
			return writeString(w, fmt.Sprintf("base content unavailable for %s\n", ch.Path))
		}
		return err
	}
	if len(oldData) > diffMaxFile || len(newData) > diffMaxFile || isBinary(oldData) || isBinary(newData) {
		return writeString(w, fmt.Sprintf("Binary file %s changed\n", ch.Path))
	}
	oldLines := splitLines(oldData)
	newLines := splitLines(newData)
	ops := diffLines(oldLines, newLines)
	hunks := makeHunks(ops)
	if len(hunks) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n", ch.Path, ch.Path)
	switch ch.Kind {
	case KindAdded:
		fmt.Fprintf(&b, "new file mode %s\n", gitFileMode(newMode))
		fmt.Fprintf(&b, "--- /dev/null\n")
		fmt.Fprintf(&b, "+++ b/%s\n", ch.Path)
	case KindDeleted:
		fmt.Fprintf(&b, "deleted file mode %s\n", gitFileMode(oldMode))
		fmt.Fprintf(&b, "--- a/%s\n", ch.Path)
		fmt.Fprintf(&b, "+++ /dev/null\n")
	default:
		fmt.Fprintf(&b, "--- a/%s\n", ch.Path)
		fmt.Fprintf(&b, "+++ b/%s\n", ch.Path)
	}
	for _, h := range hunks {
		b.WriteString(hunkHeader(ops, h))
		for i := h.start; i < h.end; i++ {
			op := ops[i]
			b.WriteByte(op.kind)
			b.WriteString(op.line.text)
			b.WriteByte('\n')
			if !op.line.hasNL {
				b.WriteString("\\ No newline at end of file\n")
			}
		}
	}
	return writeString(w, b.String())
}

func gitFileMode(mode uint32) string {
	m := os.FileMode(mode)
	if m&os.ModeSymlink != 0 {
		return "120000"
	}
	if m&0111 != 0 {
		return "100755"
	}
	return "100644"
}

func writeString(w io.Writer, s string) error {
	_, err := io.WriteString(w, s)
	return err
}

func (j *Job) readWorkContent(rel string) ([]byte, error) {
	p, err := safeJoin(j.WorkDir, rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return nil, err
		}
		return []byte(target), nil
	}
	return os.ReadFile(p)
}

func (j *Job) baseDir() string {
	if j.BaseDir != "" {
		return j.BaseDir
	}
	return filepath.Join(j.Dir, "base")
}

// readBaseContent returns the pristine "before" content recorded at Create
// time. It never reads the source directory unless the job predates base
// copies and the source still matches the recorded hash.
func (j *Job) readBaseContent(rel string) ([]byte, error) {
	entry, ok := j.Files[rel]
	if !ok {
		return nil, fmt.Errorf("workspace: missing base entry for %s", rel)
	}
	p, err := safeJoin(j.baseDir(), rel)
	if err != nil {
		return nil, err
	}
	data, err := readEntryContent(p, isSymlinkMode(entry.Mode))
	if err == nil {
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// No base copy: fall back to the source file only when it is unchanged.
	sp, srcErr := safeJoin(j.Source, rel)
	if srcErr != nil {
		return nil, errBaseUnavailable
	}
	cur, srcErr := statEntry(sp)
	if srcErr != nil {
		if errors.Is(srcErr, os.ErrNotExist) {
			return nil, errBaseUnavailable
		}
		return nil, srcErr
	}
	if cur.SHA256 != entry.SHA256 {
		return nil, errBaseUnavailable
	}
	data, srcErr = readEntryContent(sp, isSymlinkMode(entry.Mode))
	if srcErr != nil {
		if errors.Is(srcErr, os.ErrNotExist) {
			return nil, errBaseUnavailable
		}
		return nil, srcErr
	}
	return data, nil
}

// readEntryContent reads a regular file or, for a symlink, its target string.
func readEntryContent(p string, symlink bool) ([]byte, error) {
	if symlink {
		target, err := os.Readlink(p)
		if err != nil {
			return nil, err
		}
		return []byte(target), nil
	}
	return os.ReadFile(p)
}

func isBinary(data []byte) bool {
	n := len(data)
	if n > diffBinaryScan {
		n = diffBinaryScan
	}
	for _, b := range data[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}

type diffLine struct {
	text  string
	hasNL bool
}

func splitLines(data []byte) []diffLine {
	if len(data) == 0 {
		return nil
	}
	var lines []diffLine
	start := 0
	for i, b := range data {
		if b == '\n' {
			lines = append(lines, diffLine{text: string(data[start:i]), hasNL: true})
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, diffLine{text: string(data[start:]), hasNL: false})
	}
	return lines
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	line diffLine
}

type hunkRange struct {
	start int // inclusive op index
	end   int // exclusive op index
}

func makeHunks(ops []diffOp) []hunkRange {
	var changed []int
	for i, op := range ops {
		if op.kind != ' ' {
			changed = append(changed, i)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	start := max(0, changed[0]-diffContext)
	end := min(len(ops), changed[0]+diffContext+1)
	var hunks []hunkRange
	for _, idx := range changed[1:] {
		ns := max(0, idx-diffContext)
		ne := min(len(ops), idx+diffContext+1)
		if ns <= end {
			if ne > end {
				end = ne
			}
			continue
		}
		hunks = append(hunks, hunkRange{start: start, end: end})
		start, end = ns, ne
	}
	hunks = append(hunks, hunkRange{start: start, end: end})
	return hunks
}

func hunkHeader(ops []diffOp, h hunkRange) string {
	oldBefore, newBefore := 0, 0
	for i := 0; i < h.start; i++ {
		switch ops[i].kind {
		case ' ':
			oldBefore++
			newBefore++
		case '-':
			oldBefore++
		case '+':
			newBefore++
		}
	}
	oldCount, newCount := 0, 0
	for i := h.start; i < h.end; i++ {
		switch ops[i].kind {
		case ' ':
			oldCount++
			newCount++
		case '-':
			oldCount++
		case '+':
			newCount++
		}
	}
	oldStart := oldBefore + 1
	if oldCount == 0 {
		oldStart = oldBefore
	}
	newStart := newBefore + 1
	if newCount == 0 {
		newStart = newBefore
	}
	return fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
}

const maxMyersD = 2000

// diffLines returns the edit script transforming a into b using Myers' O(ND)
// algorithm. For very large edit distances it falls back to replacing the
// whole range so memory stays bounded.
func diffLines(a, b []diffLine) []diffOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	trace := make([][]int32, 0, 16)
	x, y := 0, 0
	for x < n && y < m && a[x] == b[y] {
		x++
		y++
	}
	trace = append(trace, []int32{int32(x)})
	if x >= n && y >= m {
		return backtrack(a, b, trace, 0)
	}
	D := -1
	for d := 1; d <= n+m; d++ {
		if d > maxMyersD {
			return wholeReplace(a, b)
		}
		prev := trace[d-1]
		cur := make([]int32, 2*d+1)
		for k := -d; k <= d; k += 2 {
			var px int
			if k == -d || (k != d && getV(prev, d-1, k-1) < getV(prev, d-1, k+1)) {
				px = getV(prev, d-1, k+1)
			} else {
				px = getV(prev, d-1, k-1) + 1
			}
			py := px - k
			if py < 0 {
				cur[k+d] = -1
				continue
			}
			xx, yy := px, py
			for xx < n && yy < m && a[xx] == b[yy] {
				xx++
				yy++
			}
			cur[k+d] = int32(xx)
			if xx >= n && yy >= m {
				D = d
				break
			}
		}
		trace = append(trace, cur)
		if D >= 0 {
			break
		}
	}
	if D < 0 {
		return wholeReplace(a, b)
	}
	return backtrack(a, b, trace, D)
}

func getV(v []int32, d, k int) int {
	idx := k + d
	if idx < 0 || idx >= len(v) {
		return -1
	}
	return int(v[idx])
}

func backtrack(a, b []diffLine, trace [][]int32, D int) []diffOp {
	var rev []diffOp
	x, y := len(a), len(b)
	for d := D; d > 0; d-- {
		prev := trace[d-1]
		k := x - y
		var prevK int
		if k == -d || (k != d && getV(prev, d-1, k-1) < getV(prev, d-1, k+1)) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := getV(prev, d-1, prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, diffOp{kind: ' ', line: a[x-1]})
			x--
			y--
		}
		if x == prevX {
			rev = append(rev, diffOp{kind: '+', line: b[y-1]})
			y--
		} else {
			rev = append(rev, diffOp{kind: '-', line: a[x-1]})
			x--
		}
	}
	for x > 0 && y > 0 {
		rev = append(rev, diffOp{kind: ' ', line: a[x-1]})
		x--
		y--
	}
	for x > 0 {
		rev = append(rev, diffOp{kind: '-', line: a[x-1]})
		x--
	}
	for y > 0 {
		rev = append(rev, diffOp{kind: '+', line: b[y-1]})
		y--
	}
	ops := make([]diffOp, len(rev))
	for i := range rev {
		ops[len(rev)-1-i] = rev[i]
	}
	return ops
}

func wholeReplace(a, b []diffLine) []diffOp {
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, l := range a {
		ops = append(ops, diffOp{kind: '-', line: l})
	}
	for _, l := range b {
		ops = append(ops, diffOp{kind: '+', line: l})
	}
	return ops
}
