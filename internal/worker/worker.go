// Package worker is muster's built-in agent: it lets a chat model behind an
// OpenAI-compatible API do an agent job. The model answers with actions in
// plain text (read, search, edit, ...), the worker carries them out on the
// job's copy of the repository and sends back the results, until the model
// reports that it is done. This needs no tool-calling support from the
// provider, runs no commands, and lets one request carry many actions, because
// free quotas are counted in requests.
package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/eggoor/muster/internal/api"
	"github.com/eggoor/muster/internal/limits"
	"github.com/eggoor/muster/internal/workspace"
)

const (
	// maxRequests bounds a job, so that one job cannot use up a day's quota.
	maxRequests = 20
	// maxNoAction is how many replies in a row may lack an action.
	maxNoAction = 3
	// minReport is the length in characters below which a report is none. Some
	// models end every reply with <done> and a word like "continue".
	minReport = 20
	// maxConversation is the size in bytes above which old results are dropped,
	// if the provider does not refuse a smaller one.
	maxConversation = 400 << 10
)

// droppedResults replaces results that were dropped from the conversation.
const droppedResults = "(Results removed to save space. Read a file again if you need it.)"

// Chat sends a conversation, which ends with a user message, to a model.
type Chat func(ctx context.Context, system string, conversation []api.Message) (api.Response, error)

// Session is the conversation of one job. It is not tied to a provider: when
// one hits its limit, another can go on, seeing everything done so far.
type Session struct {
	files    *files
	log      io.Writer
	task     string        // the briefing without file contents
	messages []api.Message // user and assistant in turn; the first is the briefing
	requests int
	doubted  bool // a report that came without a change was sent back once
}

// Start prepares a session that does the brief in job's work tree. The log
// receives the model's replies and what was done with them.
func Start(job *workspace.Job, brief string, log io.Writer) (*Session, error) {
	f, err := openFiles(job)
	if err != nil {
		return nil, err
	}
	task, contents, err := f.briefing(brief)
	if err != nil {
		_ = f.close()
		return nil, err
	}
	return &Session{files: f, log: log, task: task, messages: []api.Message{{Role: "user", Content: task + contents}}}, nil
}

// Close releases the work tree.
func (s *Session) Close() error { return s.files.close() }

// Run goes on with the job until the model reports that it is done, and returns
// the report. An error from chat is returned unchanged; calling Run again, with
// the same or another chat, resumes the job.
func (s *Session) Run(ctx context.Context, chat Chat) (string, error) {
	noAction := 0
	for s.requests < maxRequests {
		s.shrink(maxConversation)
		resp, err := chat(ctx, instructions, s.messages)
		if tooLarge(err) && s.shrink(0) {
			fmt.Fprintln(s.log, "\n=== request too large, trying again without the file contents sent earlier")
			continue
		}
		if err != nil {
			return "", err
		}
		s.requests++
		reply := strings.TrimSpace(withoutThinking(resp.Text))
		fmt.Fprintf(s.log, "\n--- reply %d (%d tokens in, %d out)\n%s\n", s.requests, resp.PromptTokens, resp.CompletionTokens, reply)

		actions, unclosed := parse(reply)
		results, report, done := s.perform(actions)
		if done {
			return report, nil
		}
		if unclosed == "" && !slices.ContainsFunc(actions, func(a action) bool { return !a.asks() }) {
			results = append(results, s.answer(asksIn(resp.Reasoning, actions))...)
		}
		refused := len(actions) == 1 && actions[0].kind == "done" // a report and nothing else
		if noAction++; unclosed != "" || len(results) > 0 && !refused {
			noAction = 0
		}
		if noAction == maxNoAction {
			if resp.CutOff() {
				return "", errors.New("the model reached its output token limit before it answered; raise api.max_output_tokens")
			}
			return "", fmt.Errorf("the model sent no usable action in %d replies in a row", maxNoAction)
		}
		next := s.feedback(reply, results, unclosed, resp.CutOff())
		if reply == "" {
			// Providers refuse an empty message, and models imitate a made-up one.
			s.messages[len(s.messages)-1].Content += "\n\n" + next
			continue
		}
		s.messages = append(s.messages, api.Message{Role: "assistant", Content: reply}, api.Message{Role: "user", Content: next})
	}
	return "", fmt.Errorf("stopped after %d requests without finishing", maxRequests)
}

