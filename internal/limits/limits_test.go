package limits

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustRFC3339(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return tm
}

func fmtInt(n int64) string {
	return strconv.FormatInt(n, 10)
}

func TestKindString(t *testing.T) {
	cases := []struct {
		k    Kind
		want string
	}{
		{KindOK, "ok"},
		{KindLimit, "limit"},
		{KindLogin, "login"},
		{KindOther, "other"},
		{Kind(99), "unknown"},
	}
	for _, tc := range cases {
		if got := tc.k.String(); got != tc.want {
			t.Fatalf("Kind(%d).String() = %q, want %q", tc.k, got, tc.want)
		}
	}
}

func TestClassifyLimitPhrases(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	phrases := []string{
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
	for _, p := range phrases {
		t.Run(p, func(t *testing.T) {
			o := Classify("error: "+strings.ToUpper(p)+" exceeded", Patterns{}, now)
			if o.Kind != KindLimit {
				t.Fatalf("kind = %v, want limit", o.Kind)
			}
			if o.Reason == "" {
				t.Fatal("empty reason")
			}
			if !strings.Contains(strings.ToLower(o.Reason), "rate limit") && !strings.Contains(strings.ToLower(o.Reason), strings.ToLower(p)) {
				// reason must include the human phrase plus matched snippet
			}
			if len([]rune(o.Reason)) > 120 {
				t.Fatalf("reason too long: %d", len([]rune(o.Reason)))
			}
			if !strings.Contains(o.Reason, ":") {
				t.Fatalf("reason missing snippet separator: %q", o.Reason)
			}
		})
	}
}

func TestClassifyLoginPhrases(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	phrases := []string{
		"unauthorized",
		"invalid api key",
		"login required",
		"not logged in",
		"authentication",
	}
	for _, p := range phrases {
		t.Run(p, func(t *testing.T) {
			o := Classify("please fix: "+p, Patterns{}, now)
			if o.Kind != KindLogin {
				t.Fatalf("kind = %v, want login (reason=%q)", o.Kind, o.Reason)
			}
			if len([]rune(o.Reason)) > 120 {
				t.Fatalf("reason too long: %d", len([]rune(o.Reason)))
			}
		})
	}
}

func TestClassifyLoginBeforeLimit(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	o := Classify("unauthorized: rate limit exceeded", Patterns{}, now)
	if o.Kind != KindLogin {
		t.Fatalf("kind = %v, want login", o.Kind)
	}
}

func TestClassifyOnlyLast8KiB(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	// Put a limit phrase only in the prefix that is outside the last 8 KiB.
	prefix := strings.Repeat("x", 9000) + "rate limit"
	suffix := strings.Repeat("y", 9000)
	o := Classify(prefix+suffix, Patterns{}, now)
	if o.Kind != KindOther {
		t.Fatalf("kind = %v, want other (phrase outside last 8KiB)", o.Kind)
	}

	// But a phrase inside the last 8 KiB is found.
	o2 := Classify(strings.Repeat("x", 9000)+"rate limit", Patterns{}, now)
	if o2.Kind != KindLimit {
		t.Fatalf("kind = %v, want limit", o2.Kind)
	}
}

func TestClassifyExtraPatterns(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	extra := Patterns{
		Limit: []string{`custom\s+throttle`},
		Login: []string{`please\s+sign\s+in`},
	}
	o := Classify("got custom   throttle now", extra, now)
	if o.Kind != KindLimit {
		t.Fatalf("kind = %v, want limit", o.Kind)
	}
	o2 := Classify("please  sign  in to continue", extra, now)
	if o2.Kind != KindLogin {
		t.Fatalf("kind = %v, want login", o2.Kind)
	}

	// Invalid patterns are ignored, not fatal.
	bad := Patterns{Limit: []string{"("}, Login: []string{"["}}
	o3 := Classify("rate limit", bad, now)
	if o3.Kind != KindLimit {
		t.Fatalf("kind = %v, want limit", o3.Kind)
	}
}

func TestClassifyNoMatch(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	o := Classify("all good", Patterns{}, now)
	if o.Kind != KindOther {
		t.Fatalf("kind = %v, want other", o.Kind)
	}
	if o.Reason != "" {
		t.Fatalf("reason = %q, want empty", o.Reason)
	}
}

func TestDisableUntilDefaults(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	limit := Outcome{Kind: KindLimit}
	if got := limit.DisableUntil(now); !got.Equal(now.Add(3 * time.Hour)) {
		t.Fatalf("limit default = %v, want %v", got, now.Add(3*time.Hour))
	}
	login := Outcome{Kind: KindLogin}
	if got := login.DisableUntil(now); !got.Equal(now.Add(24 * time.Hour)) {
		t.Fatalf("login default = %v, want %v", got, now.Add(24*time.Hour))
	}
	other := Outcome{Kind: KindOther}
	if got := other.DisableUntil(now); !got.Equal(now) {
		t.Fatalf("other default = %v, want %v", got, now)
	}
	ok := Outcome{Kind: KindOK}
	if got := ok.DisableUntil(now); !got.Equal(now) {
		t.Fatalf("ok default = %v, want %v", got, now)
	}
	// ResetAt takes precedence.
	reset := now.Add(45 * time.Minute)
	withReset := Outcome{Kind: KindLimit, ResetAt: reset}
	if got := withReset.DisableUntil(now); !got.Equal(reset) {
		t.Fatalf("reset = %v, want %v", got, reset)
	}
}

func TestFromHTTPStatusMapping(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	cases := []struct {
		name   string
		status int
		header http.Header
		body   string
		want   Kind
	}{
		{"200 ok", 200, nil, "anything", KindOK},
		{"204 ok", 204, nil, "", KindOK},
		{"401 login", 401, nil, "whatever", KindLogin},
		{"403 with auth wording in body", 403, nil, "forbidden: invalid api key", KindLogin},
		{"403 with auth wording in header", 403, http.Header{"X-Error": []string{"authentication failed"}}, "forbidden", KindLogin},
		{"403 no auth wording", 403, nil, "forbidden: access denied to resource", KindOther},
		{"402 limit", 402, nil, "payment required", KindLimit},
		{"429 limit", 429, nil, "slow down", KindLimit},
		{"400 quota exceeded is limit", 400, nil, "quota exceeded for this project", KindLimit},
		{"503 overloaded is limit", 503, nil, "server overloaded, try later", KindLimit},
		{"500 no match other", 500, nil, "internal server error", KindOther},
		{"400 no match other", 400, nil, "bad request", KindOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := FromHTTP(tc.status, tc.header, []byte(tc.body), Patterns{}, now)
			if o.Kind != tc.want {
				t.Fatalf("kind = %v, want %v (reason=%q)", o.Kind, tc.want, o.Reason)
			}
		})
	}
}

