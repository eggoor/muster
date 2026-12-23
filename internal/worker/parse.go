package worker

import (
	"errors"
	"fmt"
	"html"
	"path"
	"regexp"
	"slices"
	"strings"
)

// action is one thing the model asks the worker to do.
type action struct {
	kind  string
	attrs map[string]string
	body  []string // the lines between the tags
}

// path returns the file or directory the action is about.
func (a action) path() string {
	if p, ok := a.attrs["path"]; ok {
		return p
	}
	return a.attrs["file"] // a slip some models make
}

// asks reports whether the action wants information rather than a change.
func (a action) asks() bool {
	return a.kind == "read" || a.kind == "search" || a.kind == "list"
}

func (a action) String() string {
	return strings.TrimSpace(a.kind + " " + a.path())
}

// hasBody lists the actions and whether they enclose text.
var hasBody = map[string]bool{
	"read": false, "search": false, "list": false, "delete": false,
	"edit": true, "write": true, "done": true,
}

// parse finds the actions in a reply. A tag counts only at the start of a line,
// so prose may mention one, and text between actions is ignored. If the reply
// ends inside an action, that action is left out and unclosed names it; only a
// report may run to the end of the reply without its closing tag.
func parse(reply string) (actions []action, unclosed string) {
	lines := strings.Split(fromCalls(strings.ReplaceAll(reply, "\r\n", "\n")), "\n")
	for i := 0; i < len(lines); i++ {
		rest := lines[i]
		for {
			a, closed, after, ok := parseTag(rest)
			if !ok {
				break
			}
			if closed || !hasBody[a.kind] {
				actions = append(actions, a)
				rest = after // another tag may follow on the same line
				continue
			}
			var found bool
			a.body, i, found = readBody(a.kind, lines, i, after)
			if !found && a.kind != "done" {
				return actions, a.String()
			}
			actions = append(actions, a)
			break
		}
	}
	return actions, ""
}

var tagRE = regexp.MustCompile(`^\s*</?(?:function=)?(?:read|search|list|delete|edit|write|done)\b`)

// readBody collects the text from first, the rest of line i, up to the line
// that ends with the closing tag, and returns that line's index. The pairs in
// an edit show where it ends, so a wrong closing tag or none, a common slip,
// does no harm: it then ends before the next tag or with the reply.
func readBody(tag string, lines []string, i int, first string) (body []string, last int, found bool) {
	line, complete := first, false
	for start := i; ; line = lines[i] {
		if before, ok := strings.CutSuffix(strings.TrimRight(line, " \t"), "</"+tag+">"); ok {
			if strings.TrimSpace(before) != "" {
				body = append(body, before)
			}
			return body, i, true
		}
		if tag == "edit" {
			if complete && tagRE.MatchString(line) {
				return body, i - 1, true
			}
			text := strings.TrimSpace(line)
			complete = strings.HasSuffix(text, "</new>") || complete && !strings.HasPrefix(text, "<old>")
		}
		if i > start || strings.TrimSpace(line) != "" {
			body = append(body, line)
		}
		if i++; i == len(lines) {
			return body, i, complete
		}
	}
}

var attrRE = regexp.MustCompile(`^([a-z_]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')`)

// parseTag reads an action's opening tag at the start of a line. closed reports
// a tag that ends with "/>"; after is the rest of the line.
func parseTag(line string) (a action, closed bool, after string, ok bool) {
	s, isTag := strings.CutPrefix(strings.TrimLeft(line, " \t"), "<")
	if !isTag {
		return action{}, false, "", false
	}
	s = strings.TrimPrefix(s, "function=") // half a tool call, see fromCalls
	n := strings.IndexFunc(s, func(r rune) bool { return r < 'a' || r > 'z' })
	if n < 0 {
		return action{}, false, "", false
	}
	if _, known := hasBody[s[:n]]; !known {
		return action{}, false, "", false
	}
	a = action{kind: s[:n], attrs: map[string]string{}}
	for s = s[n:]; ; {
		s = strings.TrimLeft(s, " \t")
		if rest, ok := strings.CutPrefix(s, "/>"); ok {
			return a, true, rest, true
		}
		if rest, ok := strings.CutPrefix(s, ">"); ok {
			return a, false, rest, true
		}
		m := attrRE.FindStringSubmatch(s)
		if m == nil {
			return action{}, false, "", false
		}
		a.attrs[m[1]] = html.UnescapeString(strings.ReplaceAll(m[2]+m[3], `\"`, `"`))
		s = s[len(m[0]):]
	}
}

