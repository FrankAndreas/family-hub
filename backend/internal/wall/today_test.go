package wall_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

// The wall's chores and menu of today, from the two apps' /api/wall (spec 2027-01-01 wall today). Invented names.

const (
	choresURL = "http://192.168.1.5:8080"
	mealsURL  = "http://192.168.1.5:8085"

	someChores = `{"date": "2026-12-02", "people": [
		{"name": "Lena", "color": "#ff0000", "open": ["Tisch decken", "Zimmer"]}, {"name": "Mama", "color": null, "open": []}]}`
	choresShown = `[{"name":"Lena","color":"#ff0000","open":["Tisch decken","Zimmer"]},{"name":"Mama","color":null,"open":[]}]`
	someMeals   = `{"days": [{"date": "2026-12-02", "meals": [{"slot": "lunch", "title": "Resten"}, {"slot": "dinner", "title": "Suppe"}]},
		{"date": "2026-12-03", "meals": [{"slot": "dinner", "title": "Pizza"}]}]}`
	mealsShown = `[{"date":"2026-12-02","meals":[{"slot":"lunch","title":"Resten"},{"slot":"dinner","title":"Suppe"}]},` +
		`{"date":"2026-12-03","meals":[{"slot":"dinner","title":"Pizza"}]}]`
)

// twoApps are the chores and the meals; the hub asks both at once. Their clock starts on 2 December 2026 at noon.
type twoApps struct {
	mu            sync.Mutex
	calls         []string
	chores, meals string
	down          map[string]error // by the app's address
	now           time.Time
}

func (a *twoApps) fetch(_ context.Context, url string) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, url)
	app, ok := strings.CutSuffix(url, "/api/wall")
	if err := a.down[app]; err != nil {
		return nil, err
	}
	switch {
	case ok && app == choresURL:
		return []byte(a.chores), nil
	case ok && app == mealsURL:
		return []byte(a.meals), nil
	}
	return nil, neterr.Status(http.StatusNotFound)
}

func apps(t *testing.T) (*apitest.World, *twoApps) {
	t.Helper()
	w := apitest.New(t, map[string]string{"CHORES_URL": choresURL, "MEALS_URL": mealsURL, "WALL_KEY": "k"})
	a := &twoApps{chores: someChores, meals: someMeals, down: map[string]error{},
		now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)}
	w.Today.Fetch, w.Today.Clock = a.fetch, func() time.Time { return a.now }
	return w, a
}

// shows fails unless the wall gets these chores and this menu on that day.
func shows(t *testing.T, w *apitest.World, date, chores, menu string) {
	t.Helper()
	got := w.Get("/api/wall/today")
	got.Want(200, "")
	want := `{"date":"` + date + `","chores":` + chores + `,"menu":` + menu + `}`
	if body := strings.TrimSpace(string(got.Body)); body != want {
		t.Errorf("got  %s\nwant %s", body, want)
	}
}

func TestTodaysChoresAndMenu(t *testing.T) {
	w, _ := apps(t)
	shows(t, w, "2026-12-02", choresShown, mealsShown)
}

func TestOnePartMissingLeavesTheOther(t *testing.T) {
	for name, change := range map[string]func(*twoApps){
		"down":             func(a *twoApps) { a.down[choresURL] = errors.New("refused") },
		"an older version": func(a *twoApps) { a.down[choresURL] = neterr.Status(http.StatusNotFound) },
		"no JSON":          func(a *twoApps) { a.chores = "<html>" },
		"another shape":    func(a *twoApps) { a.chores = `{"date": "2026-12-02", "people": [{"name": 7}]}` },
		"a strange colour": func(a *twoApps) { a.chores = strings.Replace(someChores, `"#ff0000"`, "7", 1) },
		"nobody has any":   func(a *twoApps) { a.chores = `{"date": "2026-12-02", "people": []}` },
		"still yesterday":  func(a *twoApps) { a.chores = strings.Replace(someChores, "12-02", "12-01", 1) },
	} {
		t.Run(name, func(t *testing.T) {
			w, a := apps(t)
			change(a)
			shows(t, w, "2026-12-02", "null", mealsShown)
		})
	}
	t.Run("no menu", func(t *testing.T) {
		w, a := apps(t)
		a.meals = `{"days": [{"date": "2026-12-02", "meals": []}, {"date": "2026-12-03", "meals": []}]}`
		shows(t, w, "2026-12-02", choresShown, "null")
	})
}

