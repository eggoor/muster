package cli

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"strings"
)

const overview = `muster hands coding and text tasks to the AI tools you already have: agent CLIs
such as OpenCode, Codex, Gemini CLI and Copilot, and free OpenAI-compatible APIs.
It picks a provider you allow that is available, falls back when one hits its limit,
and runs agent jobs on a copy of your repository, so nothing changes until you take it.

Get started:
  muster setup                                   write the provider catalog, find agent CLIs
  muster secret set ID                           store a provider's API key
  muster check --deep ID                         test that a provider answers

Typical job:
  muster run --auto --repo . --brief task.md     an agent works on a copy of the repo
  muster diff JOB                                review its changes
  muster take JOB                                apply them to the repo
  muster run --auto --kind api --brief q.md      ask a free API instead
`

func printUsage(w io.Writer) {
	fmt.Fprint(w, overview)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage: muster [--json] [--config-dir DIR] [--state-dir DIR] COMMAND [args]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	tw := newTable(w)
	for _, c := range commandSpecs() {
		fmt.Fprintf(tw, "  %s\t%s\n", c.name, c.summary)
	}
	_ = tw.Flush()
	fmt.Fprintln(w)
	fmt.Fprintln(w, `Run "muster help COMMAND" (or "muster COMMAND --help") for a command's flags.`)
	fmt.Fprintln(w, "Docs: README.md and docs/ in the muster repository.")
}

// printCommandHelp prints a command's synopsis, description and flags. The
// flags come from the command's own flag set: it is run with -h and a
// helpOut writer, so the list cannot drift from the code.
func printCommandHelp(w io.Writer, c commandSpec) {
	fmt.Fprintf(w, "muster %s: %s\n\nUsage: %s\n", c.name, c.summary, c.usage)
	if c.about != "" {
		fmt.Fprintf(w, "\n%s\n", c.about)
	}
	var flags bytes.Buffer
	if c.name != "help" && c.name != "secret" {
		c.run([]string{"-h"}, globalOptions{helpOut: &flags}, cliDeps, strings.NewReader(""), io.Discard, io.Discard)
	}
	if flags.Len() > 0 {
		fmt.Fprintf(w, "\nFlags:\n%s", flags.String())
	}
}

// printFlags lists a flag set's own flags, leaving out the global ones.
func printFlags(w io.Writer, fs *flag.FlagSet) {
	if w == nil {
		return
	}
	tw := newTable(w)
	fs.VisitAll(func(f *flag.Flag) {
		switch f.Name {
		case "json", "config-dir", "state-dir":
			return
		}
		name, usage := flag.UnquoteUsage(f)
		left := "--" + f.Name
		if len(f.Name) == 1 {
			left = "-" + f.Name
		}
		if name != "" {
			left += " " + name
		}
		fmt.Fprintf(tw, "  %s\t%s\n", left, usage)
	})
	_ = tw.Flush()
}

// wantsHelp reports whether a command's arguments ask for help.
func wantsHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "--help", "-help":
			return true
		}
	}
	return false
}
