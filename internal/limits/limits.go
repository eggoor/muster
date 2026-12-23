package limits

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// limitChunkSize is the amount of text pattern matching looks at
// (only the last 8 KiB of the text is considered).
const limitChunkSize = 8192

// maxReasonLen caps the Reason: a short human phrase plus a matched
// snippet, never more of the text.
const maxReasonLen = 120

// Kind is the classification outcome kind.
type Kind int

const (
	KindOK Kind = iota
	KindLimit
	KindLogin
	KindOther
)

// String returns the string representation of Kind.
func (k Kind) String() string {
	switch k {
	case KindOK:
		return "ok"
	case KindLimit:
		return "limit"
	case KindLogin:
		return "login"
	case KindOther:
		return "other"
	}
	return "unknown"
}

// Patterns holds the caller-supplied (provider) limit and login patterns.
// They are compiled lazily and case-insensitively; invalid patterns are
// ignored (config validates them).
type Patterns struct {
	Limit []string
	Login []string

	limitRegex []*regexp.Regexp
	loginRegex []*regexp.Regexp
	compiled   bool
}

// compile compiles the patterns lazily (case-insensitive); invalid
// patterns are ignored.
func (p *Patterns) compile() {
	if p.compiled {
		return
	}
	p.limitRegex = nil
	for _, s := range p.Limit {
		if re, err := regexp.Compile("(?i)" + s); err == nil {
			p.limitRegex = append(p.limitRegex, re)
		}
	}
	p.loginRegex = nil
	for _, s := range p.Login {
		if re, err := regexp.Compile("(?i)" + s); err == nil {
			p.loginRegex = append(p.loginRegex, re)
		}
	}
	p.compiled = true
}

// matchLimit returns the matched snippet of the first matching limit
// pattern, searching within chunk.
func (p *Patterns) matchLimit(chunk string) (string, bool) {
	p.compile()
	for _, re := range p.limitRegex {
		if m := re.FindString(chunk); m != "" {
			return m, true
		}
	}
	return "", false
}

// matchLogin returns the matched snippet of the first matching login
// pattern, searching within chunk.
func (p *Patterns) matchLogin(chunk string) (string, bool) {
	p.compile()
	for _, re := range p.loginRegex {
		if m := re.FindString(chunk); m != "" {
			return m, true
		}
	}
	return "", false
}

