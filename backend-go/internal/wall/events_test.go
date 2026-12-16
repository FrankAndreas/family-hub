package wall_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/neterr"
	"github.com/frankandreas/family-hub/backend/internal/wall"
)

// The wall's calendar: today's and tomorrow's events from the planner, trimmed to what the wall shows, cached.

const plannerURL = "http://192.168.1.5:8090"

// at is a time on that day of December 2026, as the planner writes it: with its offset.
func at(day, hour, minute int) string {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.Local).Format(time.RFC3339)
}

func event(title, start, end string, allDay bool, calendars ...int) map[string]any {
	if calendars == nil {
		calendars = []int{1}
	}
	return map[string]any{
		"key": title + "|" + start, "uid": title, "title": title, "start": start, "end": end, "all_day": allDay,
		"location": "Hallenbad", "description": "secret notes", "calendar_ids": calendars,
	}
}

// fakePlanner answers /api/events and /api/calendars; its clock starts on 2 December 2026 at noon.
type fakePlanner struct {
	outside
	events, calendars string
}

func planner(t *testing.T) (*apitest.World, *fakePlanner) {
	t.Helper()
	w := apitest.New(t, map[string]string{"PLANNER_URL": plannerURL})
	p := &fakePlanner{events: "[]", calendars: `[{"id": 1, "color": "#ff0000"}, {"id": 2, "color": "#00ff00"}]`}
	p.now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	p.answer = func(url string) string {
		if strings.HasSuffix(url, "/api/calendars") {
			return p.calendars
		}
		return p.events
	}
	w.Events.Fetch, w.Events.Clock = p.fetch, p.clock
	return w, p
}

func (p *fakePlanner) has(t *testing.T, events ...map[string]any) {
	t.Helper()
	p.events = asJSON(t, events)
}

type wallDay struct {
	Date   string
	Events []map[string]any
}

func days(t *testing.T, w *apitest.World) []wallDay {
	t.Helper()
	got := w.Get("/api/wall/events")
	got.Want(200, "")
	var found struct{ Days []wallDay }
	got.Decode(&found)
	if len(found.Days) != 2 {
		t.Fatalf("%d days, want 2: %s", len(found.Days), got.Body)
	}
	return found.Days
}

func titles(day wallDay) (found []string) {
	for _, e := range day.Events {
		found = append(found, e["title"].(string))
	}
	return found
}

func TestAsksForTodayAndTomorrow(t *testing.T) {
	w, p := planner(t)
	w.Get("/api/wall/events")
	want := []string{plannerURL + "/api/events?from=2026-12-02&to=2026-12-04", plannerURL + "/api/calendars"}
	if !slices.Equal(p.calls, want) {
		t.Errorf("asked %q, want %q", p.calls, want)
	}
}

func TestTrimmedFields(t *testing.T) {
	w, p := planner(t)
	p.has(t, event("Schwimmen", at(2, 7, 30), at(2, 8, 30), false))
	found := days(t, w)
	if found[0].Date != "2026-12-02" || found[1].Date != "2026-12-03" {
		t.Errorf("days %s, %s", found[0].Date, found[1].Date)
	}
	want := []map[string]any{{
		"title": "Schwimmen", "start": "2026-12-02T07:30:00+01:00", "end": "2026-12-02T08:30:00+01:00", "all_day": false,
		"colors": []any{"#ff0000"},
	}}
	if !reflect.DeepEqual(found[0].Events, want) {
		t.Errorf("today %v, want %v", found[0].Events, want)
	}
	// An empty list, not null
	if found[1].Events == nil || len(found[1].Events) != 0 {
		t.Errorf("tomorrow %v, want an empty list", found[1].Events)
	}
}

func TestColorsFromCalendars(t *testing.T) {
	w, p := planner(t)
	// A calendar the planner doesn't list has none
	p.has(t, event("Elternabend", at(2, 18, 0), at(2, 19, 0), false, 2, 9, 1), event("Ohne", at(2, 20, 0), at(2, 21, 0), false, 9))
	found := days(t, w)[0].Events
	if got := found[0]["colors"]; !reflect.DeepEqual(got, []any{"#00ff00", "#ff0000"}) {
		t.Errorf("colors %v", got)
	}
	if got := found[1]["colors"]; !reflect.DeepEqual(got, []any{}) {
		t.Errorf("colors %v, want an empty list", got)
	}
}

