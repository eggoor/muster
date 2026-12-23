package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/workspace"
)

// model answers with the given replies in turn and keeps what it was sent.
type model struct {
	replies []api.Response
	sent    [][]api.Message
}

func says(replies ...string) *model {
	m := &model{}
	for _, r := range replies {
		m.replies = append(m.replies, api.Response{Text: r, FinishReason: "stop"})
	}
	return m
}

func (m *model) chat(_ context.Context, system string, conversation []api.Message) (api.Response, error) {
	if system != instructions {
		return api.Response{}, errors.New("the instructions are missing")
	}
	for i, msg := range conversation {
		if want := []string{"user", "assistant"}[i%2]; msg.Role != want || msg.Content == "" {
			return api.Response{}, fmt.Errorf("message %d is %+v, want a non-empty one from %s", i, msg, want)
		}
	}
	m.sent = append(m.sent, slices.Clone(conversation))
	if len(m.sent) > len(m.replies) {
		return api.Response{}, errors.New("no reply left")
	}
	return m.replies[len(m.sent)-1], nil
}

// last returns the newest message of a request.
func (m *model) last(request int) string {
	c := m.sent[request]
	return c[len(c)-1].Content
}

func start(t *testing.T, brief string, content map[string]string) (*Session, *workspace.Job) {
	t.Helper()
	job := newJob(t, content)
	s, err := Start(job, brief, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, job
}

const report = "<done>\nI fixed what the task named.\n</done>"

const fixA = "<edit path=\"a.txt\">\n<old>\nold\n</old>\n<new>\nnew\n</new>\n</edit>\n"

func TestRunInOneRequest(t *testing.T) {
	s, _ := start(t, "Fix a.txt", map[string]string{"a.txt": "old\n"})
	m := says("On it.\n" + fixA + "<done>\nReplaced old by new.\n</done>")
	report, err := s.Run(context.Background(), m.chat)
	if err != nil || report != "Replaced old by new." {
		t.Fatalf("report = %q, %v", report, err)
	}
	if !strings.Contains(m.last(0), "--- a.txt, lines 1-1 of 1 ---\nold\n--- end of a.txt ---") {
		t.Errorf("the briefing lacks the file it names: %s", m.last(0))
	}
	if got := onDisk(t, s.files, "a.txt"); got != "new\n" {
		t.Errorf("a.txt = %q", got)
	}
}

func TestDoneMustFollowSuccess(t *testing.T) {
	s, _ := start(t, "Fix it", map[string]string{"a.txt": "old\n"})
	m := says(
		"<edit path=\"a.txt\">\n<old>\nolder\n</old>\n<new>\nnew\n</new>\n</edit>\n"+report,
		"<read path=\"a.txt\"/>\n"+report,
		fixA+"<done>continue</done>",
		"<done>\nNow a.txt is really fixed.\n</done>",
		"<done>\nNow a.txt is really fixed.\n</done>", // sent back once, see TestReportWithoutChanges
	)
	report, err := s.Run(context.Background(), m.chat)
	if err != nil || report != "Now a.txt is really fixed." {
		t.Fatalf("report = %q, %v", report, err)
	}
	for i, want := range map[int]string{1: "edit a.txt: FAILED: pair 1: the old lines are not in the file", 2: "\nold\n--- end of a.txt ---"} {
		if got := m.last(i); !strings.Contains(got, want) || !strings.Contains(got, "Your <done> does not count yet") {
			t.Errorf("request %d = %q, want %q", i, got, want)
		}
	}
	if got := m.last(3); !strings.Contains(got, "edit a.txt: ok") || !strings.Contains(got, "it holds no report") {
		t.Errorf("request 3 = %q", got)
	}
}

// A model may report edits that it never sent, or have nothing to change.
func TestReportWithoutChanges(t *testing.T) {
	tests := []struct {
		name     string
		replies  []string
		requests int
		want     string // the files named when the report is sent back
	}{
		{"the edits were forgotten", []string{report, fixA + report}, 2, "really changed: none."},
		{"some edits were forgotten", []string{"<write path=\"b.txt\">\nb\n</write>", report, fixA + report}, 3, "really changed: b.txt."},
		{"there is nothing to change", []string{report, report}, 2, "really changed: none."},
		{"the edits came with the report", []string{fixA + report}, 1, ""},
		{"no reply is left to ask again", append(slices.Repeat([]string{"<list/>"}, maxRequests-1), report), maxRequests, "This is your last reply"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := start(t, "Fix it", map[string]string{"a.txt": "old\n"})
			m := says(tt.replies...)
			if _, err := s.Run(context.Background(), m.chat); err != nil || len(m.sent) != tt.requests {
				t.Fatalf("%d requests, %v", len(m.sent), err)
			}
			if got := m.last(tt.requests - 1); !strings.Contains(got, tt.want) {
				t.Errorf("feedback = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCutOffReply(t *testing.T) {
	s, _ := start(t, "Write b.txt", map[string]string{"a.txt": "old\n"})
	m := says(fixA+"<write path=\"b.txt\">\nfirst half", "<write path=\"b.txt\">\nall\n</write>\n"+report)
	m.replies[0].FinishReason = "length"
	if _, err := s.Run(context.Background(), m.chat); err != nil {
		t.Fatal(err)
	}
	if got := m.last(1); !strings.Contains(got, "edit a.txt: ok") || !strings.Contains(got, `ended inside "write b.txt"`) {
		t.Errorf("feedback = %q", got)
	}
	if got := onDisk(t, s.files, "b.txt"); got != "all\n" {
		t.Errorf("b.txt = %q", got)
	}
}

func TestGivesUp(t *testing.T) {
	tests := []struct {
		name     string
		replies  *model
		requests int
		want     string
	}{
		{"no actions", says("Sure!", "I would edit it.", "Done."), 3, "no usable action in 3 replies"},
		{"no report", says(slices.Repeat([]string{"<done>Done.</done>"}, 5)...), 3, "no usable action in 3 replies"},
		{"only thinking", says("<think>\nhm", "", "<think>\nhm"), 3, "raise api.max_output_tokens"},
		{"empty", says("", "", "", ""), 3, "no usable action in 3 replies"},
		{"no end", says(slices.Repeat([]string{"<list/>"}, maxRequests+5)...), maxRequests, "stopped after 20 requests"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "only thinking" {
				for i := range tt.replies.replies {
					tt.replies.replies[i].FinishReason = "length"
				}
			}
			s, _ := start(t, "Do it", map[string]string{"a.txt": "old\n"})
			_, err := s.Run(context.Background(), tt.replies.chat)
			if err == nil || !strings.Contains(err.Error(), tt.want) || len(tt.replies.sent) != tt.requests {
				t.Fatalf("after %d requests: %v; want %d and %q", len(tt.replies.sent), err, tt.requests, tt.want)
			}
		})
	}
}

func TestAnotherProviderGoesOn(t *testing.T) {
	s, _ := start(t, "Fix a.txt", map[string]string{"a.txt": "old\n"})
	first := says(fixA) // then fails
	if _, err := s.Run(context.Background(), first.chat); err == nil || err.Error() != "no reply left" {
		t.Fatalf("error = %v, want the one from chat", err)
	}
	second := says(report, report)
	if _, err := s.Run(context.Background(), second.chat); err != nil {
		t.Fatal(err)
	}
	if got := second.sent[0]; len(got) != 3 || got[1].Content != strings.TrimSpace(fixA) || !strings.Contains(got[2].Content, "edit a.txt: ok") {
		t.Fatalf("second provider got %+v", got)
	}
}

func TestOldResultsAreDropped(t *testing.T) {
	line := strings.Repeat("x", 99) + "\n"
	s, _ := start(t, "Look around", map[string]string{"big.txt": strings.Repeat(line, 450)})
	read := `<read path="big.txt"/><read path="big.txt"/>`
	m := says(append(slices.Repeat([]string{read}, 7), report, report)...)
	if _, err := s.Run(context.Background(), m.chat); err != nil {
		t.Fatal(err)
	}
	end := m.sent[7]
	size := 0
	for _, msg := range end {
		size += len(msg.Content)
	}
	if size > maxConversation || !strings.HasPrefix(end[0].Content, "# Task\n\nLook around") {
		t.Errorf("conversation has %d bytes and starts with %.30q", size, end[0].Content)
	}
	if end[2].Content != droppedResults || strings.Count(end[14].Content, "--- end of") != 2 {
		t.Errorf("oldest results: %.60q, newest: %d files", end[2].Content, strings.Count(end[14].Content, "--- end of"))
	}
}

// An empty reply does not become part of the conversation, and what a model asks
// for in its reasoning only is answered too.
func TestAskingWhileThinking(t *testing.T) {
	s, _ := start(t, "Look at them", map[string]string{"a.txt": "old\n", "b.txt": "more\n"})
	m := says("", "", "<read path=\"a.txt\"/>", fixA+report)
	m.replies[1].Reasoning = "I need it.<read path=\"b.txt\"/>No answer? <read path=\"b.txt\" lines=\"1-9\"/> Like <read path=\"internal/a.go\"/>.\n<delete path=\"b.txt\"/>"
	m.replies[2].Reasoning = "Now <read path=\"a.txt\"/><list/>"
	if _, err := s.Run(context.Background(), m.chat); err != nil {
		t.Fatal(err)
	}
	if len(m.sent[2]) != 1 || !strings.Contains(m.last(1), "Your reply was empty") {
		t.Errorf("after an empty reply: %+v", m.sent[2])
	}
	const thinking = "You asked for this while thinking:\n\n"
	if got := m.last(2); !strings.Contains(got, thinking+"--- b.txt, lines 1-1 of 1 ---\nmore\n--- end of b.txt ---\n\n18 replies left") {
		t.Errorf("after a question in the reasoning: %q", got)
	}
	if got := m.last(3); !strings.HasPrefix(got, "--- a.txt, lines 1-1 of 1 ---") || !strings.Contains(got, thinking+"Files in .:") {
		t.Errorf("after questions in both: %q", got)
	}
	if got := onDisk(t, s.files, "b.txt"); got != "more\n" {
		t.Errorf("b.txt = %q", got)
	}
}

func TestFailedEditShowsTheFile(t *testing.T) {
	s, _ := start(t, "Fix them", map[string]string{"a.txt": "old\n", "big.txt": strings.Repeat("line\n", 5000)})
	wrong := strings.Replace(fixA, "old\n</old>", "older\n</old>", 1)
	m := says(wrong+wrong+strings.Replace(wrong, "a.txt", "big.txt", 1), fixA+report)
	if _, err := s.Run(context.Background(), m.chat); err != nil {
		t.Fatal(err)
	}
	got := m.last(1)
	if strings.Count(got, "FAILED: pair 1: the old lines are not in the file") != 3 || strings.Count(got, "--- a.txt, lines 1-1 of 1 ---\nold\n") != 1 || strings.Contains(got, "--- big.txt") {
		t.Errorf("feedback = %q", got)
	}
}

// A small quota may carry the first request but not the next, bigger one.
func TestTooLargeConversationIsCut(t *testing.T) {
	s, _ := start(t, "Fix a.txt", map[string]string{"a.txt": "old\n" + strings.Repeat("line\n", 1000), "b.txt": "more\n"})
	m := says(fixA+"<read path=\"b.txt\"/>", report, report)
	refused := 0
	chat := func(ctx context.Context, system string, conversation []api.Message) (api.Response, error) {
		size := 0
		for _, msg := range conversation {
			size += len(msg.Content)
		}
		if size > 5300 {
			refused++
			return api.Response{}, &api.HTTPError{Status: 413}
		}
		return m.chat(ctx, system, conversation)
	}
	if _, err := s.Run(context.Background(), chat); err != nil || refused != 1 {
		t.Fatalf("%v after %d refusals", err, refused)
	}
	got := m.sent[1]
	if !strings.HasPrefix(got[0].Content, "# Task\n\nFix a.txt\n\n# Files in the repository\n\na.txt\nb.txt\n") || !strings.HasSuffix(got[0].Content, droppedResults) ||
		got[1].Content == droppedResults || !strings.Contains(got[2].Content, "\nmore\n") {
		t.Errorf("second request = %+v", got)
	}

	// A task that does not even fit alone is for another provider.
	s, _ = start(t, "Fix a.txt", map[string]string{"a.txt": strings.Repeat("line\n", 2000)})
	if _, err := s.Run(context.Background(), chat); !tooLarge(err) || refused != 2 {
		t.Fatalf("%v after %d refusals", err, refused)
	}
}
