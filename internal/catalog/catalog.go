package catalog

import "github.com/eggoor/muster/internal/config"

// Prereq describes an executable that must be present (optionally at a minimum version).
type Prereq struct {
	Executable string
	MinVersion string
	Note       string
}

// Recipe describes one way to install a CLI.
type Recipe struct {
	OS             []string // GOOS values; empty means any
	Manager        string   // "npm" | "brew" | "winget" | "scoop"
	Argv           []string
	NeedsElevation bool
	Source         string // URL
	Checked        string // "2026-12-19"
	Note           string
}

// CLI describes a known agent CLI and how to detect, install, and template it.
type CLI struct {
	ID             string
	Name           string
	Executable     string
	VersionArgs    []string
	LoginArgs      []string // nil = no separate login
	DocsURL        string
	DataPolicyNote string
	Note           string
	Requires       []Prereq
	Recipes        []Recipe
	// Unsupported maps "GOOS/GOARCH" to why the CLI does not run there; setup
	// offers no install on those platforms.
	Unsupported map[string]string
	Template    config.Provider
}

// All returns the built-in catalog entries.
func All() []CLI {
	out := make([]CLI, len(entries))
	copy(out, entries)
	return out
}

// Get returns the catalog entry with the given id.
func Get(id string) (CLI, bool) {
	for _, c := range entries {
		if c.ID == id {
			return c, true
		}
	}
	return CLI{}, false
}

