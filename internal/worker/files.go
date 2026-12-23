package worker

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eggoor/muster/internal/workspace"
)

// Limits on what one message to the model may carry, in bytes unless noted.
const (
	maxResults  = 96 << 10 // all results together
	maxRead     = 48 << 10 // one read
	maxNamed    = 64 << 10 // files put into the briefing
	maxUnasked  = 16 << 10 // a file sent along with a failed edit
	maxListing  = 16 << 10 // one list of files
	maxMatches  = 100      // lines found by one search
	maxLine     = 200      // one line found by a search
	maxTextFile = 4 << 20  // a file the worker opens at all
)

// files carries out actions on the job's copy of the repository. All access
// goes through an os.Root, so neither ".." nor a symlink leads out of the copy.
type files struct {
	job  *workspace.Job
	root *os.Root
	last map[string]string // the latest change to each file
}

// result is what came of an action.
type result struct {
	text string // for the model
	note string // for the log
}

func openFiles(job *workspace.Job) (*files, error) {
	root, err := os.OpenRoot(job.WorkDir)
	if err != nil {
		return nil, err
	}
	return &files{job: job, root: root, last: map[string]string{}}, nil
}

func (f *files) close() error { return f.root.Close() }

// do carries out one action. room is how many bytes its result may take.
func (f *files) do(a action, room int) (result, error) {
	name := "."
	if p := strings.TrimSpace(a.path()); (a.kind != "search" && a.kind != "list") || strings.Trim(p, "./") != "" {
		var err error
		if name, err = cleanPath(p); err != nil {
			return result{}, err
		}
	}
	if a.asks() && room < maxListing {
		return result{}, errors.New("not sent, because this message is full; ask again")
	}
	switch a.kind {
	case "read":
		return f.read(name, a.attrs["lines"], room)
	case "search":
		return f.search(a.attrs["pattern"], name)
	case "list":
		return f.list(name)
	}
	if f.job.Ignored(name) {
		return result{}, errors.New("muster does not keep changes in this folder")
	}
	change := a.kind + "\n" + strings.Join(a.body, "\n")
	if a.kind == "edit" && f.last[name] == change {
		note := "edit " + name + ": ok, this edit was already made"
		return result{text: note, note: note}, nil // some models repeat themselves
	}
	var err error
	switch a.kind {
	case "edit":
		err = f.edit(name, a.body)
	case "write":
		err = f.write(name, a.body)
	case "delete":
		err = tidy(f.root.Remove(filepath.FromSlash(name)))
	}
	if err != nil {
		return result{}, err
	}
	f.last[name] = change
	note := a.kind + " " + name + ": ok"
	return result{text: note, note: note}, nil
}

