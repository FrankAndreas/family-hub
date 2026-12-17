package api_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/api"
	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/opt"
)

// spellings are keys that Go's JSON takes for this one.
func spellings(name string) (found []string) {
	for _, other := range []string{
		strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:],
		strings.ReplaceAll(name, "s", "ſ"), strings.ReplaceAll(name, "k", "K"),
	} {
		if other != name {
			found = append(found, other)
		}
	}
	return found
}

func TestOnlyExactKeysAreDecodedAtEveryDepth(t *testing.T) {
	item := func(task string, size int64) api.DeepItem { return api.DeepItem{Task: task, Size: size} }
	one := item("a", 1)
	for _, c := range []struct {
		body string
		want api.Deep
	}{
		{`{"task": "a", "TASK": "b", "taſk": "c", "tas` + "K" + `": "d", "more": {"task": 1}}`, api.Deep{Task: "a"}},
		{`{"TASK": "b", "taſk": "c", "tas` + "K" + `": "d", "task": "a"}`, api.Deep{Task: "a"}},
		{`{"taſk": "c"}`, api.Deep{}},
		{`{"task": "a"}`, api.Deep{Task: "a"}},
		{`{"base": "a", "BASE": "b"}`, api.Deep{DeepBase: api.DeepBase{Base: "a"}}},
		{`{"one": {"SIZE": 2, "task": "a", "size": 1, "ſize": 3}, "ONE": {"task": "b"}}`, api.Deep{One: &one}},
		{`{"many": [{"task": "a", "size": 1, "Task": "b"}, {"TASK": "b"}]}`, api.Deep{Many: []api.DeepItem{one, {}}}},
		// A map's keys are anything
		{`{"named": {"x": {"task": "a", "size": 1, "Size": 2}, "X": {"Task": "b"}}}`,
			api.Deep{Named: map[string]api.DeepItem{"x": one, "X": {}}}},
		{`{"maybe": {"task": "a", "size": 1, "TASK": "b"}}`, api.Deep{Maybe: opt.Of[api.DeepItem]{Set: true, Value: one}}},
		{`{"MAYBE": null}`, api.Deep{}},
		// Sent twice: the last counts alone, not a mixture, also when the first wouldn't do
		{`{"one": {"task": "too long", "size": 5}, "one": {"task": "a"}}`, api.Deep{One: &api.DeepItem{Task: "a"}}},
		{`{"one": {"size": "x", "size": 9007199254740993}}`, api.Deep{One: &api.DeepItem{Size: 9007199254740993}}},
		// The rest of a body stays as it came
		{" {\"task\": \"<ß \\u2028\\\"> \"}\n", api.Deep{Task: "<ß  \"> "}},
	} {
		w := apitest.New(t, nil)
		var got api.Deep
		api.AddDeepRoute(w.Handler, &got)
		w.Call("POST", "/api/_test/deep", c.body).Want(204, "")
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.body, got, c.want)
		}
	}
}

func TestBodiesThatDontDoAreStillRefused(t *testing.T) {
	w := apitest.New(t, nil)
	var got api.Deep
	api.AddDeepRoute(w.Handler, &got)
	for body, status := range map[string]int{
		``: 422, `{`: 422, `{"task": "a"} x`: 422, `[]`: 422, `null`: 422, `"task"`: 422,
		`{"one": []}`: 422, `{"many": {}}`: 422, `{"one": {"task": "too long"}}`: 422,
		`{"task": "` + strings.Repeat("a", 2000) + `"}`: 413,
		// Too long is too long, whatever would be left of it
		`{"more": "` + strings.Repeat("a", 2000) + `"}`: 413,
	} {
		if answer := w.Call("POST", "/api/_test/deep", body); answer.Status != status {
			t.Errorf("%.40s: %d %s, want %d", body, answer.Status, answer.Body, status)
		}
	}
	// A body that breaks off is no shorter body
	r := httptest.NewRequest("POST", "/api/_test/deep", io.MultiReader(strings.NewReader(`{}`), brokenOff{}))
	r.Header.Set(auth.AppHeader, auth.AppHeaderValue)
	rec := httptest.NewRecorder()
	w.Handler.ServeHTTP(rec, r)
	if rec.Code < 400 {
		t.Errorf("a body that broke off: %d", rec.Code)
	}
}

