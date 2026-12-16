package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/wall"
)

// WallTimings are what the wall's screen needs to run, and what its settings hold besides the coordinates. Both night
// times or neither: no night mode.
type WallTimings struct {
	CalendarSeconds int64   `json:"calendar_seconds" minimum:"5" maximum:"600"`
	ClockSeconds    int64   `json:"clock_seconds" minimum:"5" maximum:"600"`
	PhotoSeconds    int64   `json:"photo_seconds" minimum:"5" maximum:"600"`
	PhotosPerRound  int64   `json:"photos_per_round" minimum:"1" maximum:"20"`
	HoldMinutes     int64   `json:"hold_minutes" minimum:"1" maximum:"60"`
	NightFrom       *string `json:"night_from" nullable:"true" pattern:"^([01]\\p{Nd}|2[0-3]):[0-5]\\p{Nd}$"`
	NightTo         *string `json:"night_to" nullable:"true" pattern:"^([01]\\p{Nd}|2[0-3]):[0-5]\\p{Nd}$"`
	NightStyle      string  `json:"night_style" enum:"dim,black"`
}

// WallSettings are the wall's settings as parents see and save them: all keys are required. Both coordinates or neither:
// no weather.
type WallSettings struct {
	WallTimings
	Latitude  *float64 `json:"latitude" nullable:"true" minimum:"-90" maximum:"90"`
	Longitude *float64 `json:"longitude" nullable:"true" minimum:"-180" maximum:"180"`
	Theme     string   `json:"theme" enum:"aurora,light,pastel"`
}

// Resolve (Huma calls it for every request) refuses the halves of a pair.
func (w *WallSettings) Resolve(_ huma.Context, prefix *huma.PathBuffer) (errs []error) {
	for _, pair := range []struct {
		name         string
		first, other bool
	}{
		{"longitude", w.Latitude == nil, w.Longitude == nil},
		{"night_to", w.NightFrom == nil, w.NightTo == nil},
	} {
		if pair.first != pair.other {
			errs = append(errs, &huma.ErrorDetail{Message: "goes together with the other of its pair", Location: prefix.With(pair.name)})
		}
	}
	return errs
}

// WallScreens tell which screens the wall can show.
type WallScreens struct {
	Calendar bool `json:"calendar"`
	Weather  bool `json:"weather"`
	Photos   bool `json:"photos"`
}

// WallConfig is what the wall itself reads: the settings without the coordinates.
type WallConfig struct {
	WallTimings
	Theme    string      `json:"theme"`
	Language string      `json:"language"`
	Screens  WallScreens `json:"screens"`
}

type wallSettingsOutput struct{ Body WallSettings }

type saveWallSettingsInput struct{ Body WallSettings }

type wallConfigOutput struct{ Body WallConfig }

func wallSettings(s wall.Settings) WallSettings {
	return WallSettings{
		WallTimings: WallTimings{
			CalendarSeconds: s.CalendarSeconds, ClockSeconds: s.ClockSeconds, PhotoSeconds: s.PhotoSeconds,
			PhotosPerRound: s.PhotosPerRound, HoldMinutes: s.HoldMinutes,
			NightFrom: s.NightFrom, NightTo: s.NightTo, NightStyle: s.NightStyle,
		},
		Latitude: s.Latitude, Longitude: s.Longitude, Theme: s.Theme,
	}
}

// requireWall comes after the home guard: the wall answers without a login, so only under the hub's own names
// (WALL_HOSTS). A web page opened at home that points a name of its own at the NAS (DNS rebinding) gets nothing.
func (s *server) requireWall(ctx huma.Context, next func(huma.Context)) {
	if hosts := s.Settings.WallHosts; len(hosts) > 0 && !slicesContain(hosts, hostName(ctx.Host())) {
		apierr.Write(s.api, ctx, apierr.New(http.StatusBadRequest, "bad_host", nil))
		return
	}
	next(ctx)
}

// hostName is the name in a Host header, as the Python backend takes it: without what follows the last ":" (the port,
// and for an IPv6 address without one, part of the address), without brackets, in lower case.
func hostName(host string) string {
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}

func slicesContain(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// registerWall adds what the wall's screen reads, at home and under the hub's names, and the parents' settings for it.
// Weather, events and photos aren't there yet: they answer as when nothing is configured.
func (s *server) registerWall() {
	register(s, parent, huma.Operation{
		OperationID: "wall-settings", Method: http.MethodGet, Path: "/api/wall/settings",
	}, func(ctx context.Context, _ *struct{}) (*wallSettingsOutput, error) {
		found, err := wall.Load(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		return &wallSettingsOutput{wallSettings(found)}, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "save-wall-settings", Method: http.MethodPut, Path: "/api/wall/settings",
	}, func(ctx context.Context, in *saveWallSettingsInput) (*wallSettingsOutput, error) {
		b := in.Body
		err := wall.Save(ctx, s.DB, viewer(ctx), wall.Settings{
			Latitude: b.Latitude, Longitude: b.Longitude,
			CalendarSeconds: b.CalendarSeconds, ClockSeconds: b.ClockSeconds, PhotoSeconds: b.PhotoSeconds,
			PhotosPerRound: b.PhotosPerRound, HoldMinutes: b.HoldMinutes,
			NightFrom: b.NightFrom, NightTo: b.NightTo, NightStyle: b.NightStyle, Theme: b.Theme,
		})
		if err != nil {
			return nil, err
		}
		saved, err := wall.Load(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		return &wallSettingsOutput{wallSettings(saved)}, nil
	})

	register(s, atWall, huma.Operation{
		OperationID: "wall-config", Method: http.MethodGet, Path: "/api/wall/config",
	}, func(ctx context.Context, _ *struct{}) (*wallConfigOutput, error) {
		found, err := wall.Load(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		shown := wallSettings(found)
		return &wallConfigOutput{WallConfig{
			WallTimings: shown.WallTimings, Theme: shown.Theme, Language: s.Settings.DefaultLanguage,
			Screens: WallScreens{
				Calendar: s.Settings.PlannerURL != "", Weather: found.Latitude != nil, Photos: s.Settings.PhotoDir != "",
			},
		}}, nil
	})

	// The rest are Task 9's; until then each answers its "nothing there" behind the guard
	for _, missing := range []struct{ id, path, code string }{
		{"wall-weather", "/api/wall/weather", "no_weather"},
		{"wall-events", "/api/wall/events", "no_events"},
		{"wall-photos", "/api/wall/photos", "no_photos"},
		{"wall-photo", "/api/wall/photos/{photo}", "photo_not_found"},
	} {
		register(s, atWall, huma.Operation{
			OperationID: missing.id, Method: http.MethodGet, Path: missing.path,
		}, func(context.Context, *struct{}) (*struct{}, error) {
			return nil, apierr.New(http.StatusNotFound, missing.code, nil)
		})
	}
}