// hasLogin reports whether any login pattern matches s.
func (p *Patterns) hasLogin(s string) bool {
	p.compile()
	for _, re := range p.loginRegex {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// Outcome represents the classification outcome.
type Outcome struct {
	Kind    Kind
	ResetAt time.Time
	Reason  string
}

// DisableUntil returns the time until which the provider should be disabled.
// If ResetAt is set, it returns ResetAt; for Login it returns now+24h,
// for Limit now+3h, otherwise now.
func (o Outcome) DisableUntil(now time.Time) time.Time {
	if !o.ResetAt.IsZero() {
		return o.ResetAt
	}
	switch o.Kind {
	case KindLogin:
		return now.Add(24 * time.Hour)
	case KindLimit:
		return now.Add(3 * time.Hour)
	default:
		return now
	}
}

// built-in limit phrases (matched case-insensitively against the last 8 KiB).
var builtinLimitPatterns = []string{
	"rate limit",
	"usage limit",
	"quota",
	"insufficient balance",
	"insufficient_quota",
	"too many requests",
	"free usage limit",
	"capacity",
	"overloaded",
}

// built-in login phrases.
var builtinLoginPatterns = []string{
	"unauthorized",
	"invalid api key",
	"login required",
	"not logged in",
	"authentication",
}

// combinePatterns merges the built-in patterns with the extra (provider)
// patterns.
func combinePatterns(extra Patterns) Patterns {
	combined := Patterns{
		Limit: append(append([]string{}, builtinLimitPatterns...), extra.Limit...),
		Login: append(append([]string{}, builtinLoginPatterns...), extra.Login...),
	}
	return combined
}

// lastChunk returns the last limitChunkSize bytes of text.
func lastChunk(text string) string {
	if len(text) > limitChunkSize {
		return text[len(text)-limitChunkSize:]
	}
	return text
}

// reasonFor builds the Reason: a short human phrase plus the matched
// snippet (max maxReasonLen chars).
func reasonFor(kind Kind, matched string) string {
	phrase := "other"
	switch kind {
	case KindLogin:
		phrase = "login required"
	case KindLimit:
		phrase = "rate limit"
	}
	s := phrase
	if matched != "" {
		s += ": " + matched
	}
	return truncateRunes(s, maxReasonLen)
}

// truncateRunes limits s to at most n runes.
func truncateRunes(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// Classify classifies text into an outcome based on patterns.
// It examines only the last 8 KiB of text.
// Login is checked before Limit.
// Reason includes a short human phrase plus the matched snippet (max 120 chars).
// A reset time may be found in the text ("resets at ...", "reset at ...",
// "try again in ...").
func Classify(text string, extra Patterns, now time.Time) Outcome {
	combined := combinePatterns(extra)
	chunk := lastChunk(text)

	var o Outcome
	if m, ok := combined.matchLogin(chunk); ok {
		o = Outcome{Kind: KindLogin, Reason: reasonFor(KindLogin, m)}
	} else if m, ok := combined.matchLimit(chunk); ok {
		o = Outcome{Kind: KindLimit, Reason: reasonFor(KindLimit, m)}
	} else {
		o = Outcome{Kind: KindOther}
	}
	if r := parseReset(nil, text, now); !r.IsZero() {
		o.ResetAt = r
	}
	return o
}

var tooLargeRE = regexp.MustCompile(`(?i)context[_ ]length|context window|request too large|prompt is too long|reduce the length`)

// TooLarge reports whether a provider refused a request for its size: HTTP
// 413, or a 400 that says so. Sending the same request again is of no use.
func TooLarge(status int, body []byte) bool {
	return status == http.StatusRequestEntityTooLarge || status == http.StatusBadRequest && tooLargeRE.Match(body)
}

// FromHTTP classifies an HTTP response status and body into an outcome.
// 2xx -> OK; 401 -> Login; 403 -> Login if the body/header has auth
// wording, else Other; 402 and 429 -> Limit; TooLarge -> Limit for a
// minute, because another provider may take the request and this one takes
// smaller ones; other statuses -> Classify on the body (so a 400/503 with
// "quota exceeded" is a Limit).
func FromHTTP(status int, header http.Header, body []byte, extra Patterns, now time.Time) Outcome {
	reset := parseReset(header, string(body), now)

	switch {
	case status/100 == 2:
		return Outcome{Kind: KindOK, ResetAt: reset}
	case status == 401:
		o := Classify(string(body), extra, now)
		o.Kind = KindLogin
		if o.Reason == "" {
			o.Reason = reasonFor(KindLogin, "HTTP 401")
		} else if !strings.Contains(strings.ToLower(o.Reason), "login") {
			o.Reason = reasonFor(KindLogin, o.Reason)
		}
		o.ResetAt = reset
		return o
	case status == 403:
		if hasAuthWording(header, string(body), extra) {
			o := Classify(string(body), extra, now)
			o.Kind = KindLogin
			if o.Reason == "" {
				o.Reason = reasonFor(KindLogin, "HTTP 403")
			} else if !strings.Contains(strings.ToLower(o.Reason), "login") {
				o.Reason = reasonFor(KindLogin, o.Reason)
			}
			o.ResetAt = reset
			return o
		}
		return Outcome{Kind: KindOther, ResetAt: reset}
	case status == 402 || status == 429:
		o := Classify(string(body), extra, now)
		o.Kind = KindLimit
		if o.Reason == "" {
			o.Reason = reasonFor(KindLimit, "")
		}
		o.ResetAt = reset
		return o
	case TooLarge(status, body):
		return Outcome{Kind: KindLimit, ResetAt: now.Add(time.Minute), Reason: "request too large"}
	default:
		o := Classify(string(body), extra, now)
		o.ResetAt = reset
		return o
	}
}

// hasAuthWording reports whether the body or any header value contains
// login wording (login patterns).
func hasAuthWording(header http.Header, text string, extra Patterns) bool {
	combined := combinePatterns(extra)
	if _, ok := combined.matchLogin(lastChunk(text)); ok {
		return true
	}
	if header != nil {
		for _, vals := range header {
			for _, v := range vals {
				if _, ok := combined.matchLogin(lastChunk(v)); ok {
					return true
				}
			}
		}
	}
	return false
}

// parseReset finds the earliest future reset time among the reset
// sources: Retry-After, the x-ratelimit-reset* headers, reset phrases
// found in header values, and reset phrases in text.
// Resets in the past are ignored.
func parseReset(header http.Header, text string, now time.Time) time.Time {
	var best time.Time
	found := false
	add := func(t time.Time) {
		if t.IsZero() || !t.After(now) {
			return
		}
		if !found || t.Before(best) {
			best = t
			found = true
		}
	}

	if header != nil {
		if ra := header.Get("Retry-After"); ra != "" {
			add(parseRetryAfter(ra, now))
		}
		// Check named x-ratelimit-reset* headers and also scan for any other
		// x-ratelimit-reset* header.
		seen := map[string]bool{}
		for _, name := range []string{"x-ratelimit-reset", "x-ratelimit-reset-requests", "x-ratelimit-reset-tokens"} {
			seen[strings.ToLower(name)] = true
			if v := header.Get(name); v != "" {
				add(parseRatelimitReset(v, now))
			}
		}
		for name, vals := range header {
			ln := strings.ToLower(name)
			if !strings.HasPrefix(ln, "x-ratelimit-reset") || seen[ln] {
				continue
			}
			for _, v := range vals {
				if v != "" {
					add(parseRatelimitReset(v, now))
				}
			}
		}
		for _, v := range headerValues(header) {
			add(parseResetText(v, now))
		}
	}
	add(parseResetText(text, now))

	if found {
		return best
	}
	return time.Time{}
}

// parseResetAt is like parseReset but only looks at the headers.
func parseResetAt(header http.Header, now time.Time) time.Time {
	return parseReset(header, "", now)
}

// parseRetryAfter parses the Retry-After header: an integer number of
// seconds, or an HTTP date.
func parseRetryAfter(s string, now time.Time) time.Time {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		if n > 0 {
			return now.Add(time.Duration(n) * time.Second).UTC()
		}
		return time.Time{}
	}
	if t, err := parseHTTPDate(s); err == nil && !t.IsZero() {
		return t.UTC()
	}
	return time.Time{}
}

// parseHTTPDate parses an HTTP date string (RFC 1123 or RFC 3339).
func parseHTTPDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC1123, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("unrecognized date")
}

// parseRatelimitReset parses x-ratelimit-reset* values: epoch seconds,
// epoch milliseconds (values > 1e12), or Go-style durations like
// "1h2m3s", "20s", "6m0s".
func parseRatelimitReset(s string, now time.Time) time.Time {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n > 1e12 {
			return time.UnixMilli(n).UTC()
		}
		if n > 0 {
			return time.Unix(n, 0).UTC()
		}
		return time.Time{}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(d).UTC()
	}
	return time.Time{}
}

