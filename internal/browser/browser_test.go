package browser

import (
	"errors"
	"testing"
)

type startCall struct {
	name string
	args []string
}

func TestOpenValid(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "http", url: "http://example.com"},
		{name: "https", url: "https://example.com"},
		{name: "https with query and ampersand", url: "https://example.com/path?a=1&b=2&c=3"},
		{name: "http with port and path", url: "http://localhost:8080/foo?bar=baz&q=1&x=2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []startCall
			old := start
			start = func(name string, args ...string) error {
				calls = append(calls, startCall{name: name, args: append([]string{}, args...)})
				return nil
			}
			t.Cleanup(func() { start = old })

			if err := Open(tt.url); err != nil {
				t.Fatalf("Open(%q) returned unexpected error: %v", tt.url, err)
			}
			if len(calls) != 1 {
				t.Fatalf("Open(%q) called start %d times, want 1", tt.url, len(calls))
			}
			got := calls[0]
			if got.name == "" {
				t.Fatalf("Open(%q) called start with empty command name", tt.url)
			}
			if len(got.args) == 0 {
				t.Fatalf("Open(%q) called start with no args", tt.url)
			}
			last := got.args[len(got.args)-1]
			if last != tt.url {
				t.Fatalf("Open(%q) passed URL as last arg %q, want unchanged %q", tt.url, last, tt.url)
			}
		})
	}
}

func TestOpenInvalid(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "empty", url: ""},
		{name: "file scheme", url: "file:///etc/passwd"},
		{name: "javascript scheme", url: "javascript:alert(1)"},
		{name: "dash prefix", url: "-x"},
		{name: "ftp scheme", url: "ftp://a"},
		{name: "https missing host", url: "https://"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			old := start
			start = func(name string, args ...string) error {
				called = true
				return nil
			}
			t.Cleanup(func() { start = old })

			err := Open(tt.url)
			if err == nil {
				t.Fatalf("Open(%q) returned nil error, want error", tt.url)
			}
			if called {
				t.Fatalf("Open(%q) called start despite invalid URL", tt.url)
			}
		})
	}
}

func TestOpenStartError(t *testing.T) {
	want := errors.New("boom")
	old := start
	start = func(name string, args ...string) error {
		return want
	}
	t.Cleanup(func() { start = old })

	err := Open("https://example.com")
	if !errors.Is(err, want) {
		t.Fatalf("Open returned %v, want wrapped %v", err, want)
	}
}
