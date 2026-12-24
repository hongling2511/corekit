// Package sdk is the Go client of the corekit sample API. The client is
// generated from its OpenAPI document (cmd/sample/openapi.json); this file
// adds the constructor and turns failures into errors.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"
)

// defaultTimeout bounds a request sent without WithHTTPClient.
const defaultTimeout = 30 * time.Second

// Error is a failure the service answered.
type Error struct {
	HTTPStatus int
	Code       int    // the business error code (docs/errcodes.md)
	Message    string // for people
	TraceID    string // finds the request in the service's logs and traces
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s (code %d, trace %s)", e.Message, e.Code, e.TraceID)
}

// New returns a client of the service at the base URL server, such as
// https://api.example.com. Every method whose name ends in WithResponse
// returns an *Error (see errors.As) when the service answers a code other
// than 0, and another error when what answers is not the service; without
// an error, JSON200 of its response is set.
func New(server string, opts ...ClientOption) (*ClientWithResponses, error) {
	return NewClientWithResponses(server, append(opts, checkEnvelopes)...)
}

// WithToken sends token, from Login or Refresh, with every request.
func WithToken(token string) ClientOption {
	return WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+token)
		return nil
	})
}

func checkEnvelopes(c *Client) error {
	if c.Client == nil {
		c.Client = &http.Client{Timeout: defaultTimeout}
	}
	c.Client = envelopeChecker{c.Client}
	return nil
}

// envelopeChecker sends requests with next and returns an error for every
// response that is not a success envelope.
type envelopeChecker struct{ next HttpRequestDoer }

func (d envelopeChecker) Do(r *http.Request) (*http.Response, error) {
	resp, err := d.next.Do(r)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read the response: %w", err)
	}
	var e struct {
		Code    *int   `json:"code"`
		Message string `json:"message"`
		TraceID string `json:"trace_id"`
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" || json.Unmarshal(body, &e) != nil || e.Code == nil ||
		(*e.Code == 0) != (resp.StatusCode == http.StatusOK) {
		return nil, fmt.Errorf("%s %s: HTTP status %d with a body that is not the API's", r.Method, r.URL.Redacted(), resp.StatusCode)
	}
	if *e.Code != 0 {
		return nil, &Error{HTTPStatus: resp.StatusCode, Code: *e.Code, Message: e.Message, TraceID: e.TraceID}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}
