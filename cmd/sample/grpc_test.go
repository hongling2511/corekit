package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	samplev1 "github.com/hongling2511/corekit/cmd/sample/gen/sample/v1"
	"github.com/hongling2511/corekit/testkit"
)

// grpcArgs serve gRPC too, on a random local port.
var grpcArgs = []string{"--grpc.addr=127.0.0.1:0"}

// grpcAddr returns the address the gRPC server of s listens on.
func (s *serving) grpcAddr(t *testing.T) string {
	t.Helper()
	l := s.waitFor(t, "grpc server listening", "")
	var f struct {
		Addr string `json:"addr"`
	}
	require.NoError(t, json.Unmarshal([]byte(l.raw), &f))
	require.NotEmpty(t, f.Addr, l.raw)
	return f.Addr
}

// dial returns a connection to the gRPC server of s.
func (s *serving) dial(t *testing.T) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(s.grpcAddr(t), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// startGRPC starts serve with gRPC on a fresh database and returns it with
// the base URL of its HTTP port and a connection to its gRPC port.
func startGRPC(t *testing.T, env []string, args ...string) (s *serving, base string, conn *grpc.ClientConn) {
	t.Helper()
	s, base = startHTTP(t, env, append(append([]string{}, grpcArgs...), args...)...)
	return s, base, s.dial(t)
}

func TestGRPCGetUserServesTheSameUserAsHTTP(t *testing.T) {
	t.Parallel()
	_, base, conn := startGRPC(t, nil)
	users := samplev1.NewUserServiceClient(conn)
	var created user
	require.True(t, testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &created))

	got, err := users.GetUser(t.Context(), &samplev1.GetUserRequest{Id: created.ID})

	require.NoError(t, err)
	assert.Equal(t, created.ID, got.GetUser().GetId())
	assert.Equal(t, "ada", got.GetUser().GetName())
}

// rpcFailure is what a caller reads from a failed call: the gRPC status
// and the business error code and trace ID of its google.rpc.ErrorInfo.
type rpcFailure struct {
	Code      codes.Code
	Message   string
	ErrorCode int
	TraceID   string
}

// failure reads the failure of err, which must be a gRPC status carrying an
// ErrorInfo.
func failure(t *testing.T, err error) rpcFailure {
	t.Helper()
	require.Error(t, err)
	st, ok := status.FromError(err)
	require.True(t, ok, "not a gRPC status: %v", err)
	f := rpcFailure{Code: st.Code(), Message: st.Message()}
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			f.ErrorCode, err = strconv.Atoi(info.GetMetadata()["code"])
			require.NoError(t, err, "ErrorInfo code: %v", info)
			f.TraceID = info.GetMetadata()["trace_id"]
		}
	}
	return f
}

func TestGRPCBusinessErrorCarriesTheSameCodeAsHTTP(t *testing.T) {
	t.Parallel()
	_, base, conn := startGRPC(t, nil)
	users := samplev1.NewUserServiceClient(conn)
	viaHTTP := request(t, http.MethodGet, base+"/users/42", "")
	require.Equal(t, 110001, viaHTTP.Body.Code, viaHTTP.Raw)

	_, err := users.GetUser(t.Context(), &samplev1.GetUserRequest{Id: "42"})

	f := failure(t, err)
	assert.Equal(t, codes.NotFound, f.Code)
	assert.Equal(t, viaHTTP.Body.Code, f.ErrorCode)
	assert.Equal(t, viaHTTP.Body.Message, f.Message)
	assert.Regexp(t, `^[0-9a-f]{32}$`, f.TraceID)
}

// grpcLogs reads log lines until the access log of the call with traceID,
// and returns every line logged with that trace ID so far.
func grpcLogs(t *testing.T, s *serving, traceID string) []logLine {
	t.Helper()
	return requestLogs(t, s, traceID, "grpc request")
}

func TestGRPCContinuesTheUpstreamTraceAndLogsItsTraceID(t *testing.T) {
	t.Parallel()
	s, _, conn := startGRPC(t, nil)
	users := samplev1.NewUserServiceClient(conn)
	const upstream = "4bf92f3577b34da6a3ce929d0e0e4736"
	ctx := metadata.AppendToOutgoingContext(t.Context(), "traceparent", "00-"+upstream+"-00f067aa0ba902b7-01")
	var header metadata.MD

	_, err := users.GetUser(ctx, &samplev1.GetUserRequest{Id: "42"}, grpc.Header(&header))

	assert.Equal(t, upstream, failure(t, err).TraceID)
	assert.Equal(t, []string{upstream}, header.Get("x-trace-id"))
	var msgs []string
	for _, l := range grpcLogs(t, s, upstream) {
		assert.Equal(t, upstream, l.TraceID, l.raw)
		msgs = append(msgs, l.Msg)
	}
	assert.Contains(t, msgs, "request failed")
	assert.Contains(t, msgs, "grpc request")
}

