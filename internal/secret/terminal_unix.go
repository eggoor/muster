//go:build !windows

package secret

import (
	"os"
	"os/exec"
)

func disableEcho(f *os.File) (func() error, error) {
	// Use stty as specified. Connect to the provided terminal.
	if err := runStty(f, "-echo"); err != nil {
		return func() error { return nil }, err
	}
	return func() error {
		return runStty(f, "echo")
	}, nil
}

func runStty(f *os.File, arg string) error {
	cmd := exec.Command("stty", arg)
	cmd.Stdin = f
	// stty may write to stderr on some systems; don't capture secret-related output.
	// But we don't want to pollute stdout either.
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run()
}