var tryAgainInRE = regexp.MustCompile(`^(\d+)\s*(seconds?|minutes?|hours?)`)

// parseResetText parses reset phrases in text: "resets at <time>",
// "reset at <time>", "try again in <N> (second|minute|hour)(s)" or
// "try again in <Go duration>". It searches the last 8 KiB of s.
func parseResetText(s string, now time.Time) time.Time {
	chunk := lastChunk(s)
	if strings.TrimSpace(chunk) == "" {
		return time.Time{}
	}
	// Find embedded phrases by scanning for known prefixes.
	var best time.Time
	found := false
	add := func(t time.Time) {
		if t.IsZero() || !t.After(now) {
			return
		}
		if !found || t.Before(best) {
			best = t
			found = true
		}
	}

	// "resets at " / "reset at "
	for _, prefix := range []string{"resets at ", "reset at "} {
		offset := 0
		for offset < len(chunk) {
			idx := indexFoldASCII(chunk[offset:], prefix)
			if idx < 0 {
				break
			}
			abs := offset + idx + len(prefix)
			rest := strings.TrimSpace(chunk[abs:])
			rest = trimResetTail(rest)
			// Try parsing a time token from rest. RFC3339 has no spaces; RFC1123 does.
			if t := parseTimeToken(rest); !t.IsZero() {
				add(t)
			}
			// advance past this match
			offset = offset + idx + 1
		}
	}

	// "try again in "
	prefix := "try again in "
	offset := 0
	for offset < len(chunk) {
		idx := indexFoldASCII(chunk[offset:], prefix)
		if idx < 0 {
			break
		}
		abs := offset + idx + len(prefix)
		rest := strings.TrimSpace(chunk[abs:])
		rest = trimResetTail(rest)
		if t := parseTryAgainIn(rest, now); !t.IsZero() {
			add(t)
		}
		offset = offset + idx + 1
	}

	if found {
		return best
	}
	return time.Time{}
}