func TestEveryGRPCCallGetsItsOwnTraceIDWithoutTraceparent(t *testing.T) {
	t.Parallel()
	s, _, conn := startGRPC(t, nil)
	users := samplev1.NewUserServiceClient(conn)

	seen := map[string]bool{}
	for range 2 {
		var header metadata.MD
		_, err := users.GetUser(t.Context(), &samplev1.GetUserRequest{Id: "42"}, grpc.Header(&header))
		traceID := failure(t, err).TraceID

		assert.Regexp(t, `^[0-9a-f]{32}$`, traceID)
		assert.Equal(t, []string{traceID}, header.Get("x-trace-id"))
		assert.False(t, seen[traceID], "trace IDs are unique")
		seen[traceID] = true
		access := grpcLogs(t, s, traceID)
		assert.NotEmpty(t, access)
	}
}

func TestGRPCCallMetricsAppearOnTheManagementPort(t *testing.T) {
	t.Parallel()
	s, base, conn := startGRPC(t, nil)
	users := samplev1.NewUserServiceClient(conn)
	admin := s.listening(t, "admin server listening")
	var created user
	require.True(t, testkit.AssertOK(t, request(t, http.MethodPost, base+"/users", `{"name": "ada"}`), &created))
	calls := map[string]struct {
		id string
		n  int
	}{"OK": {created.ID, 2}, "NotFound": {"42", 1}}
	key := func(name, code string) string {
		return name + `{code="` + code + `",method="/sample.v1.UserService/GetUser"}`
	}

	before := scrape(t, admin)
	for _, c := range calls {
		for range c.n {
			_, _ = users.GetUser(t.Context(), &samplev1.GetUserRequest{Id: c.id})
		}
	}
	after := scrape(t, admin)

	for name := range before {
		assert.False(t, strings.HasPrefix(name, "grpc_server_"), "no call before the test's own: %s", name)
	}
	for code, c := range calls {
		assert.Equal(t, float64(c.n), after[key("grpc_server_requests_total", code)], code)
		assert.Equal(t, float64(c.n), after[key("grpc_server_request_duration_seconds_count", code)], code)
		assert.Positive(t, after[key("grpc_server_request_duration_seconds_sum", code)], code)
	}
}

func TestGRPCCallsAuthenticateWithTheSameStrategyAsHTTP(t *testing.T) {
	t.Parallel()
	s, open, base := startAuth(t, grpcArgs...)
	users := samplev1.NewUserServiceClient(s.dial(t))
	ada := createUserWithPassword(t, open, "ada", "correct horse")
	tok := login(t, base, ada.ID, "correct horse")
	k := createAPIKey(t, open, ada.ID)
	const getUser = "/sample.v1.UserService/GetUser" // a call signs POST and its full method name
	get := func(header ...string) (*samplev1.GetUserResponse, error) {
		ctx := t.Context()
		if len(header) > 0 {
			ctx = metadata.AppendToOutgoingContext(ctx, header...)
		}
		return users.GetUser(ctx, &samplev1.GetUserRequest{Id: ada.ID})
	}

	for name, header := range map[string][]string{
		"no credentials":                 nil,
		"malformed token":                {"authorization", "Bearer not-a-jwt"},
		"wrong password":                 basicAuth(ada.ID, "wrong"),
		"unknown scheme":                 {"authorization", "Digest " + tok.Token},
		"hmac signed for another method": hmacAuth(t, k, http.MethodPost, "/sample.v1.UserService/ListUsers", "", time.Now()),
		"hmac signed for GET":            hmacAuth(t, k, http.MethodGet, getUser, "", time.Now()),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := get(header...)

			f := failure(t, err)
			assert.Equal(t, codes.Unauthenticated, f.Code)
			assert.Equal(t, 100003, f.ErrorCode)
			assert.Equal(t, "unauthenticated", f.Message)
		})
	}
	for name, header := range map[string][]string{
		"bearer token": {"authorization", "Bearer " + tok.Token},
		"basic":        basicAuth(ada.ID, "correct horse"),
		"hmac":         hmacAuth(t, k, http.MethodPost, getUser, "", time.Now()),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := get(header...)

			require.NoError(t, err)
			assert.Equal(t, "ada", got.GetUser().GetName())
		})
	}
	t.Run("the access log carries the caller", func(t *testing.T) {
		var header metadata.MD
		ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+tok.Token)
		_, err := users.GetUser(ctx, &samplev1.GetUserRequest{Id: ada.ID}, grpc.Header(&header))
		require.NoError(t, err)
		traceID := header.Get("x-trace-id")
		require.Len(t, traceID, 1)

		var msgs []string
		for _, l := range grpcLogs(t, s, traceID[0]) {
			assert.Equal(t, ada.ID, userIDOf(t, l), l.raw)
			msgs = append(msgs, l.Msg)
		}
		assert.Contains(t, msgs, "grpc request")
	})
}