var bodyRE = regexp.MustCompile(`(?m)^\s*<(?:edit|write|done)\b`)

// callForms are the forms in which models write tool calls as text.
var callForms = []struct{ call, param *regexp.Regexp }{
	{ // Qwen Coder, Nemotron
		regexp.MustCompile(`(?s)<function=(read|search|list|delete|edit|write|done)>(.*?)</function>`),
		regexp.MustCompile(`(?s)<parameter=([a-z]+)>\n?(.*?)\n?</parameter>`),
	},
	{ // GLM
		regexp.MustCompile(`(?s)<tool_call>\s*(read|search|list|delete|edit|write|done)\s*(<arg_key>.*?)</tool_call>`),
		regexp.MustCompile(`(?s)<arg_key>([a-z]+)</arg_key>\s*<arg_value>\n?(.*?)\n?</arg_value>`),
	},
}

// fromCalls turns tool calls written as text into actions. Models trained on
// them fall back to them even when told not to.
func fromCalls(reply string) string {
	for _, form := range callForms {
		// After the start of an action with a body, a call may be file content.
		if first := form.call.FindStringIndex(reply); first != nil && !bodyRE.MatchString(reply[:first[0]]) {
			return fromCallsLike(reply, form.call, form.param)
		}
	}
	return reply
}

func fromCallsLike(reply string, callRE, paramRE *regexp.Regexp) string {
	return callRE.ReplaceAllStringFunc(reply, func(call string) string {
		m := callRE.FindStringSubmatch(call)
		tag, body := "<"+m[1], ""
		for _, p := range paramRE.FindAllStringSubmatch(m[2], -1) {
			switch name, value := p[1], p[2]; name {
			case "path", "lines", "pattern":
				tag += fmt.Sprintf(` %s="%s"`, name, html.EscapeString(strings.TrimSpace(value)))
			case "old", "new":
				body += "<" + name + ">\n" + value + "\n</" + name + ">\n"
			default:
				body += value + "\n"
			}
		}
		return "\n" + tag + ">\n" + body + "</" + m[1] + ">\n"
	})
}

// withoutThinking removes the reasoning some models put before their answer,
// which may hold tags they only thought about.
func withoutThinking(reply string) string {
	lines := strings.Split(reply, "\n")
	for i, line := range lines {
		if before, after, ok := strings.Cut(line, "</think>"); ok && (strings.TrimSpace(before) == "" || strings.HasPrefix(strings.TrimSpace(reply), "<think>")) {
			return strings.Join(append([]string{after}, lines[i+1:]...), "\n")
		}
	}
	if strings.HasPrefix(strings.TrimSpace(reply), "<think>") {
		return ""
	}
	return reply
}

var asksRE = regexp.MustCompile(`<(?:read|search|list)\b[^<>\n]*/>`)

// asksIn returns the actions in a model's reasoning that ask for information
// not asked for in the reply too. Some models (gpt-oss) write them only there
// and wait for the results. One read per file is enough, because they tend to
// repeat it with other line numbers.
func asksIn(reasoning string, reply []action) []action {
	var asks []action
	for _, tag := range asksRE.FindAllString(reasoning, -1) {
		found, _ := parse(tag)
		for _, a := range found {
			same := func(b action) bool {
				return a.kind == b.kind && path.Clean(a.path()) == path.Clean(b.path()) && a.attrs["pattern"] == b.attrs["pattern"]
			}
			if !slices.ContainsFunc(reply, same) && !slices.ContainsFunc(asks, same) {
				asks = append(asks, a)
			}
		}
	}
	return asks
}

// pair is one replacement of an edit.
type pair struct {
	old, new []string
}