var entries = []CLI{
	{
		ID:          "opencode",
		Name:        "OpenCode",
		Executable:  "opencode",
		VersionArgs: []string{"opencode", "--version"},
		LoginArgs:   []string{"opencode", "auth", "login"},
		DocsURL:     "https://opencode.ai/docs",
		Note:        "OpenCode v2 is in preview with different package names; see https://opencode.ai/v2/install",
		Recipes: []Recipe{
			{
				Manager: "npm",
				Argv:    []string{"npm", "install", "-g", "opencode-ai"},
				Source:  "https://github.com/anomalyco/opencode",
				Checked: "2026-12-19",
			},
			{
				OS:      []string{"darwin", "linux"},
				Manager: "brew",
				Argv:    []string{"brew", "install", "anomalyco/tap/opencode"},
				Source:  "https://github.com/anomalyco/opencode",
				Checked: "2026-12-19",
			},
			{
				OS:      []string{"windows"},
				Manager: "scoop",
				Argv:    []string{"scoop", "install", "extras/opencode"},
				Source:  "https://github.com/anomalyco/opencode",
				Checked: "2026-12-19",
				Note:    "requires `scoop bucket add extras` first",
			},
		},
		Template: config.Provider{
			ID:           "opencode-iceman",
			Kind:         "agent",
			Description:  "OpenCode with the Iceman free model",
			Capabilities: []string{"code", "review", "docs", "text"},
			Strength:     4,
			Order:        10,
			Cost:         "free",
			DataPolicy:   "unknown",
			Command:      []string{"opencode", "run", "--standalone", "--auto", "-m", "{model}", "-"},
			Stdin:        "prompt",
			Model:        "opencode/iceman-free",
		},
	},
	{
		ID:          "codex",
		Name:        "Codex CLI",
		Executable:  "codex",
		VersionArgs: []string{"codex", "--version"},
		LoginArgs:   []string{"codex", "login"},
		DocsURL:     "https://github.com/openai/codex",
		Note:        "Windows support may require WSL2; check the docs",
		Recipes: []Recipe{
			{
				Manager: "npm",
				Argv:    []string{"npm", "install", "-g", "@openai/codex"},
				Source:  "https://github.com/openai/codex",
				Checked: "2026-12-19",
			},
			{
				OS:      []string{"darwin"},
				Manager: "brew",
				Argv:    []string{"brew", "install", "--cask", "codex"},
				Source:  "https://github.com/openai/codex",
				Checked: "2026-12-19",
			},
		},
		Template: config.Provider{
			ID:           "codex",
			Kind:         "agent",
			Description:  "OpenAI Codex CLI",
			Capabilities: []string{"code", "review", "docs", "text"},
			Strength:     5,
			Order:        20,
			Cost:         "paid",
			DataPolicy:   "unknown",
			Command:      []string{"codex", "exec", "--skip-git-repo-check", "-s", "workspace-write", "-m", "{model}", "-"},
			Stdin:        "prompt",
			Model:        "gpt-6-luna",
		},
	},
	{
		ID:             "gemini",
		Name:           "Gemini CLI",
		Executable:     "gemini",
		VersionArgs:    []string{"gemini", "--version"},
		LoginArgs:      nil, // uses GEMINI_API_KEY or interactive login
		DocsURL:        "https://www.geminicli.com/docs/get-started/installation",
		DataPolicyNote: "Free tier content may be used to improve Google products.",
		Requires: []Prereq{
			{Executable: "node", MinVersion: "20"},
		},
		Recipes: []Recipe{
			{
				Manager: "npm",
				Argv:    []string{"npm", "install", "-g", "@google/gemini-cli"},
				Source:  "https://www.geminicli.com/docs/get-started/installation",
				Checked: "2026-12-20",
				Note:    "Homebrew disabled its gemini-cli formula on 2026-12-18 and suggests antigravity-cli instead, a different CLI (catalog id agy)",
			},
		},
		Template: config.Provider{
			ID:           "gemini-cli",
			Kind:         "agent",
			Description:  "Google Gemini CLI",
			Capabilities: []string{"code", "review", "docs", "text"},
			Strength:     3,
			Order:        40,
			Cost:         "free",
			DataPolicy:   "trains",
			Command:      []string{"gemini", "--yolo", "--skip-trust", "-m", "{model}", "-p", "{prompt}"},
			Model:        "gemini-3.8-flash",
			Env:          map[string]string{"GEMINI_API_KEY": "secret:gemini"},
		},
	},
	{
		ID:          "copilot",
		Name:        "GitHub Copilot CLI",
		Executable:  "copilot",
		VersionArgs: []string{"copilot", "--version"},
		LoginArgs:   nil, // run `copilot` then `/login`
		DocsURL:     "https://docs.github.com/en/copilot/how-tos/copilot-cli/install-copilot-cli",
		Note:        "requires an active GitHub Copilot subscription; login by running `copilot` then `/login`",
		Unsupported: map[string]string{
			"darwin/amd64": "its Intel macOS binary, from npm and Homebrew alike, crashes at start " +
				"(dyld: unsupported thread-local, larger than 4GB); seen with 1.0.129 on 2026-12-20",
		},
		Requires: []Prereq{
			{Executable: "node", MinVersion: "22", Note: "required for npm install"},
		},
		Recipes: []Recipe{
			{
				Manager: "npm",
				Argv:    []string{"npm", "install", "-g", "@github/copilot"},
				Source:  "https://docs.github.com/en/copilot/how-tos/copilot-cli/install-copilot-cli",
				Checked: "2026-12-19",
			},
			{
				OS:      []string{"windows"},
				Manager: "winget",
				Argv:    []string{"winget", "install", "GitHub.Copilot"},
				Source:  "https://docs.github.com/en/copilot/how-tos/copilot-cli/install-copilot-cli",
				Checked: "2026-12-19",
			},
			{
				OS:      []string{"darwin", "linux"},
				Manager: "brew",
				Argv:    []string{"brew", "install", "--cask", "copilot-cli"},
				Source:  "https://docs.github.com/en/copilot/how-tos/copilot-cli/install-copilot-cli",
				Checked: "2026-12-19",
				Note:    "some GitHub doc versions show it without --cask",
			},
		},
		Template: config.Provider{
			ID:           "copilot",
			Kind:         "agent",
			Description:  "GitHub Copilot CLI",
			Capabilities: []string{"code", "review", "docs", "text"},
			Strength:     4,
			Order:        30,
			Cost:         "paid",
			DataPolicy:   "unknown",
			Command:      []string{"copilot", "--allow-all-tools", "-p", "{prompt}"},
		},
	},
	{
		ID:          "agy",
		Name:        "Google Antigravity CLI",
		Executable:  "agy",
		VersionArgs: []string{"agy", "--version"},
		LoginArgs:   []string{"agy", "login"},
		DocsURL:     "https://www.antigravity.google/docs/cli-overview",
		DataPolicyNote: "For individual accounts, free and paid, Google uses prompts, code context and responses " +
			"to improve its products and models while Enable Telemetry is on (the default); see https://antigravity.google/terms.",
		Note: "on Linux and Windows use the official installer from the docs; muster does not run piped install scripts",
		Recipes: []Recipe{
			{
				OS:      []string{"darwin"},
				Manager: "brew",
				Argv:    []string{"brew", "install", "--cask", "antigravity-cli"},
				Source:  "https://formulae.brew.sh/cask/antigravity-cli",
				Checked: "2026-12-20",
			},
		},
		Template: config.Provider{
			ID:           "agy",
			Kind:         "agent",
			Description:  "Google Antigravity CLI",
			Capabilities: []string{"code", "review", "docs", "text"},
			Strength:     3,
			Order:        50,
			Cost:         "free",
			DataPolicy:   "trains",
			Command:      []string{"agy", "--dangerously-skip-permissions", "-p", "{prompt}"},
		},
	},
}
