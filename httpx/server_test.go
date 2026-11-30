package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/hongling2511/corekit/httpx"
	"github.com/hongling2511/corekit/obs"
)

func init() { gin.SetMode(gin.ReleaseMode) }

// lockedBuffer is a bytes.Buffer safe to read while handlers log.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// harness is an httpx.Server whose route GET /wait waits until its request
// context ends, then fails with that context's error, as a call into a
// dependency would. It captures the default logger and the server's metrics.
// It serves /wait once.
type harness struct {
	srv     *httpx.Server
	admin   *obs.Admin
	logs    *lockedBuffer
	entered chan struct{} // closed once /wait is waiting
}

func newHarness(t *testing.T, opts *httpx.Options, optional ...gin.HandlerFunc) *harness {
	t.Helper()
	logs := &lockedBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if opts == nil {
		opts = httpx.NewOptions()
	}
	tracer, err := obs.NewTracer(context.Background(), obs.NewTracingOptions(), "test")
	require.NoError(t, err)
	metrics := obs.NewMetrics()
	h := &harness{admin: obs.NewAdmin(obs.NewAdminOptions(), metrics), logs: logs, entered: make(chan struct{})}
	h.srv = httpx.New(opts, tracer, metrics, func(r gin.IRouter) {
		r.GET("/wait", func(c *gin.Context) {
			close(h.entered)
			ctx := c.Request.Context()
			<-ctx.Done()
			httpx.Fail(c, fmt.Errorf("dependency: %w", ctx.Err()))
		})
	}, optional...)
	return h
}

// logLine is one JSON record of the default logger.
type logLine struct {
	Level  string `json:"level"`
	Msg    string `json:"msg"`
	Code   int    `json:"code"`
	Status int    `json:"status"`
}

// waitForAccessLog returns every record logged once the access log of /wait
// has been written.
func (h *harness) waitForAccessLog(t *testing.T) []logLine {
	t.Helper()
	var lines []logLine
	require.Eventually(t, func() bool {
		lines = nil
		done := false
		for _, raw := range strings.Split(strings.TrimSpace(h.logs.String()), "\n") {
			var l logLine
			if json.Unmarshal([]byte(raw), &l) == nil {
				lines = append(lines, l)
				done = done || l.Msg == "http request"
			}
		}
		return done
	}, 5*time.Second, 10*time.Millisecond, "no access log; logs: %s", h.logs)
	return lines
}

// assertInternalError checks that /wait was recorded as an internal error:
// an ERROR record with code 100001, the access log and the metrics with 500.
func (h *harness) assertInternalError(t *testing.T) {
	t.Helper()
	h.assertRecorded(t, "ERROR", 100001, http.StatusInternalServerError)
}

// assertRecorded checks the level and code of the one "request failed"
// record of /wait, and the status of its access log and metrics.
func (h *harness) assertRecorded(t *testing.T, level string, code, status int) {
	t.Helper()
	var failed []logLine
	for _, l := range h.waitForAccessLog(t) {
		switch l.Msg {
		case "request failed":
			failed = append(failed, l)
		case "http request":
			assert.Equal(t, status, l.Status, "access log status")
		}
	}
	require.Len(t, failed, 1, h.logs.String())
	assert.Equal(t, level, failed[0].Level)
	assert.Equal(t, code, failed[0].Code)
	rec := httptest.NewRecorder()
	h.admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	var requests []string
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if strings.HasPrefix(line, "http_server_requests_total{") {
			requests = append(requests, line)
		}
	}
	assert.Equal(t, []string{fmt.Sprintf(`http_server_requests_total{method="GET",route="/wait",status="%d"} 1`, status)}, requests)
}

// get requests /wait from ts and decodes the envelope it answers with.
func get(t *testing.T, ts *httptest.Server) (status, code int) {
	t.Helper()
	resp, err := ts.Client().Get(ts.URL + "/wait")
	require.NoError(t, err, "the client is still there and reads the answer")
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var env struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(raw, &env), "body: %s", raw)
	return resp.StatusCode, env.Code
}

func TestServerSideCancellationWithACauseIsNotAClientDisconnect(t *testing.T) {
	h := newHarness(t, nil)
	base, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	ts := httptest.NewUnstartedServer(h.srv)
	ts.Config.BaseContext = func(net.Listener) context.Context { return base }
	ts.Start()
	defer ts.Close()
	go func() {
		<-h.entered
		cancel(errors.New("server draining"))
	}()

	status, code := get(t, ts)

	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, 100001, code)
	h.assertInternalError(t)
}

func TestCancellationOfAContextAMiddlewareDerivedIsNotAClientDisconnect(t *testing.T) {
	var h *harness
	h = newHarness(t, nil, func(c *gin.Context) {
		ctx, cancel := context.WithCancel(c.Request.Context())
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		go func() {
			<-h.entered
			cancel() // a plain cancel, with no cause, as net/http's own
		}()
		c.Next()
	})
	ts := httptest.NewServer(h.srv)
	defer ts.Close()

	status, code := get(t, ts)

	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, 100001, code)
	h.assertInternalError(t)
}

func TestForcedCloseOfTheServerIsNotAClientDisconnect(t *testing.T) {
	opts := httpx.NewOptions()
	opts.Addr = "127.0.0.1:0"
	h := newHarness(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan error, 1)
	go func() { started <- h.srv.Start(ctx) }()
	var addr string
	require.Eventually(t, func() bool {
		var l struct {
			Msg  string `json:"msg"`
			Addr string `json:"addr"`
		}
		_ = json.Unmarshal([]byte(strings.SplitN(h.logs.String(), "\n", 2)[0]), &l)
		addr = l.Addr
		return l.Msg == "http server listening"
	}, 5*time.Second, 10*time.Millisecond)
	answered := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/wait")
		if err == nil {
			_ = resp.Body.Close()
		}
		answered <- err
	}()
	<-h.entered

	cancel() // Start's context ends: the server closes at once, connections included
	require.NoError(t, <-started)
	require.Error(t, <-answered, "the connection is closed under the client")

	h.assertInternalError(t)
}

func TestClientGoingAwayIsRecordedAsClientClosedRequest(t *testing.T) {
	h := newHarness(t, nil)
	ts := httptest.NewServer(h.srv)
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/wait", nil)
	require.NoError(t, err)
	go func() {
		<-h.entered
		cancel()
	}()

	resp, err := ts.Client().Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, context.Canceled)

	h.assertRecorded(t, "WARN", 100010, 499)
}
