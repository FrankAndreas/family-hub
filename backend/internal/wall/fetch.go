package wall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

const (
	// fetchTimeout is for one whole answer.
	fetchTimeout = 5 * time.Second
	// maxAnswer is far more than the weather or two days of events take.
	maxAnswer = 4 << 20
)

// client follows redirects as Go does by itself, but doesn't tell the next address where it comes from: the last one has
// the house's coordinates in it.
var client = &http.Client{CheckRedirect: func(next *http.Request, before []*http.Request) error {
	next.Header.Del("Referer")
	if len(before) >= 10 {
		return errors.New("too many redirects")
	}
	return nil
}}

// fetch gets the content at the address.
func fetch(ctx context.Context, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return send(client, request)
}

// send is the content of the request's answer.
func send(client *http.Client, request *http.Request) ([]byte, error) {
	request.Header.Set("User-Agent", "family-hub")
	answer, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer answer.Body.Close()
	if answer.StatusCode/100 != 2 {
		return nil, neterr.Status(answer.StatusCode)
	}
	content, err := io.ReadAll(io.LimitReader(answer.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxAnswer {
		return nil, tooLong{}
	}
	return content, nil
}

// The errors of an answer that came. The log has their type's name (neterr.Kind).
type (
	tooLong    struct{}
	unexpected struct{}
)

func (tooLong) Error() string    { return "the answer is too long" }
func (unexpected) Error() string { return "the answer has another shape" }

// fetchJSON is the JSON at the address, its numbers as they are written there. The answer is for everybody who asks next:
// that this request goes away doesn't end the fetch.
func fetchJSON(ctx context.Context, fetch func(context.Context, string) ([]byte, error), url string) (any, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
	defer cancel()
	content, err := fetch(ctx, url)
	if err != nil {
		return nil, err
	}
	in := json.NewDecoder(bytes.NewReader(content))
	in.UseNumber()
	var found any
	if err := in.Decode(&found); err != nil {
		return nil, err
	}
	if _, err := in.Token(); err != io.EOF {
		return nil, unexpected{} // something after the JSON
	}
	return found, nil
}

// reader takes JSON apart. After the first thing that isn't there or is something else, err is set and what it returns
// means nothing.
type reader struct{ err error }

func as[T any](r *reader, v any) T {
	found, ok := v.(T)
	if !ok {
		r.err = unexpected{}
	}
	return found
}

// field is the object's value with exactly this name; it may be null.
func (r *reader) field(object any, name string) any {
	value, there := as[map[string]any](r, object)[name]
	if !there {
		r.err = unexpected{}
	}
	return value
}

// item is the list's value at i; it may be null.
func (r *reader) item(list any, i int) any {
	items := as[[]any](r, list)
	if i >= len(items) {
		r.err = unexpected{}
		return nil
	}
	return items[i]
}

// plain is the value if it is no list or object: only such values can be compared, and be keys of a map.
func (r *reader) plain(v any) any {
	switch v.(type) {
	case []any, map[string]any:
		r.err = unexpected{}
		return nil
	}
	return v
}
