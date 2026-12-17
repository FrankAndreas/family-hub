// Package apierr answers errors in the API's contract shape: {"detail": "<code>"},
// or {"detail": {"code": "<code>", <params>}} when the text needs values.
package apierr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// Error is an error answer. Returned from a Huma handler it is written as it is (huma.StatusError), with Headers
// (huma.HeadersError).
type Error struct {
	Status  int         `json:"-"`
	Detail  any         `json:"detail"`
	Headers http.Header `json:"-"`
}

func (e *Error) Error() string {
	if code, ok := e.Detail.(string); ok {
		return code
	}
	if params, ok := e.Detail.(map[string]any); ok {
		if code, ok := params["code"].(string); ok {
			return code
		}
	}
	// A validation failure: the list of what was wrong
	return http.StatusText(e.Status)
}

func (e *Error) GetStatus() int          { return e.Status }
func (e *Error) GetHeaders() http.Header { return e.Headers }

// New is the error `code` with HTTP status `status`; params (may be nil) are the values the text needs.
func New(status int, code string, params map[string]any) error {
	if len(params) == 0 {
		return &Error{Status: status, Detail: code}
	}
	detail := map[string]any{"code": code}
	for k, v := range params {
		detail[k] = v
	}
	return &Error{Status: status, Detail: detail}
}

// Failed is a fault of the database, or the end of the request if that is what stopped the query, whatever the driver
// calls it (Write doesn't log that as a fault).
func Failed(ctx context.Context, doing string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %w", doing, err)
}

// Write answers err where no handler returns it (a middleware): an *Error as it is, anything else as Huma's 500,
// logged with its text (newError), which the answer doesn't have.
func Write(api huma.API, ctx huma.Context, err error) {
	var e *Error
	if !errors.As(err, &e) {
		_ = huma.WriteErr(api, ctx, http.StatusInternalServerError, "unexpected error occurred", err)
		return
	}
	for name, values := range e.Headers {
		for _, v := range values {
			ctx.AppendHeader(name, v)
		}
	}
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.Status)
	_ = api.Marshal(ctx.BodyWriter(), "application/json", e)
}

// How Huma words a missing property (validation.MsgExpectedRequiredProperty)
const (
	missingPrefix = "expected required property "
	missingSuffix = " to be present"
)

// ValidationItem is one entry of a 422's detail list: FastAPI's shape, but never with the value that was sent.
type ValidationItem struct {
	Type string `json:"type"`
	Loc  []any  `json:"loc"`
	Msg  string `json:"msg"`
}

func init() {
	// Huma's own failures (validation, an unreadable body, ...) answer in the contract's shape
	huma.NewError = newError
	// Arrays are never null in the document
	huma.DefaultArrayNullable = false
}

func newError(status int, msg string, errs ...error) huma.StatusError {
	if status >= http.StatusInternalServerError {
		// What a handler returned that isn't an answer of its own: the text of the errors only,
		// never the request
		attrs := []any{"status", status}
		hungUp := false
		for _, err := range errs {
			if err != nil {
				attrs = append(attrs, "error", err.Error())
				hungUp = hungUp || errors.Is(err, context.Canceled)
			}
		}
		// A client that went away mid-request (a page left while loading) is no fault of the app; nobody reads the 500
		if hungUp {
			slog.Debug(msg, attrs...)
		} else {
			slog.Error(msg, attrs...)
		}
	}
	// Huma answers a body that isn't JSON, or is missing, with 400; here that is a 422, too
	switch {
	case status == http.StatusBadRequest && msg == "validation failed":
		return &Error{Status: http.StatusUnprocessableEntity, Detail: []ValidationItem{
			{Type: "json_invalid", Loc: []any{"body"}, Msg: "JSON decode error"},
		}}
	case status == http.StatusBadRequest && msg == "request body is required":
		return &Error{Status: http.StatusUnprocessableEntity, Detail: []ValidationItem{
			{Type: "missing", Loc: []any{"body"}, Msg: "Field required"},
		}}
	case status != http.StatusUnprocessableEntity:
		return &Error{Status: status, Detail: msg}
	}
	items := make([]ValidationItem, 0, len(errs))
	for _, err := range errs {
		if err == nil {
			continue
		}
		item := ValidationItem{Type: "invalid", Loc: []any{"body"}, Msg: err.Error()}
		var detailer huma.ErrorDetailer
		if errors.As(err, &detailer) {
			d := detailer.ErrorDetail()
			item.Msg, item.Loc = d.Message, location(d.Location)
		}
		if strings.HasPrefix(item.Msg, missingPrefix) && strings.HasSuffix(item.Msg, missingSuffix) {
			// Huma reports the object, and names the property in the text; a 422's loc names the property
			name := strings.TrimSuffix(strings.TrimPrefix(item.Msg, missingPrefix), missingSuffix)
			item.Type, item.Loc, item.Msg = "missing", append(item.Loc, name), "Field required"
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		items = append(items, ValidationItem{Type: "invalid", Loc: []any{"body"}, Msg: msg})
	}
	return &Error{Status: status, Detail: items}
}

// location turns Huma's "body.items[2].title" into a 422's loc, ["body", "items", 2, "title"].
func location(path string) []any {
	loc := []any{}
	for _, part := range strings.Split(path, ".") {
		name, rest, _ := strings.Cut(part, "[")
		if name != "" {
			loc = append(loc, name)
		}
		for rest != "" {
			index, more, _ := strings.Cut(rest, "]")
			if n, err := strconv.Atoi(index); err == nil {
				loc = append(loc, n)
			} else {
				loc = append(loc, index)
			}
			_, rest, _ = strings.Cut(more, "[")
		}
	}
	if len(loc) == 0 {
		loc = append(loc, "body")
	}
	return loc
}

// Schema is what the API documents for an error: only the 422, as HTTPValidationError. The other
// errors' {"detail": code} stay undocumented there, as they do in the frontend's types.
func (Error) Schema(r huma.Registry) *huma.Schema {
	m := r.Map()
	m["ValidationError"] = &huma.Schema{
		Type:     "object",
		Required: []string{"loc", "msg", "type"},
		Properties: map[string]*huma.Schema{
			"loc":   {Type: "array", Items: &huma.Schema{AnyOf: []*huma.Schema{{Type: "string"}, {Type: "integer"}}}},
			"msg":   {Type: "string"},
			"type":  {Type: "string"},
			"input": {},
			"ctx":   {Type: "object"},
		},
	}
	m["HTTPValidationError"] = &huma.Schema{
		Type: "object",
		Properties: map[string]*huma.Schema{
			"detail": {Type: "array", Items: &huma.Schema{Ref: "#/components/schemas/ValidationError"}},
		},
	}
	return &huma.Schema{Ref: "#/components/schemas/HTTPValidationError"}
}