// On every day it overlaps (an all-day end is exclusive, as is a time end at midnight); all-day first, then by start.
func TestMultiDayEventOnBothDays(t *testing.T) {
	w, p := planner(t)
	p.has(t,
		event("Ausflug", "2026-12-02", "2026-12-04", true),
		event("Nachtschicht", at(2, 23, 0), at(3, 1, 0), false),
		event("Bis Mitternacht", at(2, 22, 0), at(3, 0, 0), false),
		event("Morgen", "2026-12-03", "2026-12-04", true),
	)
	found := days(t, w)
	if got, want := titles(found[0]), []string{"Ausflug", "Bis Mitternacht", "Nachtschicht"}; !slices.Equal(got, want) {
		t.Errorf("today %q, want %q", got, want)
	}
	if got, want := titles(found[1]), []string{"Ausflug", "Morgen", "Nachtschicht"}; !slices.Equal(got, want) {
		t.Errorf("tomorrow %q, want %q", got, want)
	}
}

func TestEventsAtTheSameTimeByTitle(t *testing.T) {
	w, p := planner(t)
	p.has(t, event("b", at(2, 8, 0), at(2, 9, 0), false), event("Ä", at(2, 8, 0), at(2, 9, 0), false), event("B", at(2, 8, 0), at(2, 9, 0), false))
	if got := titles(days(t, w)[0]); !slices.Equal(got, []string{"B", "b", "Ä"}) {
		t.Errorf("%q", got)
	}
}

// An event without length still shows on its day, also at midnight.
func TestAnEventWithoutLength(t *testing.T) {
	w, p := planner(t)
	p.has(t, event("Punkt", at(3, 0, 0), at(3, 0, 0), false), event("Tag", "2026-12-02", "2026-12-02", true))
	found := days(t, w)
	if got := titles(found[0]); !slices.Equal(got, []string{"Tag"}) {
		t.Errorf("today %q", got)
	}
	if got := titles(found[1]); !slices.Equal(got, []string{"Punkt"}) {
		t.Errorf("tomorrow %q", got)
	}
}

// How Python reads the planner's times: with an offset or "Z" they are turned to the house's time, without one they are in
// it. The answer has them as they came. Checked with Python's datetime.
func TestTimesAsPythonReadsThem(t *testing.T) {
	late := func(day int) []int { return []int{2026, 12, day, 12} }
	for _, c := range []struct {
		start, end string
		now        []int
		today      bool
		tomorrow   bool
	}{
		{"2026-12-02T23:30:00+01:00", "2026-12-02T23:45:00+01:00", late(2), true, false},
		{"2026-12-02T22:30:00Z", "2026-12-02T22:45:00Z", late(2), true, false},
		{"2026-12-02T23:30:00Z", "2026-12-02T23:45:00Z", late(2), false, true},
		{"2026-12-02T18:30:00-05:00", "2026-12-02T18:45:00-05:00", late(2), false, true},
		{"2026-12-02T23:30:00", "2026-12-02T23:45:00", late(2), true, false},
		{"2026-12-02 23:30", "2026-12-02 23:45", late(2), true, false},
		{"2026-12-03", "2026-12-04", late(2), false, true},
		// Over the change to summer time (29 March, 02:00 → 03:00) and back (25 October, 03:00 → 02:00)
		{"2026-03-28T23:30:00Z", "2026-03-28T23:45:00Z", []int{2026, 3, 28, 12}, false, true},
		{"2026-03-29T21:59:00Z", "2026-03-29T22:00:00Z", []int{2026, 3, 29, 12}, true, false},
		{"2026-03-29T22:00:00Z", "2026-03-29T22:10:00Z", []int{2026, 3, 29, 12}, false, true},
		{"2026-03-29T02:30:00", "2026-03-29T02:45:00", []int{2026, 3, 28, 12}, false, true},
		{"2026-10-25T22:30:00Z", "2026-10-25T22:45:00Z", []int{2026, 10, 25, 12}, true, false},
		{"2026-10-25T23:00:00Z", "2026-10-25T23:30:00Z", []int{2026, 10, 25, 12}, false, true},
		// By the clock on the wall this one ends before it starts; it still shows
		{"2026-10-25T02:45:00+02:00", "2026-10-25T02:15:00+01:00", []int{2026, 10, 25, 12}, true, false},
	} {
		w, p := planner(t)
		p.now = time.Date(c.now[0], time.Month(c.now[1]), c.now[2], c.now[3], 0, 0, 0, time.Local)
		p.has(t, event("X", c.start, c.end, false))
		found := days(t, w)
		if today, tomorrow := len(found[0].Events) == 1, len(found[1].Events) == 1; today != c.today || tomorrow != c.tomorrow {
			t.Errorf("%s to %s: today %v, tomorrow %v; want %v, %v", c.start, c.end, today, tomorrow, c.today, c.tomorrow)
			continue
		}
		for _, e := range append(found[0].Events, found[1].Events...) {
			if e["start"] != c.start || e["end"] != c.end {
				t.Errorf("%s to %s became %s to %s", c.start, c.end, e["start"], e["end"])
			}
		}
	}
}

