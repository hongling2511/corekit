package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"github.com/hongling2511/corekit/errx"
	"github.com/hongling2511/corekit/log"
)

// envelope is the body of every response.
type envelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
	TraceID string `json:"trace_id"`
}

// listData is the data of a list response.
type listData[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total"`
}

// OK answers with 200 and the success envelope carrying data.
func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, envelope{Code: 0, Message: "OK", Data: data, TraceID: log.TraceID(c.Request.Context())})
}

// List answers with 200 and the success envelope whose data is
// {"items": [...], "total": n}; total is the size of the whole
// collection, not of the page items holds (see BindPage).
func List[T any](c *gin.Context, items []T, total int) {
	if items == nil {
		items = []T{}
	}
	OK(c, listData[T]{Items: items, Total: total})
}

// Fail answers with the failure envelope for err: the error code errx
// translates it to gives the HTTP status, code and message; data is null.
// An error without a registered code answers as errx.ErrInternal. The
// error itself, with its internal details, goes only to the log. When the
// response has already been written, Fail only logs.
//
// A context.DeadlineExceeded without a registered code (errx.ErrInternal
// chosen explicitly is kept), failed after the
// request's own deadline (see middleware.Timeout) has passed, answers as
// errx.ErrRequestTimeout. Likewise a context.Canceled without a registered
// code, failed after net/http cancelled the request because its client went
// away, answers as errx.ErrClientClosedRequest, 499, logged as a warning, not
// an error; a cancellation by the server side (a middleware's own context, a
// cancel cause, Start closing the server at once) keeps errx.ErrInternal.
// This needs the request to come through Server; see clientGone for what
// cannot be told apart.
func Fail(c *gin.Context, err error) {
	if err == nil {
		err = errors.New("httpx.Fail called with a nil error")
	}
	code := errx.Translate(err)
	ctx := c.Request.Context()
	if code == errx.ErrInternal && !errors.Is(err, errx.ErrInternal) { // no registered code
		switch {
		case errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded):
			code = errx.ErrRequestTimeout
		case errors.Is(err, context.Canceled) && clientGone(c):
			code = errx.ErrClientClosedRequest
		}
	}
	level := slog.LevelWarn
	if code.HTTPStatus() >= http.StatusInternalServerError {
		level = slog.LevelError
	}
	slog.Log(ctx, level, "request failed", "code", code.Code(), "error", err.Error())
	if c.Writer.Written() {
		c.Abort() // too late for an envelope
		return
	}
	c.AbortWithStatusJSON(code.HTTPStatus(), envelope{Code: code.Code(), Message: code.Message(), Data: nil, TraceID: log.TraceID(ctx)})
}

// Bind decodes the request into obj (by its Content-Type, with gin's binding
// and validation tags). A JSON body must be exactly one JSON document,
// optionally followed by whitespace. A failure is errx.ErrBind wrapping the
// cause, ready for Fail.
func Bind(c *gin.Context, obj any) error {
	if err := bind(c, obj); err != nil {
		return errx.ErrBind.Wrap(err, "bind request")
	}
	return nil
}

// BindJSON decodes the request body into obj as JSON, whatever the method,
// with gin's validation tags. A request with a body whose Content-Type is not
// application/json (in any case; parameters such as charset are allowed)
// fails with errx.ErrUnsupportedMediaType, with the type it got as its
// detail. A body of unknown length (chunked) counts as a body even if it
// turns out empty. Any other failure, a body known to be empty included, is
// errx.ErrBind wrapping the cause as with Bind. Either is ready for Fail.
func BindJSON(c *gin.Context, obj any) error {
	if ct := c.ContentType(); c.Request.ContentLength != 0 && !strings.EqualFold(ct, binding.MIMEJSON) {
		return errx.ErrUnsupportedMediaType.Wrap(nil, fmt.Sprintf("bind request: content type %q is not %s", ct, binding.MIMEJSON))
	}
	if err := bindJSON(c, obj); err != nil {
		return errx.ErrBind.Wrap(err, "bind request")
	}
	return nil
}

func bind(c *gin.Context, obj any) error {
	if binding.Default(c.Request.Method, c.ContentType()) != binding.JSON {
		return c.ShouldBind(obj)
	}
	return bindJSON(c, obj)
}

func bindJSON(c *gin.Context, obj any) error {
	if c.Request.Body == nil {
		return errors.New("empty request body")
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	var doc json.RawMessage
	if err := dec.Decode(&doc); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON document")
	}
	return binding.JSON.BindBody(body, obj)
}
