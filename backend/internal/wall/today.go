package wall

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

const (
	todayFresh = time.Minute
	// todayKept is how long the last good answer of an app that fails still counts: an update takes less.
	todayKept = 30 * time.Minute
	// keyHeader has WALL_KEY, by which the apps know the hub.
	keyHeader = "X-Wall-Key"
)

// Today is today's chores and the menu, from the chore app's and the meal planner's /api/wall (spec 2027-01-01 wall today).
type Today struct {
	// Fetch gets an address; tests replace it.
	Fetch func(ctx context.Context, url string) ([]byte, error)
	// Clock is for the answers' age and for which day it is; tests replace it.
	Clock func() time.Time

	chores app[choresAnswer]
	meals  app[[]menuDay]
}

// todayAnswer is what the wall shows. A nil list: that part is missing.
type todayAnswer struct {
	Date   string         `json:"date"`
	Chores []personChores `json:"chores"`
	Menu   []menuDay      `json:"menu"`
}

type choresAnswer struct {
	date   string
	people []personChores
}

// personChores is somebody who has chores today, and those still open. Color is null without one.
type personChores struct {
	Name  string   `json:"name"`
	Color *string  `json:"color"`
	Open  []string `json:"open"`
}

type menuDay struct {
	Date  string `json:"date"`
	Meals []meal `json:"meals"`
}

type meal struct {
	Slot  string `json:"slot"`
	Title string `json:"title"`
}

// NewToday asks the apps at these addresses (CHORES_URL, MEALS_URL; "" is none) with the key (WALL_KEY).
func NewToday(choresURL, mealsURL, key string) *Today {
	return &Today{
		Fetch: fetchWithKey(key), Clock: time.Now,
		chores: app[choresAnswer]{name: "chores", address: choresURL, read: readChores},
		meals:  app[[]menuDay]{name: "meals", address: mealsURL, read: readMenu},
	}
}

// Now is today's chores and the menu of today and tomorrow. False: there is neither.
func (t *Today) Now(ctx context.Context) (any, bool) {
	now := t.Clock()
	local := now.In(time.Local)
	today, tomorrow := local.Format(time.DateOnly), local.AddDate(0, 0, 1).Format(time.DateOnly)
	answer := todayAnswer{Date: today}
	// Both at once: one that doesn't answer doesn't keep the other waiting
	var both sync.WaitGroup
	both.Go(func() {
		if found, ok := t.chores.get(ctx, t.Fetch, now, today); ok && found.date == today && len(found.people) > 0 {
			answer.Chores = found.people
		}
	})
	both.Go(func() {
		found, _ := t.meals.get(ctx, t.Fetch, now, today)
		for _, day := range found {
			if (day.Date == today || day.Date == tomorrow) && len(day.Meals) > 0 {
				answer.Menu = append(answer.Menu, day)
			}
		}
	})
	both.Wait()
	return answer, answer.Chores != nil || answer.Menu != nil
}

// app is one of the two, with its last good answer.
type app[T any] struct {
	name, address string
	read          func(*reader, any) T

	mu    sync.Mutex // guards the fields below; never held while the app is asked
	last  T
	asked time.Time
	day   string // the day it was asked on; "" before the first answer
}

// get is the app's answer: for a minute the last one, unless that is from another day; when the app fails, the last one
// for 30 minutes. False: none, or no such app.
func (a *app[T]) get(ctx context.Context, fetch func(context.Context, string) ([]byte, error), now time.Time, today string) (T, bool) {
	var none T
	if a.address == "" {
		return none, false
	}
	a.mu.Lock()
	last, asked, day := a.last, a.asked, a.day
	a.mu.Unlock()
	if day == today && now.Sub(asked) < todayFresh {
		return last, true
	}
	raw, err := fetchJSON(ctx, fetch, a.address+"/api/wall")
	var found T
	if err == nil {
		var r reader
		found = a.read(&r, raw)
		err = r.err
	}
	if err != nil {
		var status neterr.Status
		if errors.As(err, &status) && (status == http.StatusForbidden || status == http.StatusNotFound) {
			slog.Warn("An app gave the wall nothing: it needs its newest version and the hub's WALL_KEY", "app", a.name, "error", neterr.Kind(err))
		} else {
			slog.Warn("An app gave the wall nothing", "app", a.name, "error", neterr.Kind(err))
		}
		return last, day != "" && now.Sub(asked) < todayKept
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.last, a.asked, a.day = found, now, today
	return found, true
}

func readChores(r *reader, raw any) choresAnswer {
	found := choresAnswer{date: as[string](r, r.field(raw, "date"))}
	for _, p := range as[[]any](r, r.field(raw, "people")) {
		person := personChores{Name: as[string](r, r.field(p, "name")), Open: []string{}}
		if color := r.field(p, "color"); color != nil {
			text := as[string](r, color)
			person.Color = &text
		}
		for _, title := range as[[]any](r, r.field(p, "open")) {
			person.Open = append(person.Open, as[string](r, title))
		}
		found.people = append(found.people, person)
	}
	return found
}

func readMenu(r *reader, raw any) (found []menuDay) {
	for _, d := range as[[]any](r, r.field(raw, "days")) {
		day := menuDay{Date: as[string](r, r.field(d, "date"))}
		for _, m := range as[[]any](r, r.field(d, "meals")) {
			day.Meals = append(day.Meals, meal{as[string](r, r.field(m, "slot")), as[string](r, r.field(m, "title"))})
		}
		found = append(found, day)
	}
	return found
}

// fetchWithKey gets an address with the key. It follows no redirect: the key is for that address alone.
func fetchWithKey(key string) func(context.Context, string) ([]byte, error) {
	direct := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, url string) ([]byte, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set(keyHeader, key)
		return send(direct, request)
	}
}