func TestADayWithoutMealsIsLeftOut(t *testing.T) {
	w, a := apps(t)
	a.meals = `{"days": [{"date": "2026-12-01", "meals": [{"slot": "dinner", "title": "Gestern"}]}, {"date": "2026-12-02", "meals": []},
		{"date": "2026-12-03", "meals": [{"slot": "dinner", "title": "Pizza"}]}]}`
	shows(t, w, "2026-12-02", choresShown, `[{"date":"2026-12-03","meals":[{"slot":"dinner","title":"Pizza"}]}]`)
}

func TestNothingOfBothIsNotFound(t *testing.T) {
	w, a := apps(t)
	a.down[choresURL], a.down[mealsURL] = errors.New("refused"), errors.New("refused")
	w.Get("/api/wall/today").Want(404, "no_today")
}

func TestOnlyTheAppsThatAreSetUpAreAsked(t *testing.T) {
	w := apitest.New(t, map[string]string{"MEALS_URL": mealsURL, "WALL_KEY": "k"})
	a := &twoApps{meals: someMeals, now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)}
	w.Today.Fetch, w.Today.Clock = a.fetch, func() time.Time { return a.now }
	shows(t, w, "2026-12-02", "null", mealsShown)
	if len(a.calls) != 1 {
		t.Errorf("asked %v, want the meals alone", a.calls)
	}
}

func TestTodayIsKeptForAMinuteAndThroughAShortOutage(t *testing.T) {
	w, a := apps(t)
	shows(t, w, "2026-12-02", choresShown, mealsShown)
	a.chores = `{"date": "2026-12-02", "people": [{"name": "Lena", "color": null, "open": []}]}`
	a.now = a.now.Add(59 * time.Second)
	shows(t, w, "2026-12-02", choresShown, mealsShown)
	if len(a.calls) != 2 {
		t.Errorf("asked %v, want each app once", a.calls)
	}
	a.now = a.now.Add(time.Second)
	done := `[{"name":"Lena","color":null,"open":[]}]`
	shows(t, w, "2026-12-02", done, mealsShown)

	a.down[choresURL] = errors.New("refused")
	a.now = a.now.Add(29 * time.Minute)
	shows(t, w, "2026-12-02", done, mealsShown)
	a.now = a.now.Add(time.Minute)
	shows(t, w, "2026-12-02", "null", mealsShown)
}

// Over midnight the kept answers count only for the day they are for: yesterday's chores go, tomorrow's menu is today's
func TestTheNewDayAsksAgain(t *testing.T) {
	w, a := apps(t)
	a.now = time.Date(2026, 12, 2, 23, 59, 50, 0, time.Local)
	shows(t, w, "2026-12-02", choresShown, mealsShown)
	a.now = a.now.Add(15 * time.Second)
	a.down[mealsURL] = errors.New("refused")
	a.chores = strings.Replace(someChores, "12-02", "12-03", 1)
	shows(t, w, "2026-12-03", choresShown, `[{"date":"2026-12-03","meals":[{"slot":"dinner","title":"Pizza"}]}]`)
}

// The real way to the apps: the key goes to them, and nowhere they might point to
func TestTheKeyGoesToTheAppAlone(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the redirect was followed, with the key %q", r.Header.Get("X-Wall-Key"))
	}))
	defer elsewhere.Close()
	var key string
	meals := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("X-Wall-Key")
		_, _ = w.Write([]byte(someMeals))
	}))
	defer meals.Close()
	chores := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusFound))
	defer chores.Close()
	w := apitest.New(t, map[string]string{"CHORES_URL": chores.URL, "MEALS_URL": meals.URL, "WALL_KEY": "secret-key"})
	w.Today.Clock = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local) }
	shows(t, w, "2026-12-02", "null", mealsShown)
	if key != "secret-key" {
		t.Errorf("the key sent is %q", key)
	}
	if logged := w.Logs(); !strings.Contains(logged, "status 302") || strings.Contains(logged, "secret-key") {
		t.Errorf("logged %s", logged)
	}
}

func TestAWrongKeyIsNamedInTheLog(t *testing.T) {
	w, a := apps(t)
	a.down[mealsURL] = neterr.Status(http.StatusForbidden)
	shows(t, w, "2026-12-02", choresShown, "null")
	if logged := w.Logs(); !strings.Contains(logged, "WALL_KEY") || !strings.Contains(logged, "app=meals") {
		t.Errorf("logged %s", logged)
	}
}
