package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"

	"github.com/eggoor/muster/internal/version"
)

// Message is one turn of a conversation. Role is "user" or "assistant".
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request describes a chat completion request. Messages, when not empty, is a
// whole conversation that is sent instead of Prompt.
type Request struct {
	Model       string
	System      string
	Prompt      string
	Messages    []Message
	MaxTokens   int
	Temperature *float64
}

// Response is the result of a chat completion.
type Response struct {
	Text             string
	Reasoning        string // what the model thought, if the provider tells
	FinishReason     string
	PromptTokens     int
	CompletionTokens int
}

// CutOff reports whether the answer ended at the output token limit.
func (r Response) CutOff() bool {
	return r.FinishReason == "length" || strings.EqualFold(r.FinishReason, "max_tokens")
}

// Client is an OpenAI-compatible API client.
type Client struct {
	baseURL    string
	apiKey     string
	userAgent  string
	httpClient *http.Client
}

// New creates a Client for the given base URL (a path such as "/v1" is kept).
// The key is sent as "Authorization: Bearer <key>" only when it is not empty.
// A nil httpClient yields a client without a global timeout; deadlines then
// come from the context. The userAgent defaults to "muster/<version>".
func New(baseURL, key string, httpClient *http.Client, userAgent string) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if userAgent == "" {
		userAgent = "muster/" + version.Version
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{
		baseURL:    baseURL,
		apiKey:     key,
		userAgent:  userAgent,
		httpClient: httpClient,
	}
}

// Chat sends a streaming chat completion request and returns the accumulated
// response. If the server ignores streaming and answers with a JSON body,
// that body is parsed as a normal completion.
func (c *Client) Chat(ctx context.Context, request Request) (Response, error) {
	if err := validateRequest(request); err != nil {
		return Response{}, err
	}

	payload, err := encodeChatRequest(request)
	if err != nil {
		return Response{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return Response{}, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", c.userAgent)
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, c.httpError(resp)
	}

	body, err := readBody(resp.Body)
	if err != nil {
		return Response{}, err
	}

	parse := parseChatStream
	if isJSONBody(resp, body) {
		parse = parseChatCompletion
	}
	answer, err := parse(body)
	var he *HTTPError
	if errors.As(err, &he) {
		he.Body = redactSecret(he.Body, c.apiKey)
	}
	return answer, err
}

// Models lists the model ids exposed by the API.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.httpError(resp)
	}

	body, err := readBody(resp.Body)
	if err != nil {
		return nil, err
	}
	return decodeModelIDs(body)
}

// maxResponseBodyBytes caps how much of a successful response is read. A
// streamed answer spends a few hundred bytes of SSE framing per token, so this
// leaves room for well over 100,000 output tokens.
var maxResponseBodyBytes int64 = 64 << 20

// readBody reads a successful response body, failing once it grows past
// maxResponseBodyBytes instead of filling memory.
func readBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxResponseBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if int64(len(body)) > maxResponseBodyBytes {
		return nil, fmt.Errorf("response body exceeds %d bytes", maxResponseBodyBytes)
	}
	return body, nil
}

func (c *Client) do(req *http.Request) (*http.Response, error) {
	client := c.httpClient
	if client == nil {
		client = &http.Client{}
	}
	return client.Do(req)
}

// httpError reads up to maxHTTPErrorBodyBytes of a non-2xx response and
// returns it as a *HTTPError. The body is redacted so the API key is never
// exposed through the error message or the body.
func (c *Client) httpError(resp *http.Response) *HTTPError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPErrorBodyBytes))
	if c.apiKey != "" {
		body = redactSecret(body, c.apiKey)
	}
	return &HTTPError{Status: resp.StatusCode, Header: resp.Header, Body: body}
}

func redactSecret(body []byte, secret string) []byte {
	if secret == "" {
		return body
	}
	return bytes.ReplaceAll(body, []byte(secret), []byte("<redacted>"))
}

// isJSONBody reports whether the response body should be parsed as JSON
// instead of an SSE stream.
func isJSONBody(resp *http.Response, body []byte) bool {
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(strings.ToLower(contentType), "json") {
		return true
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false
	}
	return trimmed[0] == '{' || trimmed[0] == '['
}

// chatStreamOptions requests usage information in the final stream chunk.
type chatStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// chatRequest is the JSON body of a Chat request.
type chatRequest struct {
	Model         string             `json:"model"`
	Messages      []Message          `json:"messages"`
	MaxTokens     int                `json:"max_tokens,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	Stream        bool               `json:"stream"`
	StreamOptions *chatStreamOptions `json:"stream_options"`
}

func encodeChatRequest(request Request) ([]byte, error) {
	messages := make([]Message, 0, len(request.Messages)+2)
	if request.System != "" {
		messages = append(messages, Message{Role: "system", Content: request.System})
	}
	if len(request.Messages) > 0 {
		messages = append(messages, request.Messages...)
	} else {
		messages = append(messages, Message{Role: "user", Content: request.Prompt})
	}

	payload := chatRequest{
		Model:         request.Model,
		Messages:      messages,
		MaxTokens:     request.MaxTokens,
		Stream:        true,
		StreamOptions: &chatStreamOptions{IncludeUsage: true},
	}
	if request.Temperature != nil {
		payload.Temperature = request.Temperature
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}
	return data, nil
}

// validateRequest checks the required fields and generation settings.
func validateRequest(request Request) error {
	if strings.TrimSpace(request.Model) == "" {
		return fmt.Errorf("model is required")
	}
	if len(request.Messages) == 0 && strings.TrimSpace(request.Prompt) == "" {
		return fmt.Errorf("prompt is required")
	}
	if request.MaxTokens < 0 {
		return fmt.Errorf("maximum tokens cannot be negative")
	}
	if request.Temperature != nil {
		value := *request.Temperature
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 2 {
			return fmt.Errorf("temperature must be finite and between 0 and 2")
		}
	}
	return nil
}

// decodeModelIDs extracts the model ids from a /models response. The ids are
// returned sorted.
func decodeModelIDs(body []byte) ([]string, error) {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		ids := make([]string, 0, len(payload.Data))
		for _, item := range payload.Data {
			ids = append(ids, item.ID)
		}
		sort.Strings(ids)
		return ids, nil
	}

	var ids []string
	if err := json.Unmarshal(body, &ids); err != nil {
		return nil, fmt.Errorf("decode model list: %w", err)
	}
	sort.Strings(ids)
	return ids, nil
}
