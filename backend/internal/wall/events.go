package wall

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

const eventsFresh = 10 * time.Minute

// Events are today's and tomorrow's events from the planner (its /api/events and /api/calendars need no login at home),
// trimmed to what the wall shows.
type Events struct {
	// Fetch gets an address; tests replace it.
	Fetch func(ctx context.Context, url string) ([]byte, error)
	// Clock is for the answer's age and for which day it is; tests replace it.
	Clock func() time.Time

	planner string

	mu sync.Mutex // guards the fields below; never held while the planner is asked
	// answer is the last good one, only good for its own day; nil without one
	answer *eventsAnswer
	asked  time.Time
	today  time.Time
}

type eventsAnswer struct {
	Days []eventsDay `json:"days"`
}

type eventsDay struct {
	Date   string      `json:"date"`
	Events []wallEvent `json:"events"`
}

// wallEvent is an event on the wall: no place, no description. Start and End are as the planner sent them.
type wallEvent struct {
	Title  string `json:"title"`
	Start  string `json:"start"`
	End    string `json:"end"`
	AllDay bool   `json:"all_day"`
	Colors []any  `json:"colors"`
}

// NewEvents asks the planner at this address (PLANNER_URL); "" is none.
func NewEvents(plannerURL string) *Events {
	return &Events{Fetch: fetch, Clock: time.Now, planner: plannerURL}
}

// Days are the events of today and tomorrow. The answer is used for 10 minutes; when the planner fails, the last good one
// while it is for the same days. False: neither, or no planner.
func (e *Events) Days(ctx context.Context) (any, bool) {
	if e.planner == "" {
		return nil, false
	}
	// The age is measured with now as it is: the local time no longer has the monotonic clock
	now := e.Clock()
	year, month, day := now.In(time.Local).Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	e.mu.Lock()
	last, asked := e.answer, e.asked
	if last != nil && !e.today.Equal(today) {
		last = nil
	}
	e.mu.Unlock()
	if last != nil && now.Sub(asked) < eventsFresh {
		return last, true
	}
	answer, err := e.ask(ctx, today)
	if err != nil {
		var status neterr.Status
		if errors.As(err, &status) && status == http.StatusBadRequest {
			slog.Warn("The planner refused the hub (400): add the address in PLANNER_URL to its ALLOWED_HOSTS")
		}
		slog.Warn("Events from the planner failed", "error", neterr.Kind(err))
		return last, last != nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.answer, e.asked, e.today = answer, now, today
	return answer, true
}

func (e *Events) ask(ctx context.Context, today time.Time) (*eventsAnswer, error) {
	events, err := fetchJSON(ctx, e.Fetch, e.planner+"/api/events?from="+today.Format(time.DateOnly)+
		"&to="+today.AddDate(0, 0, 2).Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	calendars, err := fetchJSON(ctx, e.Fetch, e.planner+"/api/calendars")
	if err != nil {
		return nil, err
	}
	return shape(events, calendars, today)
}

// timed is an event with its start and end by the clock on the wall.
type timed struct {
	wallEvent
	begin, finish time.Time
}

// shape sorts the planner's events into today and tomorrow. Times by the clock on the wall are compared as if they were
// UTC: a day has no hour twice or missing then.
func shape(rawEvents, rawCalendars any, today time.Time) (*eventsAnswer, error) {
	var r reader
	colors := map[any]any{}
	for _, c := range as[[]any](&r, rawCalendars) {
		colors[r.plain(r.field(c, "id"))] = r.plain(r.field(c, "color"))
	}
	var events []timed
	for _, raw := range as[[]any](&r, rawEvents) {
		event := timed{wallEvent: wallEvent{
			Title: as[string](&r, r.field(raw, "title")), AllDay: as[bool](&r, r.field(raw, "all_day")),
			Start: as[string](&r, r.field(raw, "start")), End: as[string](&r, r.field(raw, "end")),
			Colors: []any{},
		}}
		event.begin, event.finish = r.onTheWall(event.Start, event.AllDay), r.onTheWall(event.End, event.AllDay)
		// An event without length still shows on its day
		if shortest := event.begin.Add(time.Minute); event.finish.Before(shortest) {
			event.finish = shortest
		}
		for _, id := range as[[]any](&r, r.field(raw, "calendar_ids")) {
			// One dot per colour: a person's two calendars share the person's colour
			if color, known := colors[r.plain(id)]; known && !slices.Contains(event.Colors, color) {
				event.Colors = append(event.Colors, color)
			}
		}
		events = append(events, event)
	}
	if r.err != nil {
		return nil, r.err
	}
	slices.SortStableFunc(events, func(a, b timed) int {
		if a.AllDay != b.AllDay {
			if a.AllDay {
				return -1
			}
			return 1
		}
		return cmp.Or(a.begin.Compare(b.begin), strings.Compare(a.Title, b.Title))
	})
	answer := &eventsAnswer{}
	for _, day := range []time.Time{today, today.AddDate(0, 0, 1)} {
		shown := eventsDay{Date: day.Format(time.DateOnly), Events: []wallEvent{}}
		for _, event := range events {
			if event.begin.Before(day.AddDate(0, 0, 1)) && event.finish.After(day) {
				shown.Events = append(shown.Events, event.wallEvent)
			}
		}
		answer.Days = append(answer.Days, shown)
	}
	return answer, nil
}

// The planner writes Python's isoformat; these are the forms of it, and those close to it, that fromisoformat reads.
// Seconds may have a fraction, which Go's parser takes without being told.
var moments = []string{
	"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02T15:04",
	"2006-01-02T15:04:05Z0700", time.DateOnly,
}

// onTheWall is what the house's clock and calendar show at this time, as a UTC time. A time with an offset or "Z" is
// turned to the house's zone, one without is in it; a date is its midnight.
func (r *reader) onTheWall(text string, isDate bool) time.Time {
	layouts := moments
	if isDate {
		layouts = []string{time.DateOnly}
	} else if len(text) > 10 && text[10] == ' ' {
		text = text[:10] + "T" + text[11:]
	}
	for _, layout := range layouts {
		if found, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			found = found.In(time.Local)
			year, month, day := found.Date()
			hour, minute, second := found.Clock()
			return time.Date(year, month, day, hour, minute, second, found.Nanosecond(), time.UTC)
		}
	}
	r.err = unexpected{}
	return time.Time{}
}
