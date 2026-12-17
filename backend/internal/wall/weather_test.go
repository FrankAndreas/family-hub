package wall_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/apitest"
)

// The wall's weather: Open-Meteo, asked by the backend with rounded coordinates, cached.

const meteoAnswer = `{
	"current": {"temperature_2m": 4.3, "weather_code": 2},
	"daily": {
		"time": ["2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05"],
		"weather_code": [2, 3, 61, 71],
		"temperature_2m_max": [6.1, 7.0, 5.5, 1.2],
		"temperature_2m_min": [-1.0, 0.4, 2.0, -3.3],
		"precipitation_probability_max": [10, 20, 80, null]
	}
}`

// outside is a fake Open-Meteo or planner, and a clock the test moves.
type outside struct {
	calls  []string
	err    error
	answer func(url string) string
	now    time.Time
}

func (o *outside) fetch(_ context.Context, url string) ([]byte, error) {
	o.calls = append(o.calls, url)
	if o.err != nil {
		return nil, o.err
	}
	return []byte(o.answer(url)), nil
}

func (o *outside) clock() time.Time { return o.now }

func meteo(t *testing.T) (*apitest.World, *outside) {
	t.Helper()
	w := apitest.New(t, nil)
	o := &outside{answer: func(string) string { return meteoAnswer }, now: time.Now()}
	w.Weather.Fetch, w.Weather.Clock = o.fetch, o.clock
	return w, o
}

// located is meteo with the wall's coordinates set.
func located(t *testing.T) (*apitest.World, *outside) {
	t.Helper()
	w, o := meteo(t)
	w.Login(apitest.Admin)
	locate(w, 47.376887, 8.541694)
	return w, o
}

func locate(w *apitest.World, latitude, longitude float64) {
	settings := w.Get("/api/wall/settings").JSON()
	settings["latitude"], settings["longitude"] = latitude, longitude
	w.Call("PUT", "/api/wall/settings", settings).Want(200, "")
}

func TestWeatherParsed(t *testing.T) {
	w, _ := located(t)
	found := w.Get("/api/wall/weather").JSON()
	if want := map[string]any{"temperature": 4.3, "code": 2.0}; !reflect.DeepEqual(found["current"], want) {
		t.Errorf("current %v, want %v", found["current"], want)
	}
	days := found["days"].([]any)
	if len(days) != 4 {
		t.Fatalf("%d days, want 4", len(days))
	}
	want := map[string]any{"date": "2026-12-04", "code": 61.0, "max": 5.5, "min": 2.0, "rain": 80.0}
	if !reflect.DeepEqual(days[2], want) {
		t.Errorf("the third day %v, want %v", days[2], want)
	}
	if rain, there := days[3].(map[string]any)["rain"]; !there || rain != nil {
		t.Errorf("the fourth day's rain %v (%v), want null", rain, there)
	}
}

func TestNumbersFromOpenMeteoStayAsTheyAre(t *testing.T) {
	w, o := located(t)
	o.answer = func(string) string {
		return `{"current": {"temperature_2m": 3.0, "weather_code": -1}, "daily": {"time": ["2026-12-02"],
			"weather_code": [null], "temperature_2m_max": [3.0], "temperature_2m_min": [-1],
			"precipitation_probability_max": [12345678901234567890]}}`
	}
	got := strings.TrimSpace(string(w.Get("/api/wall/weather").Body))
	want := `{"current":{"temperature":3.0,"code":-1},"days":[{"date":"2026-12-02","code":null,"max":3.0,"min":-1,"rain":12345678901234567890}]}`
	if got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
}

func TestRequestUsesRoundedCoordinates(t *testing.T) {
	w, o := located(t)
	w.Get("/api/wall/weather")
	// As Python writes it
	want := "https://api.open-meteo.com/v1/forecast?latitude=47.38&longitude=8.54&current=temperature_2m,weather_code" +
		"&daily=weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max&forecast_days=4&timezone=auto"
	if len(o.calls) != 1 || o.calls[0] != want {
		t.Errorf("asked %q, want %q", o.calls, want)
	}
	// Whatever is stored, no more than two decimals leave the house
	w.Weather.Now(t.Context(), 46.123456, -7.5)
	if got := o.calls[1]; !strings.Contains(got, "latitude=46.12&longitude=-7.50&") {
		t.Errorf("asked %q", got)
	}
}