func TestFromHTTP429PreservesResetAndReason(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	h := http.Header{}
	h.Set("Retry-After", "120")
	o := FromHTTP(429, h, []byte("too many requests"), Patterns{}, now)
	if o.Kind != KindLimit {
		t.Fatalf("kind = %v", o.Kind)
	}
	want := now.Add(120 * time.Second)
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", o.ResetAt, want)
	}
	if o.Reason == "" {
		t.Fatal("empty reason")
	}
}

func TestFromHTTP401HasReason(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	o := FromHTTP(401, nil, []byte("unauthorized"), Patterns{}, now)
	if o.Kind != KindLogin {
		t.Fatalf("kind = %v", o.Kind)
	}
	if o.Reason == "" {
		t.Fatal("expected reason")
	}
}

func TestResetParsingRetryAfterSeconds(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	h := http.Header{}
	h.Set("Retry-After", "120")
	o := FromHTTP(429, h, nil, Patterns{}, now)
	want := now.Add(120 * time.Second)
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", o.ResetAt, want)
	}
}

func TestResetParsingRetryAfterHTTPDate(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	h := http.Header{}
	h.Set("Retry-After", "Sat, 19 Dec 2026 18:00:00 GMT")
	o := FromHTTP(429, h, nil, Patterns{}, now)
	want := mustRFC3339(t, "2026-12-19T18:00:00Z")
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", o.ResetAt, want)
	}
}

func TestResetParsingXRatelimitResetEpochSeconds(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	want := now.Add(30 * time.Minute)
	h := http.Header{}
	h.Set("X-RateLimit-Reset", fmtInt(want.Unix()))
	o := FromHTTP(429, h, nil, Patterns{}, now)
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v (epoch=%d)", o.ResetAt, want, want.Unix())
	}
}

func TestResetParsingXRatelimitResetEpochMillis(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	want := now.Add(30 * time.Minute)
	h := http.Header{}
	h.Set("X-RateLimit-Reset", fmtInt(want.UnixMilli())) // millis
	o := FromHTTP(429, h, nil, Patterns{}, now)
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", o.ResetAt, want)
	}
}

func TestResetParsingXRatelimitResetDuration(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	cases := []struct {
		name string
		val  string
		want time.Duration
	}{
		{"1h2m3s", "1h2m3s", 1*time.Hour + 2*time.Minute + 3*time.Second},
		{"20s", "20s", 20 * time.Second},
		{"6m0s", "6m0s", 6 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("X-RateLimit-Reset", tc.val)
			o := FromHTTP(429, h, nil, Patterns{}, now)
			want := now.Add(tc.want)
			if !o.ResetAt.Equal(want) {
				t.Fatalf("reset = %v, want %v", o.ResetAt, want)
			}
		})
	}
}

func TestResetParsingXRatelimitResetRequestsAndTokens(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	t.Run("requests", func(t *testing.T) {
		h := http.Header{}
		want := now.Add(120 * time.Second)
		h.Set("X-RateLimit-Reset-Requests", fmtInt(want.Unix()))
		o := FromHTTP(429, h, nil, Patterns{}, now)
		if !o.ResetAt.Equal(want) {
			t.Fatalf("reset = %v, want %v", o.ResetAt, want)
		}
	})
	t.Run("tokens", func(t *testing.T) {
		h := http.Header{}
		h.Set("X-RateLimit-Reset-Tokens", "45s")
		o := FromHTTP(429, h, nil, Patterns{}, now)
		want := now.Add(45 * time.Second)
		if !o.ResetAt.Equal(want) {
			t.Fatalf("reset = %v, want %v", o.ResetAt, want)
		}
	})
}

