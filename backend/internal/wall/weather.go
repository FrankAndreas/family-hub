package wall

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/neterr"
)

const (
	weatherFresh = 30 * time.Minute
	// weatherKept is how long the last good answer is shown when Open-Meteo fails.
	weatherKept = 6 * time.Hour
)

// Weather is the weather from Open-Meteo (no key), asked by the backend only.
type Weather struct {
	// Fetch gets an address; tests replace it.
	Fetch func(ctx context.Context, url string) ([]byte, error)
	// Clock is for the answers' age; tests replace it.
	Clock func() time.Time

	mu   sync.Mutex // guards last; never held while Open-Meteo is asked
	last map[place]forecast
}

type place struct{ latitude, longitude float64 }

type forecast struct {
	asked  time.Time
	answer weatherAnswer
}

// weatherAnswer is what the wall shows. The values are as Open-Meteo sent them.
type weatherAnswer struct {
	Current weatherNow   `json:"current"`
	Days    []weatherDay `json:"days"`
}

type weatherNow struct {
	Temperature any `json:"temperature"`
	Code        any `json:"code"`
}

type weatherDay struct {
	Date any `json:"date"`
	Code any `json:"code"`
	Max  any `json:"max"`
	Min  any `json:"min"`
	Rain any `json:"rain"`
}

// NewWeather has asked nothing yet.
func NewWeather() *Weather {
	return &Weather{Fetch: fetch, Clock: time.Now, last: map[place]forecast{}}
}

// Now is the weather at the place, rounded to two decimals (about a kilometre): only that leaves the house. The answer is
// used for 30 minutes; when Open-Meteo fails, the last good one for 6 hours, and then false.
func (w *Weather) Now(ctx context.Context, lat, lon float64) (any, bool) {
	at, now := place{*rounded(&lat), *rounded(&lon)}, w.Clock()
	w.mu.Lock()
	last, known := w.last[at]
	w.mu.Unlock()
	age := now.Sub(last.asked)
	if known && age < weatherFresh {
		return last.answer, true
	}
	answer, err := w.ask(ctx, at)
	if err != nil {
		slog.Warn("Weather from Open-Meteo failed", "error", neterr.Kind(err))
		if known && age < weatherKept {
			return last.answer, true
		}
		return nil, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last[at] = forecast{now, answer}
	return answer, true
}

func (w *Weather) ask(ctx context.Context, at place) (weatherAnswer, error) {
	raw, err := fetchJSON(ctx, w.Fetch, fmt.Sprintf("https://api.open-meteo.com/v1/forecast?latitude=%.2f&longitude=%.2f"+
		"&current=temperature_2m,weather_code"+
		"&daily=weather_code,temperature_2m_max,temperature_2m_min,precipitation_probability_max"+
		"&forecast_days=4&timezone=auto", at.latitude, at.longitude))
	if err != nil {
		return weatherAnswer{}, err
	}
	var r reader
	current, daily := r.field(raw, "current"), r.field(raw, "daily")
	answer := weatherAnswer{
		Current: weatherNow{r.field(current, "temperature_2m"), r.field(current, "weather_code")},
		Days:    []weatherDay{},
	}
	for i, date := range as[[]any](&r, r.field(daily, "time")) {
		value := func(name string) any { return r.item(r.field(daily, name), i) }
		answer.Days = append(answer.Days, weatherDay{
			Date: date, Code: value("weather_code"),
			Max: value("temperature_2m_max"), Min: value("temperature_2m_min"),
			Rain: value("precipitation_probability_max"),
		})
	}
	return answer, r.err
}
