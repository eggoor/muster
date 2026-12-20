package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// NewJobID returns a job identifier for the given time and optional name.
// The time is always formatted in UTC.
func NewJobID(now time.Time, name string) string {
	ts := now.UTC().Format("20060102-150405")
	name = sanitizeJobName(name)
	if name == "" {
		return ts + "-" + randomHex(3)
	}
	return ts + "-" + name
}

// JobDir returns the directory for a job under stateDir.
func JobDir(stateDir, id string) string {
	return filepath.Join(stateDir, "jobs", id)
}

func sanitizeJobName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" || out == "." || out == ".." {
		return ""
	}
	return out
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand should not fail; fall back to a time-derived value.
		return fmt.Sprintf("%06x", uint64(time.Now().UnixNano())&0xffffff)
	}
	return hex.EncodeToString(buf)
}