// The days are the calendar's, not 24 hours: also late on the day the clocks change, and just after midnight.
func TestDaysOverTheChangeOfTheClocks(t *testing.T) {
	for now, want := range map[string][2]string{
		"2026-03-28T23:30:00+01:00": {"2026-03-28", "2026-03-29"},
		"2026-03-29T00:30:00+01:00": {"2026-03-29", "2026-03-30"},
		"2026-03-29T23:30:00+02:00": {"2026-03-29", "2026-03-30"},
		"2026-10-24T23:30:00+02:00": {"2026-10-24", "2026-10-25"},
		"2026-10-25T00:30:00+02:00": {"2026-10-25", "2026-10-26"},
		"2026-10-25T23:30:00+01:00": {"2026-10-25", "2026-10-26"},
		"2026-12-31T23:30:00+01:00": {"2026-12-31", "2027-01-01"},
	} {
		w, p := planner(t)
		var err error
		if p.now, err = time.Parse(time.RFC3339, now); err != nil {
			t.Fatal(err)
		}
		if found := days(t, w); found[0].Date != want[0] || found[1].Date != want[1] {
			t.Errorf("%s: %s and %s, want %v", now, found[0].Date, found[1].Date, want)
		}
	}
}

func TestEventsCached10Minutes(t *testing.T) {
	w, p := planner(t)
	w.Get("/api/wall/events")
	p.now = p.now.Add(9 * time.Minute)
	w.Get("/api/wall/events")
	if len(p.calls) != 2 {
		t.Errorf("%d calls after 9 minutes, want 2", len(p.calls))
	}
	p.now = p.now.Add(2 * time.Minute)
	w.Get("/api/wall/events")
	if len(p.calls) != 4 {
		t.Errorf("%d calls after 11 minutes, want 4", len(p.calls))
	}
}

func TestOutageKeepsLastGoodSameDay(t *testing.T) {
	w, p := planner(t)
	p.has(t, event("Schwimmen", at(2, 7, 0), at(2, 8, 0), false))
	w.Get("/api/wall/events")
	p.err = errors.New("down")
	p.now = p.now.Add(time.Hour)
	if got := titles(days(t, w)[0]); !slices.Equal(got, []string{"Schwimmen"}) {
		t.Errorf("today %q", got)
	}
}

func TestOutageNewDay404(t *testing.T) {
	w, p := planner(t)
	w.Get("/api/wall/events").Want(200, "")
	p.err = errors.New("down")
	p.now = p.now.AddDate(0, 0, 1)
	w.Get("/api/wall/events").Want(404, "no_events")
}

func TestNoPlanner404(t *testing.T) {
	w := apitest.New(t, nil)
	w.Get("/api/wall/events").Want(404, "no_events")
	if w.Logs() != "" {
		t.Errorf("logged %q", w.Logs())
	}
}

// One person's two calendars (Google and iCloud) carry the person's one colour: one dot, not two.
func TestOneDotPerColour(t *testing.T) {
	w, p := planner(t)
	p.calendars = `[{"id": 1, "color": "#ff0000"}, {"id": 2, "color": "#ff0000"}, {"id": 3, "color": "#00ff00"}]`
	p.has(t, event("Fest", at(2, 18, 0), at(2, 19, 0), false, 1, 2, 3))
	if got := days(t, w)[0].Events[0]["colors"]; !reflect.DeepEqual(got, []any{"#ff0000", "#00ff00"}) {
		t.Errorf("colors %v", got)
	}
}

func TestCacheKeepsOnlyToday(t *testing.T) {
	w, p := planner(t)
	w.Get("/api/wall/events").Want(200, "")
	p.now = p.now.AddDate(0, 0, 1)
	w.Get("/api/wall/events").Want(200, "")
	p.err = errors.New("down")
	p.now = p.now.AddDate(0, 0, -1)
	w.Get("/api/wall/events").Want(404, "no_events")
}