// trimResetTail trims trailing punctuation/whitespace that commonly follows
// an embedded reset phrase.
func trimResetTail(s string) string {
	// Take only the first line to avoid swallowing unrelated text.
	if i := strings.IndexAny(s, "\n\r"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	// Strip common trailing punctuation.
	s = strings.TrimRight(s, ".,;:!?\"')]}>\t ")
	return strings.TrimSpace(s)
}

// parseTimeToken tries to parse a time at the start of s. It tries the
// full string first, then progressively shorter prefixes (to handle
// trailing words after the time in the same line).
func parseTimeToken(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	// Try full string.
	if t, err := parseHTTPDate(s); err == nil && !t.IsZero() {
		return t
	}
	// Try cutting at common boundaries (whitespace-separated tokens) from the end.
	// RFC3339 is a single token; RFC1123 is like "Sat, 19 Dec 2026 18:00:00 GMT" (6 tokens).
	// Try progressively shorter versions.
	parts := strings.Fields(s)
	for n := len(parts); n >= 1; n-- {
		cand := strings.Join(parts[:n], " ")
		cand = strings.TrimRight(cand, ".,;:!?\"')]>")
		if t, err := parseHTTPDate(cand); err == nil && !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

// parseTryAgainIn parses the remainder after "try again in ".
func parseTryAgainIn(rest string, now time.Time) time.Time {
	if rest == "" {
		return time.Time{}
	}
	// Try Go duration (single token like 1h30m, 20s, 6m0s).
	tok := rest
	if i := strings.IndexAny(rest, " \t,;.!?\")']}<"); i >= 0 {
		tok = rest[:i]
	}
	if d, err := time.ParseDuration(tok); err == nil && d > 0 {
		return now.Add(d).UTC()
	}
	// Try "N seconds/minutes/hours".
	m := tryAgainInRE.FindStringSubmatch(rest)
	if m == nil {
		// Also try just the first two tokens.
		parts := strings.Fields(rest)
		if len(parts) >= 2 {
			tok2 := strings.TrimRight(parts[1], ".,;:!?\"')]}>\t ")
			m = tryAgainInRE.FindStringSubmatch(parts[0] + " " + tok2)
		}
	}
	if m != nil {
		// Ensure the unit is a whole word (next char not a letter).
		end := len(m[0])
		if end < len(rest) {
			c := rest[end]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				m = nil
			}
		}
	}
	if m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return time.Time{}
		}
		var d time.Duration
		switch strings.ToLower(m[2]) {
		case "second", "seconds":
			d = time.Duration(n) * time.Second
		case "minute", "minutes":
			d = time.Duration(n) * time.Minute
		case "hour", "hours":
			d = time.Duration(n) * time.Hour
		default:
			return time.Time{}
		}
		if d > 0 {
			return now.Add(d).UTC()
		}
	}
	return time.Time{}
}

// headerValues returns all header values.
func headerValues(header http.Header) []string {
	var vals []string
	for _, vs := range header {
		for _, v := range vs {
			vals = append(vals, v)
		}
	}
	return vals
}

// indexFoldASCII returns the index of the first case-insensitive ASCII
// occurrence of needle in haystack, or -1.
func indexFoldASCII(haystack, needle string) int {
	n := len(needle)
	if n == 0 {
		return 0
	}
	if n > len(haystack) {
		return -1
	}
	for i := 0; i <= len(haystack)-n; i++ {
		ok := true
		for j := 0; j < n; j++ {
			a := haystack[i+j]
			b := needle[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}
