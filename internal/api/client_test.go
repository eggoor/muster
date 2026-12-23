package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeChatRequest(t *testing.T, r *http.Request) chatRequest {
	t.Helper()
	var got chatRequest
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
		t.Fatalf("decode chat request: %v", err)
	}
	return got
}

func TestNewBaseURLHandling(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{"no path", "http://example.test", "http://example.test"},
		{"with path", "http://example.test/v1", "http://example.test/v1"},
		{"with path and trailing slash", "http://example.test/v1/", "http://example.test/v1"},
		{"deep path and trailing slash", "http://example.test/api/paas/v4/", "http://example.test/api/paas/v4"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := New(test.baseURL, "", nil, "test-agent")
			if c.baseURL != test.want {
				t.Fatalf("baseURL = %q, want %q", c.baseURL, test.want)
			}
		})
	}
}

func TestNewNilHTTPClientHasNoTimeout(t *testing.T) {
	c := New("http://example.test", "", nil, "test-agent")
	if c.httpClient == nil {
		t.Fatal("expected an http client")
	}
	if c.httpClient.Timeout != 0 {
		t.Errorf("client timeout = %v, want 0", c.httpClient.Timeout)
	}
	if c.userAgent != "test-agent" {
		t.Errorf("userAgent = %q", c.userAgent)
	}
}

func TestNewDefaultUserAgent(t *testing.T) {
	c := New("http://example.test", "", nil, "")
	if !strings.HasPrefix(c.userAgent, "muster/") {
		t.Errorf("userAgent = %q, want muster/<version>", c.userAgent)
	}
}

func TestChatRequestShape(t *testing.T) {
	var got chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("Accept = %q, want text/event-stream", r.Header.Get("Accept"))
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", r.Header.Get("Content-Type"))
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("User-Agent is empty")
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization = %q, want Bearer test-key", r.Header.Get("Authorization"))
		}
		got = decodeChatRequest(t, r)

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	c := New(server.URL+"/v1/", "test-key", nil, "test-agent")
	temp := 0.5
	_, err := c.Chat(context.Background(), Request{
		Model:       "model-a",
		System:      "You are a coding assistant.",
		Prompt:      "Write a function.",
		MaxTokens:   32,
		Temperature: &temp,
	})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if got.Model != "model-a" {
		t.Errorf("model = %q", got.Model)
	}
	wantMessages := []Message{
		{Role: "system", Content: "You are a coding assistant."},
		{Role: "user", Content: "Write a function."},
	}
	if len(got.Messages) != len(wantMessages) {
		t.Fatalf("messages = %#v", got.Messages)
	}
	for i, want := range wantMessages {
		if got.Messages[i] != want {
			t.Errorf("message %d = %#v, want %#v", i, got.Messages[i], want)
		}
	}
	if got.MaxTokens != 32 {
		t.Errorf("max_tokens = %d, want 32", got.MaxTokens)
	}
	if got.Temperature == nil || *got.Temperature != 0.5 {
		t.Errorf("temperature = %v, want 0.5", got.Temperature)
	}
	if !got.Stream {
		t.Error("stream = false, want true")
	}
	if got.StreamOptions == nil || !got.StreamOptions.IncludeUsage {
		t.Errorf("stream_options = %#v, want include_usage", got.StreamOptions)
	}
}

func TestChatRequestOmitsOptionalFields(t *testing.T) {
	var got chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = decodeChatRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	if _, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"}); err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if got.MaxTokens != 0 || got.Temperature != nil {
		t.Errorf("max_tokens = %d, temperature = %v, want 0 and nil", got.MaxTokens, got.Temperature)
	}
	if len(got.Messages) != 1 || got.Messages[0].Role != "user" {
		t.Errorf("messages = %#v, want only the user message", got.Messages)
	}
	if got.StreamOptions == nil || !got.StreamOptions.IncludeUsage {
		t.Errorf("stream_options = %#v, want include_usage", got.StreamOptions)
	}
}

func TestChatSSEStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\"world\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2}}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	resp, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "Say hello"})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Text != "Hello world" {
		t.Errorf("Text = %q, want %q", resp.Text, "Hello world")
	}
	if resp.PromptTokens != 5 || resp.CompletionTokens != 2 {
		t.Errorf("usage = %d/%d, want 5/2", resp.PromptTokens, resp.CompletionTokens)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
}

func TestChatSSEManyChunks(t *testing.T) {
	parts := []string{"Hello ", "wor", "ld", "!"}
	var sb strings.Builder
	for _, part := range parts {
		fmt.Fprintf(&sb, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", fmt.Sprintf("%q", part))
	}
	sb.WriteString("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":4}}\n\n")
	sb.WriteString("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	sb.WriteString("data: [DONE]\n\n")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sb.String()))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	resp, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Text != "Hello world!" {
		t.Errorf("Text = %q, want %q", resp.Text, "Hello world!")
	}
	if resp.PromptTokens != 9 || resp.CompletionTokens != 4 {
		t.Errorf("usage = %d/%d, want 9/4", resp.PromptTokens, resp.CompletionTokens)
	}
}

func TestChatReasoningDeltasIgnored(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"content\":\"A\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"reasoning\":\"think\",\"reasoning_content\":\"hmm\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\"B\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2}}\n\n" +
				"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	resp, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Text != "AB" {
		t.Errorf("Text = %q, want %q", resp.Text, "AB")
	}
	if resp.PromptTokens != 1 || resp.CompletionTokens != 2 {
		t.Errorf("usage = %d/%d, want 1/2", resp.PromptTokens, resp.CompletionTokens)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
}

func TestChatUsageOnlyInFinalChunk(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1}}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":5}}\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	resp, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Text != "Hi" {
		t.Errorf("Text = %q, want %q", resp.Text, "Hi")
	}
	if resp.PromptTokens != 7 || resp.CompletionTokens != 5 {
		t.Errorf("usage = %d/%d, want 7/5", resp.PromptTokens, resp.CompletionTokens)
	}
}

func TestChatJSONAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model":"model-a",
			"choices":[{"message":{"content":"json answer"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":4,"completion_tokens":2}
		}`))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	resp, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Text != "json answer" {
		t.Errorf("Text = %q, want %q", resp.Text, "json answer")
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
	if resp.PromptTokens != 4 || resp.CompletionTokens != 2 {
		t.Errorf("usage = %d/%d, want 4/2", resp.PromptTokens, resp.CompletionTokens)
	}
}

func TestChatStreamWithoutDoneOrFinishReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	_, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "stream ended unexpectedly") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "stream ended unexpectedly")
	}
}

func TestChatStreamWithDoneButNoFinishReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	resp, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if resp.Text != "partial" {
		t.Errorf("Text = %q, want %q", resp.Text, "partial")
	}
}

func TestChatHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
	}))
	defer server.Close()

	const key = "test-secret-key"
	c := New(server.URL, key, nil, "test-agent")
	_, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err == nil {
		t.Fatal("expected an error")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error = %T, want *HTTPError", err)
	}
	if httpErr.Status != http.StatusTooManyRequests {
		t.Errorf("status = %d, want %d", httpErr.Status, http.StatusTooManyRequests)
	}
	if httpErr.Header.Get("Retry-After") != "1" {
		t.Errorf("Retry-After = %q, want 1", httpErr.Header.Get("Retry-After"))
	}
	if string(httpErr.Body) != "rate limit exceeded\n" {
		t.Errorf("body = %q", httpErr.Body)
	}
	if !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "rate limit exceeded") {
		t.Errorf("error = %q, want status and body excerpt", err.Error())
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("error = %q, must not contain the key", err.Error())
	}
}

func TestChatHTTPErrorRedactsKeyInBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid token test-secret-key", http.StatusUnauthorized)
	}))
	defer server.Close()

	const key = "test-secret-key"
	c := New(server.URL, key, nil, "test-agent")
	_, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err == nil {
		t.Fatal("expected an error")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error = %T, want *HTTPError", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("error = %q, must not contain the key", err.Error())
	}
	if string(httpErr.Body) != "invalid token <redacted>\n" {
		t.Errorf("body = %q", httpErr.Body)
	}
}

func TestChatHTTPErrorBodyLimitedTo64KiB(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write(make([]byte, maxHTTPErrorBodyBytes+1000))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	_, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
	if err == nil {
		t.Fatal("expected an error")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error = %T, want *HTTPError", err)
	}
	if len(httpErr.Body) > maxHTTPErrorBodyBytes {
		t.Errorf("body length = %d, want at most %d", len(httpErr.Body), maxHTTPErrorBodyBytes)
	}
}

func TestHTTPErrorExcerptLimitedTo300(t *testing.T) {
	err := &HTTPError{Status: 500, Body: []byte(strings.Repeat("a", 500))}
	message := err.Error()
	if !strings.Contains(message, "HTTP 500") {
		t.Errorf("message = %q, want it to contain the status", message)
	}
	excerpt := strings.TrimPrefix(message, "HTTP 500: ")
	if len([]rune(excerpt)) > maxErrorExcerptLen {
		t.Errorf("excerpt length = %d, want at most %d", len([]rune(excerpt)), maxErrorExcerptLen)
	}
}

func TestModelsSorting(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %q, want /v1/models", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("Authorization = %q, want Bearer test-key", r.Header.Get("Authorization"))
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("User-Agent is empty")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"zeta"},{"id":"alpha"},{"id":"mid"}]}`))
	}))
	defer server.Close()

	c := New(server.URL+"/v1/", "test-key", nil, "test-agent")
	ids, err := c.Models(context.Background())
	if err != nil {
		t.Fatalf("Models() error = %v", err)
	}
	if len(ids) != 3 || ids[0] != "alpha" || ids[1] != "mid" || ids[2] != "zeta" {
		t.Errorf("ids = %v, want [alpha mid zeta]", ids)
	}
}