// parsePairs reads the old and new lines of an edit. Text around them is
// ignored.
func parsePairs(body []string) ([]pair, error) {
	var pairs []pair
	var p pair
	want := "old"
	for i := 0; i < len(body); i++ {
		after, ok := strings.CutPrefix(strings.TrimLeft(body[i], " \t"), "<"+want+">")
		if !ok {
			continue
		}
		lines, last, found := readBody(want, body, i, after)
		if !found {
			return nil, fmt.Errorf("pair %d has no </%s>", len(pairs)+1, want)
		}
		i = last
		if want == "old" {
			p, want = pair{old: lines}, "new"
		} else {
			p.new = lines
			pairs, want = append(pairs, p), "old"
		}
	}
	if want == "new" {
		return nil, fmt.Errorf("pair %d has no <new>", len(pairs)+1)
	}
	if len(pairs) == 0 {
		return nil, errors.New("it holds no pair of <old> and <new>")
	}
	return pairs, nil
}

// applyPairs makes an edit's replacements in order. It is all or nothing: an
// error means that none was made.
func applyPairs(text string, pairs []pair) (string, error) {
	lines := strings.Split(text, "\n")
	for i, p := range pairs {
		if strings.TrimSpace(strings.Join(p.old, "")) == "" {
			if strings.TrimSpace(strings.Join(lines, "")) != "" {
				return "", fmt.Errorf("pair %d: <old> is empty; to add lines, take a line next to them as old and repeat it in new", i+1)
			}
			lines = append(slices.Clone(p.new), "")
			continue
		}
		at, put, err := place(lines, p)
		if err != nil {
			return "", fmt.Errorf("pair %d: %w", i+1, err)
		}
		lines = slices.Replace(lines, at, at+len(p.old), put...)
	}
	return strings.Join(lines, "\n"), nil
}

// place finds the one place where a pair's old lines occur, and returns it with
// the lines to put there. If necessary it disregards white space at line ends,
// and then an indentation that is wrong by the same amount on all lines.
func place(lines []string, p pair) (at int, put []string, err error) {
	exact := func(there []string) ([]string, bool) { return p.new, slices.Equal(there, p.old) }
	loose := func(there []string) ([]string, bool) { return p.new, slices.EqualFunc(there, p.old, sameText) }
	shifted := func(there []string) ([]string, bool) { return reindent(p, there) }
	for _, match := range []func([]string) ([]string, bool){exact, loose, shifted} {
		count := 0
		for i := 0; i+len(p.old) <= len(lines); i++ {
			if l, ok := match(lines[i : i+len(p.old)]); ok {
				at, put = i, l
				count++
			}
		}
		if count == 1 {
			return at, put, nil
		}
		if count > 1 {
			return 0, nil, fmt.Errorf("the old lines occur %d times; add neighbouring lines until they are unique", count)
		}
	}
	return 0, nil, errNoMatch
}

var errNoMatch = errors.New("the old lines are not in the file; copy them exactly, including the indentation")

func sameText(a, b string) bool {
	return strings.TrimRight(a, " \t\r") == strings.TrimRight(b, " \t\r")
}

// reindent returns a pair's new lines for a place whose lines equal the old
// ones once these are all indented by the same amount more, or less.
func reindent(p pair, there []string) (put []string, ok bool) {
	indent := func(s string) string { return s[:len(s)-len(strings.TrimLeft(s, " \t"))] }
	first := slices.IndexFunc(p.old, func(s string) bool { return strings.TrimSpace(s) != "" })
	is, want := indent(p.old[first]), indent(there[first])
	add, cut := "", ""
	if strings.HasSuffix(want, is) {
		add = want[:len(want)-len(is)]
	} else if cut, ok = strings.CutSuffix(is, want); !ok {
		return nil, false
	}
	shift := func(lines []string) (out []string, ok bool) {
		for _, line := range lines {
			if strings.TrimSpace(line) != "" {
				if line, ok = strings.CutPrefix(line, cut); !ok {
					return nil, false
				}
				line = add + line
			}
			out = append(out, line)
		}
		return out, true
	}
	if old, ok := shift(p.old); !ok || !slices.EqualFunc(old, there, sameText) {
		return nil, false
	}
	return shift(p.new)
}
