package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// usage is the token usage block of a completion.
type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// reasoning holds the two fields in which providers send a model's reasoning.
type reasoning struct {
	Reasoning        optionalText `json:"reasoning"`
	ReasoningContent optionalText `json:"reasoning_content"`
}

func (r reasoning) text() string { return string(cmp.Or(r.Reasoning, r.ReasoningContent)) }

// optionalText is a string that stays empty when a provider sends another type.
type optionalText string

func (t *optionalText) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = optionalText(s)
	}
	return nil
}

// lateError returns the error in a stream event, or in a body without choices,
// that a provider sent after it had answered HTTP 200; nil if there is none.
// Most send an error object, iFlytek a code and a message. The status is the
// code in it if that tells how to go on (login, limit, size), otherwise 200.
func lateError(event []byte) error {
	var e struct {
		Error   json.RawMessage   `json:"error"`
		Code    json.RawMessage   `json:"code"`
		Message optionalText      `json:"message"`
		Choices []json.RawMessage `json:"choices"`
	}
	if json.Unmarshal(event, &e) != nil {
		return nil
	}
	none := func(v json.RawMessage) bool {
		switch string(v) {
		case "", "null", "false", "0", `"0"`, `""`, "{}":
			return true
		}
		return false
	}
	if none(e.Error) && (none(e.Code) || e.Message == "" || len(e.Choices) > 0) {
		return nil
	}
	code := e.Code
	var inner struct {
		Code json.RawMessage `json:"code"`
	}
	if json.Unmarshal(e.Error, &inner) == nil && inner.Code != nil {
		code = inner.Code
	}
	he := &HTTPError{Status: http.StatusOK, Body: event}
	switch strings.Trim(string(code), `"`) {
	case "401":
		he.Status = http.StatusUnauthorized
	case "402":
		he.Status = http.StatusPaymentRequired
	case "403":
		he.Status = http.StatusForbidden
	case "413":
		he.Status = http.StatusRequestEntityTooLarge
	case "429":
		he.Status = http.StatusTooManyRequests
	}
	return he
}

// sseStreamChunk is one parsed chunk of an SSE stream.
type sseStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
			reasoning
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *usage `json:"usage"`

	// Some servers put finish_reason at the top level of the chunk.
	FinishReason string `json:"finish_reason"`
}

// parseSSE splits an SSE payload into event data strings and reports whether
// a [DONE] event was seen.
func parseSSE(body []byte) (events []string, done bool) {
	var data []string
	flush := func() {
		if len(data) > 0 {
			events = append(events, strings.Join(data, "\n"))
			data = nil
		}
	}

	for _, raw := range strings.Split(string(body), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, ":"):
			// comment lines are ignored
		case strings.HasPrefix(line, "data:"):
			value := strings.TrimPrefix(line, "data:")
			value = strings.TrimPrefix(value, " ")
			if value == "[DONE]" {
				flush()
				done = true
				return events, done
			}
			data = append(data, value)
		}
	}
	flush()
	return events, done
}

// parseChatStream consumes an SSE stream and accumulates the response.
// Deltas other than the content and reasoning of choices[0] are ignored. An
// error event fails the whole answer, and so does a stream that ends without
// [DONE] and without a finish_reason.
func parseChatStream(body []byte) (Response, error) {
	var result Response

	events, done := parseSSE(body)
	for _, event := range events {
		var chunk sseStreamChunk
		if err := json.Unmarshal([]byte(event), &chunk); err != nil {
			return Response{}, fmt.Errorf("decode stream event: %w", err)
		}
		if err := lateError([]byte(event)); err != nil {
			return Response{}, err
		}

		if len(chunk.Choices) > 0 {
			result.Text += chunk.Choices[0].Delta.Content
			result.Reasoning += chunk.Choices[0].Delta.text()
			if chunk.Choices[0].FinishReason != "" {
				result.FinishReason = chunk.Choices[0].FinishReason
			}
		}
		if chunk.FinishReason != "" {
			result.FinishReason = chunk.FinishReason
		}
		if chunk.Usage != nil {
			result.PromptTokens = chunk.Usage.PromptTokens
			result.CompletionTokens = chunk.Usage.CompletionTokens
		}
	}

	if !done && result.FinishReason == "" {
		return Response{}, errors.New("stream ended unexpectedly")
	}

	return result, nil
}

// chatCompletion is the JSON body of a non-streaming completion response.
type chatCompletion struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
			reasoning
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage usage `json:"usage"`
}

// parseChatCompletion parses a non-streaming completion response.
func parseChatCompletion(body []byte) (Response, error) {
	var completion chatCompletion
	if err := json.Unmarshal(body, &completion); err != nil {
		return Response{}, fmt.Errorf("decode completion response: %w", err)
	}
	if len(completion.Choices) == 0 {
		if err := lateError(body); err != nil {
			return Response{}, err
		}
		return Response{}, errors.New("chat response contains no choices")
	}

	return Response{
		Text:             completion.Choices[0].Message.Content,
		Reasoning:        completion.Choices[0].Message.text(),
		FinishReason:     completion.Choices[0].FinishReason,
		PromptTokens:     completion.Usage.PromptTokens,
		CompletionTokens: completion.Usage.CompletionTokens,
	}, nil
}