func TestBaseURLWithAndWithoutTrailingSlash(t *testing.T) {
	tests := []struct {
		name   string
		suffix string
	}{
		{"no trailing slash", ""},
		{"with trailing slash", "/"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/models" {
					t.Errorf("models path = %q, want /v1/models", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"id":"b"},{"id":"a"}]}`))
			}))
			defer server.Close()

			c := New(server.URL+"/v1"+test.suffix, "", nil, "test-agent")
			ids, err := c.Models(context.Background())
			if err != nil {
				t.Fatalf("Models() error = %v", err)
			}
			if len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
				t.Errorf("ids = %v, want [a b]", ids)
			}
		})
	}
}

func TestChatBaseURLWithAndWithoutTrailingSlash(t *testing.T) {
	tests := []struct {
		name   string
		suffix string
	}{
		{"no trailing slash", ""},
		{"with trailing slash", "/"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/chat/completions" {
					t.Errorf("chat path = %q, want /v1/chat/completions", r.URL.Path)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte("data: [DONE]\n\n"))
			}))
			defer server.Close()

			c := New(server.URL+"/v1"+test.suffix, "", nil, "test-agent")
			if _, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"}); err != nil {
				t.Fatalf("Chat() error = %v", err)
			}
		})
	}
}

func TestValidateRequest(t *testing.T) {
	tests := []struct {
		name    string
		request Request
		wantErr bool
	}{
		{"valid", Request{Model: "m", Prompt: "p"}, false},
		{"missing model", Request{Prompt: "p"}, true},
		{"missing prompt", Request{Model: "m"}, true},
		{"negative max tokens", Request{Model: "m", Prompt: "p", MaxTokens: -1}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateRequest(test.request)
			if (err != nil) != test.wantErr {
				t.Errorf("validateRequest() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestResponseBodySizeCap(t *testing.T) {
	old := maxResponseBodyBytes
	maxResponseBodyBytes = 1024
	t.Cleanup(func() { maxResponseBodyBytes = old })

	big := `{"data":[{"id":"` + strings.Repeat("m", 2000) + `"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(big))
	}))
	defer server.Close()

	c := New(server.URL, "", nil, "test-agent")
	tests := []struct {
		name string
		call func() error
	}{
		{"chat", func() error {
			_, err := c.Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
			return err
		}},
		{"models", func() error {
			_, err := c.Models(context.Background())
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if err == nil || !strings.Contains(err.Error(), "exceeds 1024 bytes") {
				t.Fatalf("error = %v, want a size error", err)
			}
		})
	}
}

