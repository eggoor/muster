package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eggoor/muster/internal/config"
)

func TestCheckAgentPromptDelivery(t *testing.T) {
	const errDetail = `command has no {prompt} or {prompt_file} and no "stdin": "prompt"; the brief would never reach the agent`

	tests := []struct {
		name    string
		command []string
		stdin   string
		wantErr bool
	}{
		{
			name:    "prompt argument",
			command: []string{"tool", "{prompt}"},
			wantErr: false,
		},
		{
			name:    "prompt_file embedded",
			command: []string{"tool", "--x={prompt_file}"},
			wantErr: false,
		},
		{
			name:    "dash with stdin prompt",
			command: []string{"tool", "-"},
			stdin:   "prompt",
			wantErr: false,
		},
		{
			name:    "dash without stdin",
			command: []string{"tool", "-"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDeps(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
			withDeps(t, d)

			root := t.TempDir()
			configDir := filepath.Join(root, "config")
			stateDir := filepath.Join(root, "state")
			writeProviders(t, configDir, config.File{Schema: 1, Providers: []config.Provider{
				{
					ID:           "ag",
					Kind:         "agent",
					Capabilities: []string{"code"},
					Command:      tt.command,
					Stdin:        tt.stdin,
				},
			}})

			code, out, errOut := runCLI(t, "--config-dir", configDir, "--state-dir", stateDir, "check", "ag")
			combined := out + errOut
			if tt.wantErr {
				if code == exitOK {
					t.Fatalf("exit=%d, want non-ok; out=%q err=%q", code, out, errOut)
				}
				if !strings.Contains(combined, errDetail) {
					t.Fatalf("output missing expected detail %q\nout=%q err=%q", errDetail, out, errOut)
				}
				return
			}
			if strings.Contains(combined, errDetail) {
				t.Fatalf("unexpected prompt-delivery error in output\nout=%q err=%q", out, errOut)
			}
		})
	}
}
