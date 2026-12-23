package worker

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// show prints an action as "kind key=value ...: line|line".
func show(a action) string {
	s := a.kind
	for _, k := range slices.Sorted(maps.Keys(a.attrs)) {
		s += fmt.Sprintf(" %s=%s", k, a.attrs[k])
	}
	if a.body != nil {
		s += ": " + strings.Join(a.body, "|")
	}
	return s
}

func TestParse(t *testing.T) {
	tests := []struct {
		name, reply string
		want        []string
		unclosed    string
	}{
		{"single tags", "First I look.\n<read path=\"a.go\"/>\n  <read path='b.go' lines=\"3-9\" />\nThanks.",
			[]string{"read path=a.go", "read lines=3-9 path=b.go"}, ""},
		{"several on a line", `<read path="a.go"/> <read path="b.go"></read>` + "\n" + `<list/><delete path="c"/>`,
			[]string{"read path=a.go", "read path=b.go", "list", "delete path=c"}, ""},
		{"prose about tags", "I could use `<delete path=\"x\"/>` here.\nThen I am <done> with it.", nil, ""},
		{"unknown and malformed tags", "<div>\n<read path=a.go/>\n<reader path=\"a\"/>\n<read", nil, ""},
		{"attribute escapes", `<search pattern="say \"hi\" &lt;b&gt; \w+"/>`,
			[]string{`search pattern=say "hi" <b> \w+`}, ""},
		{"bodies keep their lines", "<write path=\"a.go\">\npackage a\n\n\tx <read path=\"no\"/>\n<read path=\"no\"/>\n</write>\n<done>\nok\n</done>",
			[]string{"write path=a.go: package a||\tx <read path=\"no\"/>|<read path=\"no\"/>", "done: ok"}, ""},
		{"text next to the tags", "<write path=\"a\">one\ntwo</write>\n<done>All good.</done>",
			[]string{"write path=a: one|two", "done: All good."}, ""},
		{"code fence around actions", "```xml\n<read path=\"a\"/>\n```", []string{"read path=a"}, ""},
		{"windows line ends", "<write path=\"a\">\r\none\r\n</write>\r\n", []string{"write path=a: one"}, ""},
		{"empty file", "<write path=\"a\"/>\n<write path=\"b\">\n</write>", []string{"write path=a", "write path=b"}, ""},
		{"cut off in an edit", "<read path=\"a\"/>\n<edit path=\"b\">\n<old>\nx", []string{"read path=a"}, "edit b"},
		{"cut off in a second pair", "<edit path=\"a\">\n<old>\nx\n</old>\n<new>\n</new>\n<old>\ny", nil, "edit a"},
		{"edit with a wrong closing tag", "<edit path=\"a\">\n<old>\nx\n</old>\n<new>\n</done>\n</new>\n</done>\n<read path=\"b\"/>",
			[]string{"edit path=a: <old>|x|</old>|<new>|</done>|</new>", "read path=b"}, ""},
		{"edits without closing tags", "<edit path=\"a\">\n<old>x</old>\n<new>y</new>\n\n<old>\nz\n</old>\n<new>\n</new>\n<edit path=\"b\">\n<old>v</old>\n<new>w</new>",
			[]string{"edit path=a: <old>x</old>|<new>y</new>||<old>|z|</old>|<new>|</new>", "edit path=b: <old>v</old>|<new>w</new>"}, ""},
		{"tool calls", "Let me look.<tool_call>\n<function=read>\n<parameter=path>\na.go\n</parameter>\n<parameter=lines>\n1-9\n</parameter>\n</function>\n</tool_call>\n" +
			"<function=search><parameter=pattern>a \"b\" <c></parameter></function>",
			[]string{"read lines=1-9 path=a.go", `search pattern=a "b" <c>`}, ""},
		{"tool calls with a body", "<function=edit>\n<parameter=path>a</parameter>\n<parameter=old>\n  x\n</parameter>\n<parameter=new>\n  y\n</parameter>\n</function>\n" +
			"<function=write>\n<parameter=path>\nb\n</parameter>\n<parameter=content>\n\n  z\n</parameter>\n</function>",
			[]string{"edit path=a: <old>|  x|</old>|<new>|  y|</new>", "write path=b: |  z"}, ""},
		{"tool calls of another kind", "Look:<tool_call>read<arg_key>path</arg_key><arg_value>a</arg_value></tool_call><tool_call>write\n<arg_key>path</arg_key>\n<arg_value>b</arg_value>\n<arg_key>content</arg_key>\n<arg_value>\nx\n  y\n</arg_value>\n</tool_call>",
			[]string{"read path=a", "write path=b: x|  y"}, ""},
		{"tool call as file content", "<write path=\"a.md\">\n<function=read>\n<parameter=path>b</parameter>\n</function>\n</write>",
			[]string{"write path=a.md: <function=read>|<parameter=path>b</parameter>|</function>"}, ""},
		{"half a tool call", "<tool_call>\n<function=edit path=\"a\">\n<old>\nx\n</old>\n<new>\n</new>\n</parameter>\n</function>\n</tool_call>",
			[]string{"edit path=a: <old>|x|</old>|<new>|</new>|</parameter>|</function>|</tool_call>"}, ""},
		{"report without closing tag", "<done>\nI changed a.go.\nBye", []string{"done: I changed a.go.|Bye"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actions, unclosed := parse(tt.reply)
			var got []string
			for _, a := range actions {
				got = append(got, show(a))
			}
			if !slices.Equal(got, tt.want) || unclosed != tt.unclosed {
				t.Fatalf("parse = %q, unclosed %q\nwant    %q, unclosed %q", got, unclosed, tt.want, tt.unclosed)
			}
		})
	}
}