func TestChatSendsConversation(t *testing.T) {
	var got chatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = decodeChatRequest(t, r)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"half"},"finish_reason":"length"}]}`))
	}))
	defer server.Close()
	resp, err := New(server.URL, "", nil, "").Chat(context.Background(), Request{
		Model: "m", System: "s", Messages: []Message{{"user", "a"}, {"assistant", "b"}, {"user", "c"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Message{{"system", "s"}, {"user", "a"}, {"assistant", "b"}, {"user", "c"}}; fmt.Sprint(got.Messages) != fmt.Sprint(want) {
		t.Errorf("messages = %v, want %v", got.Messages, want)
	}
	if !resp.CutOff() {
		t.Error("an answer that ended at the token limit is not reported as cut off")
	}
	if (Response{FinishReason: "stop"}).CutOff() {
		t.Error("a complete answer is reported as cut off")
	}
}

func TestChatReasoning(t *testing.T) {
	const stream = "data: {\"choices\":[{\"delta\":{\"%s\":\"let me \"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"%s\":\"see\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	for name, tt := range map[string]struct{ body, want string }{
		"reasoning":         {fmt.Sprintf(stream, "reasoning", "reasoning"), "let me see"},
		"reasoning_content": {fmt.Sprintf(stream, "reasoning_content", "reasoning_content"), "let me see"},
		"not streamed":      {`{"choices":[{"message":{"content":"ok","reasoning":"let me see"},"finish_reason":"stop"}]}`, "let me see"},
		"another type":      {`{"choices":[{"message":{"content":"ok","reasoning":{"steps":[1]}},"finish_reason":"stop"}]}`, ""},
		"null":              {`{"choices":[{"message":{"content":"ok","reasoning":null},"finish_reason":"stop"}]}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(tt.body)) }))
			defer server.Close()
			resp, err := New(server.URL, "", nil, "").Chat(context.Background(), Request{Model: "m", Prompt: "p"})
			if err != nil || resp.Text != "ok" || resp.Reasoning != tt.want {
				t.Fatalf("response = %+v, %v; want reasoning %q", resp, err, tt.want)
			}
		})
	}
}

func TestChatErrorAfterOK(t *testing.T) {
	const good = "data: {\"code\":0,\"message\":\"Success\",\"error\":null,\"choices\":[{\"delta\":{\"content\":\"fine\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	tests := map[string]struct {
		body   string
		status int // of the HTTPError wanted; 0 means none
	}{
		"error object":       {`data: {"choices":[],"error":{"message":"No valid response generated","code":422}}` + "\n\n" + good, 200},
		"after some text":    {`data: {"choices":[{"delta":{"content":"half"}}]}` + "\n\n" + `data: {"error":{"message":"overloaded"},"choices":[{"finish_reason":"error"}]}` + "\n\n", 200},
		"limit":              {`data: {"error":{"message":"slow down","code":429}}` + "\n\ndata: [DONE]\n\n", 429},
		"code as text":       {`data: {"error":{"message":"no credit","code":"402"}}` + "\n\ndata: [DONE]\n\n", 402},
		"code and message":   {`data: {"code":11200,"message":"AppIdNoAuthError"}` + "\n\ndata: [DONE]\n\n", 200},
		"error is text":      {`data: {"error":"key top-secret is bad"}` + "\n\ndata: [DONE]\n\n", 200},
		"not streamed":       {`{"error":{"message":"bad key","code":401}}`, 401},
		"nothing went wrong": {good, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if strings.HasPrefix(tt.body, "data:") {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()
			resp, err := New(srv.URL, "top-secret", nil, "").Chat(context.Background(), Request{Model: "m", Prompt: "hi"})
			var he *HTTPError
			if tt.status == 0 {
				if err != nil || resp.Text != "fine" {
					t.Fatalf("got %q, %v", resp.Text, err)
				}
				return
			}
			if !errors.As(err, &he) || he.Status != tt.status || strings.Contains(err.Error(), "top-secret") {
				t.Fatalf("got %+v, %v; want status %d", resp, err, tt.status)
			}
		})
	}
}
