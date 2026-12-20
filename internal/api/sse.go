package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// usage is the token usage block of a completion.
type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// sseStreamChunk is one parsed chunk of an SSE stream.
type sseStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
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
// Deltas other than choices[0].delta.content (for example reasoning
// deltas) are ignored. A stream that ends without [DONE] and without a
// finish_reason is an error.
func parseChatStream(body []byte) (Response, error) {
	var result Response

	events, done := parseSSE(body)
	for _, event := range events {
		var chunk sseStreamChunk
		if err := json.Unmarshal([]byte(event), &chunk); err != nil {
			return Response{}, fmt.Errorf("decode stream event: %w", err)
		}

		if len(chunk.Choices) > 0 {
			result.Text += chunk.Choices[0].Delta.Content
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
		return Response{}, errors.New("chat response contains no choices")
	}

	return Response{
		Text:             completion.Choices[0].Message.Content,
		FinishReason:     completion.Choices[0].FinishReason,
		PromptTokens:     completion.Usage.PromptTokens,
		CompletionTokens: completion.Usage.CompletionTokens,
	}, nil
}
