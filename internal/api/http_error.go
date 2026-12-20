package api

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	// maxHTTPErrorBodyBytes limits how much of an error response body is
	// kept in *HTTPError.Body.
	maxHTTPErrorBodyBytes = 64 << 10
	// maxErrorExcerptLen limits the body excerpt in HTTPError.Error.
	maxErrorExcerptLen = 300
)

// HTTPError describes a non-2xx response from the API.
//
// The error message contains the status and a short excerpt of the response
// body. It never contains the Authorization header or the API key.
type HTTPError struct {
	Status int
	Header http.Header
	Body   []byte
}

// Error implements error.
func (e *HTTPError) Error() string {
	message := fmt.Sprintf("HTTP %d", e.Status)
	excerpt := strings.TrimSpace(string(e.Body))
	if runes := []rune(excerpt); len(runes) > maxErrorExcerptLen {
		excerpt = string(runes[:maxErrorExcerptLen])
	}
	if excerpt != "" {
		message += ": " + excerpt
	}
	return message
}
