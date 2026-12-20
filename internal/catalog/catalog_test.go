package catalog

import (
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
)

func TestAllAndGet(t *testing.T) {
	all := All()
	if len(all) != 5 {
		t.Fatalf("len(All()) = %d, want 5", len(all))
	}
	ids := make([]string, 0, len(all))
	for _, c := range all {
		ids = append(ids, c.ID)
	}
	want := []string{"opencode", "codex", "gemini", "copilot", "agy"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	for _, id := range want {
		c, ok := Get(id)
		if !ok {
			t.Fatalf("Get(%q) not found", id)
		}
		if c.ID != id {
			t.Fatalf("Get(%q).ID = %q", id, c.ID)
		}
	}
	if _, ok := Get("nope"); ok {
		t.Fatal("Get(nope) should not be found")
	}
}

func TestTemplatesValidateAndRecipesHaveSourceAndChecked(t *testing.T) {
	all := All()
	cat := config.Catalog{}
	for _, c := range all {
		// Validate template as a provider in a catalog.
		cat.Providers = append(cat.Providers, c.Template)

		if c.Executable == "" {
			t.Errorf("%s: missing executable", c.ID)
		}
		if len(c.VersionArgs) == 0 || c.VersionArgs[0] != c.Executable {
			t.Errorf("%s: version args should start with executable, got %v", c.ID, c.VersionArgs)
		}
		if c.DocsURL == "" || !strings.HasPrefix(c.DocsURL, "https://") {
			t.Errorf("%s: missing/invalid docs url %q", c.ID, c.DocsURL)
		}
		if len(c.Recipes) == 0 {
			t.Errorf("%s: no recipes", c.ID)
		}
		seenManager := map[string]bool{}
		for i, r := range c.Recipes {
			if r.Manager == "" {
				t.Errorf("%s recipe[%d]: missing manager", c.ID, i)
			}
			switch r.Manager {
			case "npm", "brew", "winget", "scoop":
			default:
				t.Errorf("%s recipe[%d]: unknown manager %q", c.ID, i, r.Manager)
			}
			if len(r.Argv) == 0 {
				t.Errorf("%s recipe[%d]: missing argv", c.ID, i)
			}
			if r.Source == "" || !strings.HasPrefix(r.Source, "https://") {
				t.Errorf("%s recipe[%d]: missing/invalid source %q", c.ID, i, r.Source)
			}
			if _, err := time.Parse("2006-01-02", r.Checked); err != nil {
				t.Errorf("%s recipe[%d]: checked = %q, want a YYYY-MM-DD date", c.ID, i, r.Checked)
			}
			for _, osname := range r.OS {
				switch osname {
				case "darwin", "linux", "windows", "freebsd":
				default:
					t.Errorf("%s recipe[%d]: unknown OS %q", c.ID, i, osname)
				}
			}
			// No script-pipe-to-shell recipes.
			for j, arg := range r.Argv {
				lower := strings.ToLower(arg)
				if strings.Contains(lower, "curl") && j+1 < len(r.Argv) {
					// heuristic: not a pipe recipe; our data has no curl.
				}
				if arg == "|" || arg == "sh" || arg == "bash" || arg == "powershell" {
					// standalone shell tokens in argv are suspicious in this context
					// (our recipes should not invoke shells).
					t.Errorf("%s recipe[%d]: suspicious shell token %q in argv %v", c.ID, i, arg, r.Argv)
				}
			}
			joined := strings.Join(r.Argv, " ")
			if strings.Contains(joined, "| sh") || strings.Contains(joined, "| bash") || strings.Contains(joined, "iwr ") {
				t.Errorf("%s recipe[%d]: looks like a piped install: %v", c.ID, i, r.Argv)
			}
			_ = seenManager
		}
	}

	for _, c := range all {
		for platform, why := range c.Unsupported {
			goos, goarch, ok := strings.Cut(platform, "/")
			if !ok || why == "" {
				t.Errorf("%s: unsupported %q needs GOOS/GOARCH and a reason (%q)", c.ID, platform, why)
			}
			switch goos {
			case "darwin", "linux", "windows", "freebsd":
			default:
				t.Errorf("%s: unsupported %q: unknown OS", c.ID, platform)
			}
			switch goarch {
			case "amd64", "arm64":
			default:
				t.Errorf("%s: unsupported %q: unknown arch", c.ID, platform)
			}
		}
	}
	if cop, _ := Get("copilot"); cop.Unsupported["darwin/amd64"] == "" {
		t.Error("copilot should be unsupported on darwin/amd64")
	}

	problems := config.Validate(cat)
	for _, p := range problems {
		if p.Severity == "error" {
			t.Errorf("template validation error: %+v", p)
		}
	}
}

func TestSpecificEntries(t *testing.T) {
	op, ok := Get("opencode")
	if !ok {
		t.Fatal("missing opencode")
	}
	if op.Template.Model != "opencode/iceman-free" {
		t.Fatalf("opencode model = %q", op.Template.Model)
	}
	if len(op.Recipes) != 3 {
		t.Fatalf("opencode recipes = %d", len(op.Recipes))
	}

	gem, _ := Get("gemini")
	if gem.DataPolicyNote == "" {
		t.Fatal("gemini data policy note missing")
	}
	if len(gem.Requires) != 1 || gem.Requires[0].Executable != "node" || gem.Requires[0].MinVersion != "20" {
		t.Fatalf("gemini requires: %+v", gem.Requires)
	}
	if gem.Template.Env["GEMINI_API_KEY"] != "secret:gemini" {
		t.Fatalf("gemini env: %+v", gem.Template.Env)
	}
	if gem.LoginArgs != nil {
		t.Fatalf("gemini login args should be nil: %v", gem.LoginArgs)
	}

	cop, _ := Get("copilot")
	if cop.LoginArgs != nil {
		t.Fatalf("copilot login args should be nil")
	}
	if len(cop.Requires) != 1 || cop.Requires[0].MinVersion != "22" {
		t.Fatalf("copilot requires: %+v", cop.Requires)
	}

	agy, ok := Get("agy")
	if !ok {
		t.Fatal("missing agy")
	}
	if agy.Template.DataPolicy != "trains" || agy.Template.Cost != "free" || agy.DataPolicyNote == "" {
		t.Fatalf("agy policy: cost %q data %q note %q", agy.Template.Cost, agy.Template.DataPolicy, agy.DataPolicyNote)
	}
	if strings.Join(agy.LoginArgs, " ") != "agy login" {
		t.Fatalf("agy login args = %v", agy.LoginArgs)
	}
	if got := strings.Join(agy.Template.Command, " "); got != "agy --dangerously-skip-permissions -p {prompt}" {
		t.Fatalf("agy command = %q", got)
	}
	if len(agy.Recipes) != 1 || strings.Join(agy.Recipes[0].Argv, " ") != "brew install --cask antigravity-cli" {
		t.Fatalf("agy recipes = %+v", agy.Recipes)
	}

	cod, _ := Get("codex")
	if cod.Template.Cost != "paid" {
		t.Fatalf("codex cost = %q", cod.Template.Cost)
	}
}
