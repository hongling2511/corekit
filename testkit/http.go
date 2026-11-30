package testkit

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Envelope is the body of every corekit HTTP response. It repeats httpx's
// envelope, and the X-Trace-Id header name middleware.TraceIDHeader, on
// purpose: importing them would pull gin into every test that uses testkit.
type Envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	TraceID string          `json:"trace_id"`
}

// Response is an HTTP response whose body is the envelope.
type Response struct {
	Status int
	Header http.Header
	Body   Envelope
	Raw    string // the body as received
}

// Do sends method url with body (none when empty, JSON otherwise) and the
// header name/value pairs, and decodes the envelope. It fails t when the
// request fails or the body is not an envelope.
func Do(t testing.TB, method, url, body string, header ...string) Response {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, url, err)
	}
	r := Response{Status: resp.StatusCode, Header: resp.Header, Raw: string(raw)}
	if err := json.Unmarshal(raw, &r.Body); err != nil {
		t.Fatalf("%s %s: the body is not an envelope: %v; body: %s", method, url, err, raw)
	}
	return r
}

// AssertOK checks that r is a success: status 200, code 0, message "OK",
// and a trace ID that the X-Trace-Id header repeats. When data is not nil,
// it also decodes the envelope's data into it. It reports whether every
// check passed.
func AssertOK(t testing.TB, r Response, data any) bool {
	t.Helper()
	ok := check(t, r.Status == http.StatusOK, "status %d, want 200; body: %s", r.Status, r.Raw)
	ok = check(t, r.Body.Code == 0 && r.Body.Message == "OK", "code %d %q, want 0 \"OK\"", r.Body.Code, r.Body.Message) && ok
	ok = checkTraceID(t, r) && ok
	if data != nil {
		err := json.Unmarshal(r.Body.Data, data)
		ok = check(t, err == nil, "decode data %s: %v", r.Body.Data, err) && ok
	}
	return ok
}

// AssertFail checks that r is the failure envelope of an error code: the
// status, the code and its message, null data, and a trace ID that the
// X-Trace-Id header repeats. It reports whether every check passed.
func AssertFail(t testing.TB, r Response, status, code int, message string) bool {
	t.Helper()
	ok := check(t, r.Status == status, "status %d, want %d; body: %s", r.Status, status, r.Raw)
	ok = check(t, r.Body.Code == code && r.Body.Message == message,
		"code %d %q, want %d %q", r.Body.Code, r.Body.Message, code, message) && ok
	ok = check(t, string(r.Body.Data) == "null", "data %s, want null", r.Body.Data) && ok
	return checkTraceID(t, r) && ok
}

func checkTraceID(t testing.TB, r Response) bool {
	t.Helper()
	return check(t, r.Body.TraceID != "" && r.Header.Get("X-Trace-Id") == r.Body.TraceID,
		"trace_id %q, X-Trace-Id %q: want the same, not empty", r.Body.TraceID, r.Header.Get("X-Trace-Id"))
}

func check(t testing.TB, cond bool, format string, args ...any) bool {
	t.Helper()
	if !cond {
		t.Errorf(format, args...)
	}
	return cond
}