func TestGRPCPanicAnswersInternalWithoutDetailsAndKeepsServing(t *testing.T) {
	t.Parallel()
	s, _, conn := startGRPC(t, demoRoutes)
	users, demo := samplev1.NewUserServiceClient(conn), samplev1.NewDemoServiceClient(conn)

	_, err := demo.Panic(t.Context(), &samplev1.PanicRequest{})

	f := failure(t, err)
	assert.Equal(t, codes.Internal, f.Code)
	assert.Equal(t, 100001, f.ErrorCode)
	assert.Equal(t, "internal error", f.Message)
	assert.NotContains(t, err.Error(), "demo panic")
	var msgs []string
	for _, l := range requestLogs(t, s, f.TraceID, "request failed") {
		msgs = append(msgs, l.Msg)
		switch l.Msg {
		case "panic recovered":
			assert.Contains(t, l.raw, "demo panic", "the panic goes to the log")
		case "grpc request":
			assert.Contains(t, l.raw, `"code":"Internal"`)
		}
	}
	assert.Equal(t, []string{"grpc request", "panic recovered", "request failed"}, msgs)

	_, err = users.GetUser(t.Context(), &samplev1.GetUserRequest{Id: "42"})
	assert.Equal(t, codes.NotFound, failure(t, err).Code, "the server keeps serving")
}

func TestGRPCUnregisteredErrorAnswersInternalWithoutDetails(t *testing.T) {
	t.Parallel()
	s, _, conn := startGRPC(t, demoRoutes)

	_, err := samplev1.NewDemoServiceClient(conn).Error(t.Context(), &samplev1.ErrorRequest{})

	f := failure(t, err)
	assert.Equal(t, codes.Internal, f.Code)
	assert.Equal(t, 100001, f.ErrorCode)
	assert.Equal(t, "internal error", f.Message)
	assert.NotContains(t, err.Error(), "10.0.0.7")
	lines := grpcLogs(t, s, f.TraceID)
	require.Len(t, lines, 2)
	assert.Equal(t, "request failed", lines[0].Msg)
	assert.Contains(t, lines[0].raw, "10.0.0.7", "the details go to the log")
}

// Not parallel: the new calls must be refused within the window the slow
// call keeps open, which load would shrink (see TestMain).
func TestGRPCServesBesideHTTPAndStopFinishesCallsInFlight(t *testing.T) {
	s, base, conn := startGRPC(t, demoRoutes)
	users, demo := samplev1.NewUserServiceClient(conn), samplev1.NewDemoServiceClient(conn)
	type answer struct {
		resp *samplev1.SlowResponse
		err  error
	}
	const wait = "3s" // the window in which the stop is under way
	done := make(chan answer, 1)
	go func() {
		resp, err := demo.Slow(t.Context(), &samplev1.SlowRequest{Wait: wait})
		done <- answer{resp, err}
	}()
	s.waitFor(t, "demo slow call waiting", "")
	testkit.AssertOK(t, request(t, http.MethodGet, base+"/users", ""), nil) // HTTP serves beside it

	require.NoError(t, s.Signal(t.Context(), syscall.SIGTERM))
	s.waitFor(t, "component stopping", "grpc")
	// The stop has begun: new calls are refused, polled until they are,
	// while the old call is still in flight.
	refused := false
	for deadline := time.Now().Add(2 * time.Second); !refused && time.Now().Before(deadline); {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		_, err := users.GetUser(ctx, &samplev1.GetUserRequest{Id: "42"})
		cancel()
		refused = status.Code(err) == codes.Unavailable
	}
	assert.True(t, refused, "new calls are refused once the stop has begun")
	select {
	case <-done:
		t.Fatal("the slow call ended before the new calls were refused; the window was missed")
	default:
	}
	var a answer
	select {
	case a = <-done:
	case <-time.After(testkit.WaitTimeout):
		t.Fatal("the call in flight was not answered")
	}
	code, events := s.exit(t)

	require.NoError(t, a.err, "the call in flight is answered")
	assert.Equal(t, wait, a.resp.GetWaited())
	_, err := http.Get(base + "/users")
	require.Error(t, err)
	assert.Equal(t, 0, code, s.Stderr())
	assert.Equal(t, []string{
		"component starting tracing",
		"component starting admin",
		"component starting http",
		"component starting grpc",
		"component starting second",
		"component starting drain",
	}, startEvents(events))
	assert.Contains(t, events, "component stopped grpc")
	assert.Contains(t, events, "component stopped http")
}

// startEvents returns the "component starting" events among events.
func startEvents(events []string) []string {
	var out []string
	for _, e := range events {
		if strings.HasPrefix(e, "component starting ") {
			out = append(out, e)
		}
	}
	return out
}

func TestGRPCUnknownMethodAnswersUnimplemented(t *testing.T) {
	t.Parallel()
	_, _, conn := startGRPC(t, nil)

	err := conn.Invoke(t.Context(), "/sample.v1.UserService/Nope", &samplev1.GetUserRequest{}, &samplev1.GetUserResponse{})

	assert.Equal(t, codes.Unimplemented, status.Code(err), err)
	assert.NotContains(t, err.Error(), "streaming", "an unknown method is not taken for a streaming call")
}