// What isn't said to be JSON isn't taken for it, also when it would do: as in Python, where a browser's form (text/plain
// needs no preflight) must not pass for one. Nor is JSON that isn't UTF-8: Go would put other characters in its place.
func TestOnlyJSONIsTakenForJSON(t *testing.T) {
	w := apitest.New(t, nil)
	w.Login(apitest.Admin)
	post := func(contentType, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/tiles", strings.NewReader(body))
		r.Header.Set(auth.AppHeader, auth.AppHeaderValue)
		r.Header.Set("Cookie", "hub_session="+w.Cookie("hub_session")+"; hub_manage="+w.Cookie("hub_manage"))
		if contentType != "" {
			r.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		w.Handler.ServeHTTP(rec, r)
		return rec
	}
	const tile = `{"name": "Chat", "local_url": "https://chat.local.example.org"}`
	for contentType, status := range map[string]int{
		"application/json": 201, "application/json; charset=utf-8": 201, "Application/JSON": 201, "application/vnd.hub+json": 201,
		"": 422, "text/plain": 422, "text/json": 422, "application/x-www-form-urlencoded": 422, "application/jsonp": 422, "json": 422,
	} {
		if rec := post(contentType, tile); rec.Code != status {
			t.Errorf("%q: %d %s, want %d", contentType, rec.Code, rec.Body, status)
		}
	}
	if rec := post("application/json", strings.Replace(tile, "Chat", "Ch\xfct", 1)); rec.Code != 422 {
		t.Errorf("not UTF-8: %d %s, want 422", rec.Code, rec.Body)
	}
	// Who may not send it at all hears that first
	w.Device().Call("POST", "/api/tiles", tile, apitest.Headers{"Content-Type": "text/plain"}).Want(401, "not_logged_in")
}

type brokenOff struct{}

func (brokenOff) Read([]byte) (int, error) { return 0, errors.New("connection lost") }

// sample is a value of the schema as JSON. A poisoned one also has, in each object, every key in other spellings and
// the exact one twice, with values that don't do.
func sample(t *testing.T, registry huma.Registry, schema *huma.Schema, poisoned bool, depth int) string {
	t.Helper()
	for schema.Ref != "" {
		schema = registry.SchemaFromRef(schema.Ref)
	}
	if depth > 8 {
		return "null"
	}
	switch schema.Type {
	case huma.TypeObject:
		others, isMap := schema.AdditionalProperties.(*huma.Schema)
		if len(schema.Properties) == 0 && !isMap {
			t.Errorf("an object whose keys the schema doesn't tell: %+v", schema)
		}
		var first, exact, last []string
		for name, property := range schema.Properties {
			exact = append(exact, quoted(name)+":"+sample(t, registry, property, poisoned, depth+1))
			if poisoned {
				first = append(first, quoted(name)+`:{"bad":1}`)
				for _, other := range spellings(name) {
					if schema.Properties[other] == nil {
						first = append(first, quoted(other)+`:{"bad":1}`)
						last = append(last, quoted(other)+`:{"bad":2}`)
					}
				}
			}
		}
		if isMap {
			exact = append(exact, `"any Key":`+sample(t, registry, others, poisoned, depth+1))
		}
		return "{" + strings.Join(append(append(first, exact...), last...), ",") + "}"
	case huma.TypeArray:
		one := sample(t, registry, schema.Items, poisoned, depth+1)
		return "[" + one + "," + one + "]"
	case huma.TypeString:
		return `"x"`
	case huma.TypeInteger, huma.TypeNumber, huma.TypeBoolean:
		return "1"
	}
	t.Errorf("a body of no known kind: %+v", schema)
	return "null"
}

func quoted(s string) string {
	text, _ := json.Marshal(s) // never fails
	return string(text)
}

// For the body of every route there is, so also for those that come later.
func TestNoRouteTakesAKeyInOtherLetters(t *testing.T) {
	w := apitest.New(t, nil)
	api.AddDeepRoute(w.Handler, &api.Deep{})
	w.Login(apitest.Admin)
	registry, bodies := api.BodySchemas(w.Handler)
	for _, known := range []string{"POST /api/login", "PUT /api/me/pin", "PATCH /api/me",
		"POST /api/people", "PATCH /api/people/{person_id}",
		"POST /api/tiles", "PATCH /api/tiles/{tile_id}", "PUT /api/tiles/order", "POST /api/_test/deep"} {
		if bodies[known] == nil {
			t.Errorf("%s isn't looked at", known)
		}
	}
	for route, schema := range bodies {
		var want, got any
		clean, poisoned := sample(t, registry, schema, false, 0), sample(t, registry, schema, true, 0)
		if err := json.Unmarshal([]byte(clean), &want); err != nil {
			t.Fatal(err)
		}
		kept := api.KnownKeys(registry, schema, []byte(poisoned))
		if err := json.Unmarshal(kept, &got); err != nil || !reflect.DeepEqual(got, want) ||
			strings.Contains(string(kept), "bad") {
			t.Errorf("%s: %s became %s (%v), want %s", route, poisoned, kept, err, clean)
		}

		// And the route itself: only wrong keys are no keys
		for schema.Ref != "" {
			schema = registry.SchemaFromRef(schema.Ref)
		}
		if schema.Type != huma.TypeObject {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		path = parameter.ReplaceAllString(path, "1")
		nothing := w.Call(method, path, "{}")
		for name := range schema.Properties {
			for _, other := range spellings(name) {
				// One of them fits no property
				for _, value := range []string{`"x"`, `1`, `{"bad": 1}`} {
					answer := w.Call(method, path, "{"+quoted(other)+":"+value+"}")
					if answer.Status != nothing.Status || string(answer.Body) != string(nothing.Body) {
						t.Errorf("%s with %q: %d %s, want %d %s as with {}", route, other,
							answer.Status, answer.Body, nothing.Status, nothing.Body)
					}
				}
			}
		}
	}
}