// Whatever the planner answers: the last good answer, or a 404 without one.
func TestUnexpectedEventsAreAFailure(t *testing.T) {
	w, p := planner(t)
	good := event("Schwimmen", at(2, 7, 0), at(2, 8, 0), false)
	with := func(key string, value any) string {
		changed := map[string]any{}
		for k, v := range good {
			changed[k] = v
		}
		if changed[key] = value; value == nil {
			delete(changed, key)
		}
		return asJSON(t, []any{changed})
	}
	events := []string{
		``, `null`, `{}`, `{"detail": "x"}`, `<html>`, `[1]`, `[null]`, `[[]]`, `[] []`,
		with("start", nil), with("end", nil), with("title", nil), with("all_day", nil), with("calendar_ids", nil),
		with("start", 5), with("start", ""), with("start", "tomorrow"), with("start", "2026-02-30T07:30:00"),
		with("start", "2026-12-02T07:30:00z"), with("title", 5), with("all_day", "yes"), with("calendar_ids", 1),
		// Ids nothing can be looked up by
		with("calendar_ids", []any{[]int{1}}), with("calendar_ids", []any{map[string]int{}}),
		// Times where dates belong
		with("all_day", true),
	}
	calendars := []string{``, `null`, `{}`, `[1]`, `[{"id": 1}]`, `[{"color": "#ff0000"}]`, `[{"id": [1], "color": "#ff0000"}]`,
		`[{"id": 1, "color": {"r": 1}}]`}
	usual, usualCalendars := asJSON(t, []any{good}), p.calendars
	try := func(status int) {
		t.Helper()
		for _, answer := range events {
			p.events, p.calendars = answer, usualCalendars
			if got := w.Get("/api/wall/events"); got.Status != status {
				t.Errorf("events %s: %d %s, want %d", answer, got.Status, got.Body, status)
			}
		}
		for _, answer := range calendars {
			p.events, p.calendars = usual, answer
			if got := w.Get("/api/wall/events"); got.Status != status {
				t.Errorf("calendars %s: %d %s, want %d", answer, got.Status, got.Body, status)
			}
		}
	}
	try(404)
	p.events, p.calendars = usual, usualCalendars
	w.Get("/api/wall/events").Want(200, "")
	p.now = p.now.Add(time.Hour)
	try(200)
	if logged := w.Logs(); strings.Contains(logged, "Schwimmen") || strings.Contains(logged, "192.168") {
		t.Errorf("logged %q, want nothing of the events or the address", logged)
	}
}

func TestThePlannersRefusalIsExplained(t *testing.T) {
	w, p := planner(t)
	p.err = neterr.Status(503)
	w.Get("/api/wall/events").Want(404, "no_events")
	if logged := w.Logs(); strings.Contains(logged, "ALLOWED_HOSTS") || !strings.Contains(logged, "status 503") {
		t.Errorf("a 503 logged %q", logged)
	}
	p.err = neterr.Status(400)
	w.Get("/api/wall/events").Want(404, "no_events")
	if logged := w.Logs(); !strings.Contains(logged, "add the address in PLANNER_URL to its ALLOWED_HOSTS") {
		t.Errorf("a 400 logged %q", logged)
	}
}

func TestAHangingPlannerHoldsUpNobody(t *testing.T) {
	asked, over := make(chan struct{}, 1), make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		asked <- struct{}{}
		<-over
	}))
	defer hanging.Close()
	defer close(over)
	w := apitest.New(t, map[string]string{"PLANNER_URL": hanging.URL})
	w.Login(apitest.Admin)
	started, answered := time.Now(), make(chan *apitest.Response, 1)
	go func() { answered <- w.Device().Get("/api/wall/events") }()
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the planner isn't asked")
	}
	before := time.Now()
	w.Get("/api/me").Want(200, "")
	w.Get("/api/wall/config").Want(200, "")
	if took := time.Since(before); took > time.Second {
		t.Errorf("the others waited %s for the planner", took)
	}
	select {
	case got := <-answered:
		got.Want(404, "no_events")
		t.Logf("answered after %s", time.Since(started))
	case <-time.After(11 * time.Second):
		t.Error("no answer after 11 seconds")
	}
	if logged := w.Logs(); !strings.Contains(logged, "timeout") {
		t.Errorf("logged %q, want the timeout", logged)
	}
}

// What goes over the wire, also after a redirect: the name of the program, and nothing that tells where it was asked.
func TestWhatOthersGetToSee(t *testing.T) {
	var seen []http.Header
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header)
		switch r.URL.Path {
		case "/moved":
			http.Redirect(rw, r, "/there", http.StatusFound)
		case "/round":
			http.Redirect(rw, r, "/round", http.StatusFound)
		case "/there":
			fmt.Fprint(rw, "here")
		case "/large":
			_, _ = io.CopyN(rw, endless{}, wall.MaxAnswer+1)
		default:
			http.NotFound(rw, r)
		}
	}))
	defer server.Close()
	got, err := wall.Fetch(t.Context(), server.URL+"/moved?latitude=47.38")
	if err != nil || string(got) != "here" {
		t.Errorf("%q, %v", got, err)
	}
	if len(seen) != 2 {
		t.Fatalf("%d requests, want 2", len(seen))
	}
	for _, header := range seen {
		delete(header, "Accept-Encoding")
		if want := (http.Header{"User-Agent": {"family-hub"}}); !reflect.DeepEqual(header, want) {
			t.Errorf("sent %v, want %v", header, want)
		}
	}
	for _, path := range []string{"/missing", "/large", "/round"} {
		if got, err := wall.Fetch(t.Context(), server.URL+path); err == nil {
			t.Errorf("%s: %d bytes, want an error", path, len(got))
		}
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }
