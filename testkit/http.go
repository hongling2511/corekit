package testkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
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
// request fails, ctx included, or the body is not an envelope (see
// decodeEnvelope): a JSON object whose code is an integer, message and
// trace_id strings, and data any value, null included.
func Do(ctx context.Context, t testing.TB, method, url, body string, header ...string) Response {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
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
	if err := decodeEnvelope(raw, &r.Body); err != nil {
		t.Fatalf("%s %s: the body is not an envelope: %v; body: %s", method, url, err, raw)
	}
	return r
}

// AssertOK checks that r is a success: status 200, the number 0 as code,
// message "OK", a data field (null allowed), and a trace ID that the
// X-Trace-Id header repeats. When data is not nil,
// it also decodes the envelope's data into it. It reports whether every
// check passed.
func AssertOK(t testing.TB, r Response, data any) bool {
	t.Helper()
	ok := check(t, r.Status == http.StatusOK, "status %d, want 200; body: %s", r.Status, r.Raw)
	ok = checkFields(t, r, 0) && ok
	ok = check(t, r.Body.Message == "OK", "message %q, want \"OK\"", r.Body.Message) && ok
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
	ok = checkFields(t, r, code) && ok
	ok = check(t, r.Body.Message == message, "message %q, want %q", r.Body.Message, message) && ok
	ok = check(t, string(r.Body.Data) == "null", "data %s, want null", r.Body.Data) && ok
	return checkTraceID(t, r) && ok
}

// decodeEnvelope decodes raw into env, rejecting what a zero field would
// otherwise pass for. The body must be a JSON object with all four fields:
// code a JSON integer, message and trace_id JSON strings (not null), data
// any JSON value, null included.
func decodeEnvelope(raw []byte, env *Envelope) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("null, not an object")
	}
	for _, f := range []struct {
		name string
		want func(json.RawMessage) bool
		kind string
	}{
		{"code", isInteger, "an integer"},
		{"message", isString, "a string"},
		{"data", func(json.RawMessage) bool { return true }, "any value"},
		{"trace_id", isString, "a string"},
	} {
		v, ok := fields[f.name]
		if !ok {
			return fmt.Errorf("no %s", f.name)
		}
		if !f.want(v) {
			return fmt.Errorf("%s is %s, want %s", f.name, v, f.kind)
		}
	}
	return json.Unmarshal(raw, env)
}

// isString reports whether v is a JSON string.
func isString(v json.RawMessage) bool {
	var s string
	return len(v) > 0 && v[0] == '"' && json.Unmarshal(v, &s) == nil
}

// isInteger reports whether v is a JSON number that is an integer.
func isInteger(v json.RawMessage) bool {
	var n int64
	return len(v) > 0 && v[0] != '"' && v[0] != 'n' && json.Unmarshal(v, &n) == nil
}

// checkFields checks that the body has every envelope field, its code being
// the JSON number code: a missing or null field does not pass for a zero.
func checkFields(t testing.TB, r Response, code int) bool {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(r.Raw), &fields); err != nil {
		return check(t, false, "body is not a JSON object: %s", r.Raw)
	}
	ok := true
	for _, name := range []string{"code", "message", "data", "trace_id"} {
		_, present := fields[name]
		ok = check(t, present, "field %q missing; body: %s", name, r.Raw) && ok
	}
	if raw, present := fields["code"]; present {
		// The integer itself: not a string, not null.
		ok = check(t, string(raw) == strconv.Itoa(code), "code %s, want the number %d", raw, code) && ok
	}
	return ok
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