func TestWithoutThinking(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"none", "<read path=\"a\"/>", "<read path=\"a\"/>"},
		{"block", "<think>\nmaybe\n<delete path=\"a\"/>\n</think>\n<done>x</done>", "\n<done>x</done>"},
		{"one line", "<think>hm</think><done>x</done>", "<done>x</done>"},
		{"opening tag missing", "maybe\n<delete path=\"a\"/>\n</think>\n<done>x</done>", "\n<done>x</done>"},
		{"never ends", "<think>\n<delete path=\"a\"/>", ""},
		{"only mentioned", "The tag </think> ends it.\n<done>x</done>", "The tag </think> ends it.\n<done>x</done>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withoutThinking(tt.in); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAsksIn(t *testing.T) {
	reply, _ := parse(`<read path="b" lines="1-5"/>`)
	var got []string
	for _, a := range asksIn("First.<read path=\"a\"/>Hm: <read path=\"./a\" lines=\"1-9\"/>\n<search pattern=\"x\"/> or <read path=\"b\"/><search pattern=\"y\"/> then <delete path=\"a\"/> or <read path=", reply) {
		got = append(got, show(a))
	}
	if want := []string{"read path=a", "search pattern=x", "search pattern=y"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestEdits(t *testing.T) {
	const file = "one\n\ttwo\nthree\n\ttwo\nfour\n"
	edit := func(texts ...string) string {
		var b strings.Builder
		for i := 0; i < len(texts); i += 2 {
			fmt.Fprintf(&b, "<old>\n%s</old>\n<new>\n%s</new>\n", texts[i], texts[i+1])
		}
		return b.String()
	}
	tests := []struct {
		name, file, body string
		want             string
		wantErr          string
	}{
		{"replace a line", file, edit("three\n", "THREE\n3\n"), "one\n\ttwo\nTHREE\n3\n\ttwo\nfour\n", ""},
		{"on one line", file, "<old>three</old>\n<new>3</new>", "one\n\ttwo\n3\n\ttwo\nfour\n", ""},
		{"several pairs", file, edit("one\n", "1\n", "four\n", "4\n"), "1\n\ttwo\nthree\n\ttwo\n4\n", ""},
		{"later pair sees earlier one", file, edit("one\n", "uno\n", "uno\n", "eins\n"), "eins\n\ttwo\nthree\n\ttwo\nfour\n", ""},
		{"delete lines", file, edit("three\n\ttwo\n", ""), "one\n\ttwo\nfour\n", ""},
		{"no newline at the end", "a\nb", edit("b\n", "c\n"), "a\nc", ""},
		{"trailing white space differs", "a  \nb\n", edit("a\n", "c\n"), "c\nb\n", ""},
		{"indented too little", "if a:\n    if b:\n        c()\n", edit("if b:\n    c()\n", "if b:\n\n    d()\ne()\n"), "if a:\n    if b:\n\n        d()\n    e()\n", ""},
		{"indented too much", "\tx {\n\t\ty\n\t}\n", edit("\t\tx {\n\t\t\ty\n", "\t\tx {\n\t\t\tz\n"), "\tx {\n\t\tz\n\t}\n", ""},
		{"indentation wrong here and there", "a:\n    b\n", edit("a:\n  b\n", "c\n"), "", "not in the file"},
		{"right text at two depths", "a\n  b\n    b\n", edit("b\n", "c\n"), "", "occur 2 times"},
		{"new lines cannot follow", "a\nb\n", edit("  a\n  b\n", "  a\nb2\n"), "", "not in the file"},
		{"empty file", "", edit("", "a\nb\n"), "a\nb\n", ""},
		{"not found", file, edit("five\n", "5\n"), "", "pair 1: the old lines are not in the file"},
		{"not unique", file, edit("\ttwo\n", "2\n"), "", "pair 1: the old lines occur 2 times"},
		{"second pair fails", file, edit("one\n", "1\n", "five\n", "5\n"), "", "pair 2: the old lines are not in the file"},
		{"no old lines", file, edit("", "x\n"), "", "pair 1: <old> is empty"},
		{"no pairs", file, "just text\n", "", "no pair of <old> and <new>"},
		{"old does not end", file, "<old>\none\n<new>\n1\n</new>\n", "", "pair 1 has no </old>"},
		{"nothing new", file, "<old>\none\n</old>\n", "", "pair 1 has no <new>"},
		{"new does not end", file, "<old>\none\n</old>\n<new>\n1\n</file>\n", "", "pair 1 has no </new>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pairs, err := parsePairs(strings.Split(tt.body, "\n"))
			got := ""
			if err == nil {
				got, err = applyPairs(tt.file, pairs)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}