func TestWeatherCached30Minutes(t *testing.T) {
	w, o := located(t)
	w.Get("/api/wall/weather")
	o.now = o.now.Add(29 * time.Minute)
	w.Get("/api/wall/weather")
	if len(o.calls) != 1 {
		t.Errorf("%d calls after 29 minutes, want 1", len(o.calls))
	}
	o.now = o.now.Add(2 * time.Minute)
	w.Get("/api/wall/weather").Want(200, "")
	if len(o.calls) != 2 {
		t.Errorf("%d calls after 31 minutes, want 2", len(o.calls))
	}
}

func TestLastGoodWeatherKept6HoursOnError(t *testing.T) {
	w, o := located(t)
	w.Get("/api/wall/weather")
	o.err = errors.New("down at 47.38")
	o.now = o.now.Add(5 * time.Hour)
	if got := w.Get("/api/wall/weather"); got.Status != 200 || !strings.Contains(string(got.Body), "4.3") {
		t.Errorf("%d %s, want the last good answer", got.Status, got.Body)
	}
	if logged := w.Logs(); !strings.Contains(logged, "Weather from Open-Meteo failed") || strings.Contains(logged, "47.38") {
		t.Errorf("logged %q, want the kind of the error only", logged)
	}
}

func TestNoWeatherAfter6Hours(t *testing.T) {
	w, o := located(t)
	w.Get("/api/wall/weather")
	o.err = errors.New("down")
	o.now = o.now.Add(6*time.Hour + time.Minute)
	w.Get("/api/wall/weather").Want(404, "no_weather")
}

func TestWeatherErrorAtFirst404(t *testing.T) {
	w, o := located(t)
	o.err = errors.New("down")
	w.Get("/api/wall/weather").Want(404, "no_weather")
}

func TestNoLocation404(t *testing.T) {
	w, o := meteo(t)
	w.Get("/api/wall/weather").Want(404, "no_weather")
	if len(o.calls) != 0 {
		t.Errorf("asked %q without a place", o.calls)
	}
}

// The answer is for its place: after a move the old one isn't shown.
func TestWeatherIsOfThePlace(t *testing.T) {
	w, o := located(t)
	w.Get("/api/wall/weather").Want(200, "")
	locate(w, 46.2, 6.15)
	o.err = errors.New("down")
	w.Get("/api/wall/weather").Want(404, "no_weather")
}

// Whatever Open-Meteo answers: the last good answer, or a 404 without one.
func TestUnexpectedWeatherIsAFailure(t *testing.T) {
	w, o := located(t)
	answers := []string{
		``, `null`, `[]`, `"text"`, `{`, `{}`, `<html>`, meteoAnswer + `{}`,
		`{"current": null, "daily": null}`,
		`{"current": {"temperature_2m": 1, "weather_code": 2}, "daily": []}`,
		`{"current": {"temperature_2m": 1}, "daily": {"time": []}}`,
		`{"current": {"temperature_2m": 1, "weather_code": 2}, "daily": {"time": "2026-12-02"}}`,
		strings.Replace(meteoAnswer, "[2, 3, 61, 71]", "[2, 3, 61]", 1),
		strings.Replace(meteoAnswer, "[2, 3, 61, 71]", `{"0": 2}`, 1),
		strings.Replace(meteoAnswer, "temperature_2m_min", "Temperature_2m_min", 1),
	}
	try := func(status int) {
		t.Helper()
		for _, answer := range answers {
			o.answer = func(string) string { return answer }
			if got := w.Get("/api/wall/weather"); got.Status != status {
				t.Errorf("%q: %d %s, want %d", answer, got.Status, got.Body, status)
			}
		}
	}
	try(404)
	o.answer = func(string) string { return meteoAnswer }
	w.Get("/api/wall/weather").Want(200, "")
	o.now = o.now.Add(time.Hour)
	try(200)
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