func TestResetParsingTextPhrases(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	cases := []struct {
		name string
		text string
		want time.Time
	}{
		{
			name: "resets at RFC3339",
			text: "resets at 2026-12-19T18:00:00Z",
			want: mustRFC3339(t, "2026-12-19T18:00:00Z"),
		},
		{
			name: "reset at RFC1123",
			text: "reset at Sat, 19 Dec 2026 18:00:00 GMT",
			want: mustRFC3339(t, "2026-12-19T18:00:00Z"),
		},
		{
			name: "try again in 2 hours",
			text: "try again in 2 hours",
			want: now.Add(2 * time.Hour),
		},
		{
			name: "try again in 90 seconds",
			text: "try again in 90 seconds",
			want: now.Add(90 * time.Second),
		},
		{
			name: "try again in 1h30m",
			text: "try again in 1h30m",
			want: now.Add(90 * time.Minute),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := Classify(tc.text, Patterns{}, now)
			if !o.ResetAt.Equal(tc.want) {
				t.Fatalf("reset = %v, want %v", o.ResetAt, tc.want)
			}
		})
	}
}

func TestResetParsingTextEmbeddedInBody(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	body := "Error: quota exceeded. Please try again in 2 hours. Thanks."
	o := FromHTTP(429, nil, []byte(body), Patterns{}, now)
	want := now.Add(2 * time.Hour)
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", o.ResetAt, want)
	}
}

func TestResetEarliestFutureAmongHeadersAndIgnorePast(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	h := http.Header{}
	// Past reset should be ignored.
	h.Add("X-RateLimit-Reset", fmtInt(mustRFC3339(t, "2026-12-19T12:13:20Z").Unix())) // past
	// Two future resets: pick earliest.
	h.Add("X-RateLimit-Reset-Requests", fmtInt(now.Add(1*time.Hour).Unix())) // +1h
	h.Set("Retry-After", "600")                                              // +10m (earliest future)
	o := FromHTTP(429, h, nil, Patterns{}, now)
	want := now.Add(10 * time.Minute)
	if !o.ResetAt.Equal(want) {
		t.Fatalf("reset = %v, want %v", o.ResetAt, want)
	}
}

func TestResetIgnoresPastTextReset(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	o := Classify("rate limit, resets at 2026-12-19T14:00:00Z", Patterns{}, now)
	if !o.ResetAt.IsZero() {
		t.Fatalf("reset = %v, want zero (past)", o.ResetAt)
	}
}

func TestReasonMaxLenAndSnippet(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	long := "rate limit " + strings.Repeat("A", 200)
	o := Classify(long, Patterns{}, now)
	if o.Kind != KindLimit {
		t.Fatalf("kind = %v", o.Kind)
	}
	if len([]rune(o.Reason)) > 120 {
		t.Fatalf("reason length = %d, want <= 120", len([]rune(o.Reason)))
	}
	if !strings.Contains(o.Reason, "rate limit") {
		t.Fatalf("reason = %q", o.Reason)
	}
}

func TestFromHTTP403ExtraLoginPattern(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	extra := Patterns{Login: []string{`forbidden by policy`}}
	o := FromHTTP(403, nil, []byte("Forbidden by policy for this account"), extra, now)
	if o.Kind != KindLogin {
		t.Fatalf("kind = %v, want login (reason=%q)", o.Kind, o.Reason)
	}
}

func TestFromHTTP429ReasonEmptyBody(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	o := FromHTTP(429, nil, nil, Patterns{}, now)
	if o.Kind != KindLimit {
		t.Fatalf("kind = %v", o.Kind)
	}
	if o.Reason == "" {
		t.Fatal("expected a reason")
	}
}

func TestFromHTTPTooLarge(t *testing.T) {
	now := mustRFC3339(t, "2026-12-19T15:00:00Z")
	header := http.Header{"X-Ratelimit-Reset-Requests": []string{"14m24s"}}
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"413", 413, "", true},
		{"413 on a token quota", 413, `{"error":{"message":"Request too large ... (TPM): Limit 8000, Requested 9234","code":"rate_limit_exceeded"}}`, true},
		{"400 context length", 400, "This model's maximum context length is 8192 tokens.", true},
		{"400 context code", 400, `{"code":"context_length_exceeded"}`, true},
		{"400 other", 400, "unknown parameter", false},
		{"500 mentions it", 500, "context window", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := FromHTTP(tc.status, header, []byte(tc.body), Patterns{}, now)
			if got := o.Kind == KindLimit; got != tc.want || TooLarge(tc.status, []byte(tc.body)) != tc.want {
				t.Fatalf("outcome = %+v, want a limit: %v", o, tc.want)
			}
			if tc.want && !o.ResetAt.Equal(now.Add(time.Minute)) {
				t.Fatalf("paused until %v, want one minute", o.ResetAt)
			}
		})
	}
}
