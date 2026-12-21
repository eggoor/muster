package browser

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

var start = func(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // reap the opener process
	return nil
}

// Open asks the OS to open url in the default browser. It returns without
// waiting for the browser to exit.
func Open(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("browser: invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("browser: unsupported URL scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return errors.New("browser: URL has no host")
	}
	name, args := openCommand(rawURL)
	return start(name, args...)
}