// perform carries out the actions in order. The job is done when the model
// reports so in a reply that neither failed at something nor asked for
// information.
func (s *Session) perform(actions []action) (results []string, report string, done bool) {
	room := maxResults
	add := func(r result) {
		room -= len(r.text)
		results = append(results, r.text)
		fmt.Fprintf(s.log, "* %s\n", r.note)
	}
	open, changed := false, false
	var stale []string // files of which the model has a wrong idea
	for _, a := range actions {
		if a.kind == "done" {
			report, done = strings.TrimSpace(strings.Join(a.body, "\n")), true
			continue
		}
		r, err := s.files.do(a, room)
		if err != nil {
			r.note = fmt.Sprintf("%s: FAILED: %v", a, err)
			r.text = r.note
			if errors.Is(err, errNoMatch) && !slices.Contains(stale, a.path()) {
				stale = append(stale, a.path())
			}
		}
		open = open || err != nil || a.asks()
		changed = changed || err == nil && !a.asks()
		add(r)
	}
	for _, name := range stale {
		if r, ok := s.files.unasked(name, room); ok {
			add(r) // saves the request to ask for it
		}
	}
	switch {
	case !done:
	case open:
		done = false
		results = append(results, "Your <done> does not count yet: an action failed or asked for information. See the results above.")
	case utf8.RuneCountInString(report) < minReport:
		done = false
		results = append(results, "Your <done> does not count, because it holds no report. It ends the whole job: send it when no part of the task is missing, and say in it what you changed.")
	case !changed && !s.doubted && s.requests < maxRequests:
		// Some models report edits that they planned but never sent.
		done, s.doubted = false, true
		results = append(results, fmt.Sprintf("Before the job ends, compare your report with the files that really changed: %s. An edit you planned but did not send is not among them. If one is missing, send it now. If not, send <done> with your report again.", s.files.changed()))
	}
	return results, report, done
}

// answer carries out what a model asked for while it was thinking.
func (s *Session) answer(asks []action) (results []string) {
	room := maxResults
	for _, a := range asks {
		r, err := s.files.do(a, room)
		if err != nil {
			continue // it may only have been considered
		}
		if len(results) == 0 {
			results = append(results, "You asked for this while thinking:")
		}
		room -= len(r.text)
		results = append(results, r.text)
		fmt.Fprintf(s.log, "* %s (asked for while thinking)\n", r.note)
	}
	return results
}

// feedback is the message that answers a reply.
func (s *Session) feedback(reply string, results []string, unclosed string, cut bool) string {
	parts := results
	switch {
	case unclosed != "":
		parts = append(parts, fmt.Sprintf("Your reply ended inside %q, before the closing tag, so that action was not carried out. Send it again. If it is long, write a first part and add the rest with edits.", unclosed))
	case len(results) == 0 && cut:
		parts = append(parts, "Your reply reached the output limit before any action. Think briefly, then answer with actions.")
	case len(results) == 0 && reply == "":
		parts = append(parts, "Your reply was empty. Actions you write while thinking are not carried out: write them in the reply itself, as plain text, for example <read path=\"README.md\"/>.")
	case len(results) == 0:
		parts = append(parts, "There was no action in your reply. Write actions as plain text, not as tool calls, with each tag at the start of a line, for example <read path=\"README.md\"/>.")
	case cut:
		parts = append(parts, "Your reply reached the output limit. The actions above were carried out; send what is missing.")
	}
	if left := maxRequests - s.requests; left == 1 {
		parts = append(parts, "This is your last reply: send any remaining edits together with <done>.")
	} else {
		parts = append(parts, fmt.Sprintf("%d replies left. Go on with what the task still needs. If nothing is missing, finish with <done> and your report.", left))
	}
	return strings.Join(parts, "\n\n")
}

// shrink empties the oldest results, then the file contents in the briefing,
// until the conversation has at most limit bytes. The latest results and the
// model's replies stay. It reports whether that removed anything.
func (s *Session) shrink(limit int) (shrunk bool) {
	size := 0
	for _, m := range s.messages {
		size += len(m.Content)
	}
	empty := func(i int, rest string) {
		if saved := len(s.messages[i].Content) - len(rest); size > limit && saved > 0 {
			s.messages[i].Content = rest
			size -= saved
			shrunk = true
		}
	}
	for i := 2; i < len(s.messages)-1; i += 2 {
		empty(i, droppedResults)
	}
	if len(s.messages) > 1 {
		empty(0, s.task+"\n"+droppedResults)
	}
	return shrunk
}

func tooLarge(err error) bool {
	var he *api.HTTPError
	return errors.As(err, &he) && limits.TooLarge(he.Status, he.Body)
}