// cleanPath turns a path from the model into a slash-separated path relative to
// the root of the copy.
func cleanPath(p string) (string, error) {
	if p == "" {
		return "", errors.New(`it needs a path="..."`)
	}
	p = path.Clean(strings.ReplaceAll(p, `\`, "/"))
	if p == "." || !filepath.IsLocal(filepath.FromSlash(p)) {
		return "", errors.New("the path must be relative to the top of the repository and stay inside it")
	}
	for _, elem := range strings.Split(p, "/") {
		// Windows ignores dots and spaces at the end, and git~1 is its short name.
		if e := strings.ToLower(strings.TrimRight(elem, ". ")); e == ".git" || e == "git~1" {
			return "", errors.New("the .git folder is off limits")
		}
	}
	return p, nil
}

// tidy reduces a file system error to what the model needs to know.
func tidy(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("there is no such file")
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// load reads a text file. Windows line endings are turned into plain ones, and
// crlf says so, unless the file mixes both.
func (f *files) load(name string) (text string, crlf bool, err error) {
	info, err := f.root.Stat(filepath.FromSlash(name))
	if err != nil {
		return "", false, tidy(err)
	}
	if info.IsDir() {
		return "", false, errors.New("it is a directory")
	}
	if info.Size() > maxTextFile {
		return "", false, fmt.Errorf("it is too large (%d KB)", info.Size()>>10)
	}
	data, err := f.root.ReadFile(filepath.FromSlash(name))
	if err != nil {
		return "", false, tidy(err)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", false, errors.New("it is not a text file")
	}
	text = string(data)
	if n := strings.Count(text, "\r\n"); n > 0 && n == strings.Count(text, "\n") {
		return strings.ReplaceAll(text, "\r\n", "\n"), true, nil
	}
	return text, false, nil
}

// save writes a text file, creating its folders and keeping its mode.
func (f *files) save(name, text string, crlf bool) error {
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	if dir := path.Dir(name); dir != "." {
		if err := f.root.MkdirAll(filepath.FromSlash(dir), 0o755); err != nil {
			return tidy(err)
		}
	}
	return tidy(f.root.WriteFile(filepath.FromSlash(name), []byte(text), 0o644))
}

func (f *files) edit(name string, body []string) error {
	pairs, err := parsePairs(body)
	if err != nil {
		return err
	}
	text, crlf, err := f.load(name)
	if err != nil {
		return err
	}
	if text, err = applyPairs(text, pairs); err != nil {
		return err
	}
	return f.save(name, text, crlf)
}

func (f *files) write(name string, body []string) error {
	// Code fences around the content are a common slip, but may be meant in
	// a Markdown file.
	if n := len(body); n >= 2 && strings.HasPrefix(body[0], "```") && strings.TrimSpace(body[n-1]) == "```" &&
		!slices.Contains([]string{".md", ".markdown", ".mdx"}, strings.ToLower(path.Ext(name))) {
		body = body[1 : n-1]
	}
	text := ""
	if len(body) > 0 {
		text = strings.Join(body, "\n") + "\n"
	}
	_, crlf, err := f.load(name)
	return f.save(name, text, err == nil && crlf)
}

// read returns a file, or the lines "from-to" of it, as far as there is room.
func (f *files) read(name, lines string, room int) (result, error) {
	text, _, err := f.load(name)
	if err != nil {
		return result{}, err
	}
	if text == "" {
		return result{text: name + " is empty.", note: "read " + name + ": empty"}, nil
	}
	all := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	from, to, err := lineRange(lines, len(all))
	if err != nil {
		return result{}, err
	}
	size, end := 0, from-1
	for end < to && size+len(all[end])+1 <= min(maxRead, room) {
		size += len(all[end]) + 1
		end++
	}
	if end < from {
		return result{}, fmt.Errorf("line %d is too long to send", from)
	}
	span := fmt.Sprintf("%d-%d of %d", from, end, len(all))
	// No tags here: models mix them up with those of the actions.
	out := fmt.Sprintf("--- %s, lines %s ---\n%s\n--- end of %s ---", name, span, strings.Join(all[from-1:end], "\n"), name)
	if end < to {
		out += fmt.Sprintf("\n(Cut here. Read on with lines=\"%d-%d\".)", end+1, to)
	}
	return result{text: out, note: "read " + name + ": lines " + span}, nil
}

// unasked returns a small file that the model did not ask for but needs.
func (f *files) unasked(name string, room int) (result, bool) {
	name, err := cleanPath(name)
	if err != nil {
		return result{}, false
	}
	text, _, err := f.load(name)
	if err != nil || len(text) > min(maxUnasked, room) {
		return result{}, false
	}
	r, err := f.read(name, "", room)
	return r, err == nil
}

// changed names the files that differ from the start of the job.
func (f *files) changed() string {
	changes, err := f.job.Changes()
	if err != nil || len(changes) == 0 {
		return "none"
	}
	var names []string
	for _, c := range changes[:min(len(changes), 50)] {
		names = append(names, c.Path)
	}
	if n := len(changes) - len(names); n > 0 {
		names = append(names, fmt.Sprintf("and %d more", n))
	}
	return strings.Join(names, ", ")
}

// lineRange parses "from-to", "from-" or "from" for a file of total lines.
func lineRange(s string, total int) (from, to int, err error) {
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return 1, total, nil
	}
	first, last, isRange := strings.Cut(s, "-")
	if from, err = strconv.Atoi(first); err != nil || from < 1 {
		return 0, 0, fmt.Errorf(`lines=%q is not a range like "10-80"`, s)
	}
	switch {
	case !isRange:
		to = from
	case last == "":
		to = total
	default:
		if to, err = strconv.Atoi(last); err != nil || to < from {
			return 0, 0, fmt.Errorf(`lines=%q is not a range like "10-80"`, s)
		}
	}
	if from > total {
		return 0, 0, fmt.Errorf("the file has only %d lines", total)
	}
	return from, min(to, total), nil
}

// below returns the job's files at or below a path; "." means all of them.
func (f *files) below(name string) ([]string, error) {
	all, err := f.job.List()
	if err != nil || name == "." {
		return all, err
	}
	var out []string
	for _, file := range all {
		if file == name || strings.HasPrefix(file, name+"/") {
			out = append(out, file)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("there are no files at this path")
	}
	return out, nil
}

func (f *files) list(name string) (result, error) {
	all, err := f.below(name)
	if err != nil {
		return result{}, err
	}
	return result{
		text: fmt.Sprintf("Files in %s:\n%s", name, listing(all, maxListing)),
		note: fmt.Sprintf("list %s: %d files", name, len(all)),
	}, nil
}

func (f *files) search(pattern, name string) (result, error) {
	if pattern == "" {
		return result{}, errors.New(`it needs a pattern="..."`)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = regexp.MustCompile(regexp.QuoteMeta(pattern)) // meant literally
	}
	all, err := f.below(name)
	if err != nil {
		return result{}, err
	}
	var found []string
	more := false
files:
	for _, file := range all {
		text, _, err := f.load(file)
		if err != nil {
			continue
		}
		for i, line := range strings.Split(text, "\n") {
			if !re.MatchString(line) {
				continue
			}
			if len(found) == maxMatches {
				more = true
				break files
			}
			if len(line) > maxLine {
				line = strings.ToValidUTF8(line[:maxLine], "") + "..."
			}
			found = append(found, fmt.Sprintf("%s:%d: %s", file, i+1, line))
		}
	}
	text := fmt.Sprintf("Lines matching %q in %s:\n", pattern, name)
	switch {
	case len(found) == 0:
		text += "(none)"
	case more:
		text += strings.Join(found, "\n") + "\n(More lines match. Narrow the search to see them.)"
	default:
		text += strings.Join(found, "\n")
	}
	return result{text: text, note: fmt.Sprintf("search %q in %s: %d lines", pattern, name, len(found))}, nil
}

// briefing makes the two parts of the first message: the task with the list of
// files, and the contents of the files that the task names, which saves the
// request to ask for them.
func (f *files) briefing(brief string) (task, contents string, err error) {
	all, err := f.job.List()
	if err != nil {
		return "", "", err
	}
	task = fmt.Sprintf("# Task\n\n%s\n\n# Files in the repository\n\n%s\n", strings.TrimSpace(brief), listing(all, maxListing))
	var b strings.Builder
	room := maxNamed
	for i, name := range namedFiles(brief, all) {
		if i == 0 {
			b.WriteString("\n# Content of files the task needs\n")
		}
		info, err := f.root.Stat(filepath.FromSlash(name))
		if err != nil {
			continue
		}
		if info.Size() > int64(min(room, maxRead)) {
			fmt.Fprintf(&b, "\n(%s is not included, because it has %d KB. Read the part you need.)\n", name, info.Size()>>10)
			continue
		}
		r, err := f.read(name, "", maxRead)
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "\n%s\n", r.text)
		room -= len(r.text)
	}
	return task, b.String(), nil
}

var pathRE = regexp.MustCompile(`[\pL\pN_@+./\\-]+`)

// namedFiles returns the files the brief mentions by their path, in that order,
// after the repository's own instructions for agents.
func namedFiles(brief string, all []string) []string {
	exists := make(map[string]bool, len(all))
	for _, name := range all {
		exists[name] = true
	}
	var out []string
	for _, word := range append([]string{"AGENTS.md"}, pathRE.FindAllString(brief, -1)...) {
		name := strings.TrimPrefix(strings.TrimRight(strings.ReplaceAll(word, `\`, "/"), "."), "./")
		if exists[name] {
			out = append(out, name)
			exists[name] = false
		}
	}
	return out
}

// listing prints files one per line, or, when that takes more than limit bytes,
// the folders with the number of files in them, as deep as fits.
func listing(all []string, limit int) string {
	if len(all) == 0 {
		return "(none)"
	}
	if text := strings.Join(all, "\n"); len(text) <= limit {
		return text
	}
	for depth := 6; ; depth-- {
		var order []string
		count := map[string]int{}
		for _, name := range all {
			key := name
			if elems := strings.Split(name, "/"); len(elems) > depth {
				key = strings.Join(elems[:depth], "/") + "/"
			} else if len(elems) > 1 {
				key = path.Dir(name) + "/"
			}
			if count[key]++; count[key] == 1 {
				order = append(order, key)
			}
		}
		var b strings.Builder
		b.WriteString("(Too many files to list; folders are shown with their number of files.)\n")
		for _, key := range order {
			line := key + "\n"
			if strings.HasSuffix(key, "/") {
				line = fmt.Sprintf("%s (%d files)\n", key, count[key])
			}
			if depth == 1 && b.Len()+len(line) > limit {
				b.WriteString("(and more)\n")
				break
			}
			b.WriteString(line)
		}
		if b.Len() <= limit || depth == 1 {
			return strings.TrimSuffix(b.String(), "\n")
		}
	}
}
