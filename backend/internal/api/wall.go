package api

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/wall"
)

// WallTimings are what the wall's screen needs to run, and what its settings hold besides the coordinates. Both night
// times or neither: no night mode.
type WallTimings struct {
	CalendarSeconds int64   `json:"calendar_seconds" minimum:"5" maximum:"600"`
	TodaySeconds    int64   `json:"today_seconds" minimum:"5" maximum:"600"`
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
	Today    bool `json:"today"`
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

// wallAnswer is the weather, the events or today's chores and menu, with the values as the other server sent them.
type wallAnswer struct{ Body any }

// WallPhotos are the photos of the frame, in random order, by ids that tell nothing of their names.
type WallPhotos struct {
	IDs []string `json:"ids"`
}

type wallPhotosOutput struct{ Body WallPhotos }

type wallPhotoInput struct {
	Photo string `path:"photo"`
}

type wallPhotoOutput struct {
	ContentType   string `header:"Content-Type"`
	ContentLength string `header:"Content-Length"`
	CacheControl  string `header:"Cache-Control"`
	Body          []byte
}

func wallSettings(s wall.Settings) WallSettings {
	return WallSettings{
		WallTimings: WallTimings{
			CalendarSeconds: s.CalendarSeconds, TodaySeconds: s.TodaySeconds, ClockSeconds: s.ClockSeconds, PhotoSeconds: s.PhotoSeconds,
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

// hostName is the name in a Host header, as the Python backend took it: without what follows the last ":" (the port,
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
			CalendarSeconds: b.CalendarSeconds, TodaySeconds: b.TodaySeconds, ClockSeconds: b.ClockSeconds, PhotoSeconds: b.PhotoSeconds,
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
				Calendar: s.Settings.PlannerURL != "", Today: s.Settings.TodayOnWall(), Weather: found.Latitude != nil, Photos: s.Settings.PhotoDir != "",
			},
		}}, nil
	})

	register(s, atWall, huma.Operation{
		OperationID: "wall-weather", Method: http.MethodGet, Path: "/api/wall/weather",
	}, func(ctx context.Context, _ *struct{}) (*wallAnswer, error) {
		// Read before Open-Meteo is asked: the database isn't held meanwhile
		found, err := wall.Load(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		if found.Latitude != nil && found.Longitude != nil {
			if answer, ok := s.Weather.Now(ctx, *found.Latitude, *found.Longitude); ok {
				return &wallAnswer{answer}, nil
			}
		}
		return nil, apierr.New(http.StatusNotFound, "no_weather", nil)
	})

	register(s, atWall, huma.Operation{
		OperationID: "wall-events", Method: http.MethodGet, Path: "/api/wall/events",
	}, func(ctx context.Context, _ *struct{}) (*wallAnswer, error) {
		answer, ok := s.Events.Days(ctx)
		if !ok {
			return nil, apierr.New(http.StatusNotFound, "no_events", nil)
		}
		return &wallAnswer{answer}, nil
	})

	register(s, atWall, huma.Operation{
		OperationID: "wall-today", Method: http.MethodGet, Path: "/api/wall/today",
	}, func(ctx context.Context, _ *struct{}) (*wallAnswer, error) {
		if s.Settings.TodayOnWall() {
			if answer, ok := s.Today.Now(ctx); ok {
				return &wallAnswer{answer}, nil
			}
		}
		return nil, apierr.New(http.StatusNotFound, "no_today", nil)
	})

	register(s, atWall, huma.Operation{
		OperationID: "wall-photos", Method: http.MethodGet, Path: "/api/wall/photos",
	}, func(ctx context.Context, _ *struct{}) (*wallPhotosOutput, error) {
		ids, ok := s.Photos.IDs(ctx)
		if !ok {
			return nil, apierr.New(http.StatusNotFound, "no_photos", nil)
		}
		return &wallPhotosOutput{WallPhotos{ids}}, nil
	})

	register(s, atWall, huma.Operation{
		OperationID: "wall-photo", Method: http.MethodGet, Path: "/api/wall/photos/{photo}",
	}, func(ctx context.Context, in *wallPhotoInput) (*wallPhotoOutput, error) {
		notFound := apierr.New(http.StatusNotFound, "photo_not_found", nil)
		path, ok := s.Photos.Scaled(ctx, in.Photo)
		if !ok {
			return nil, notFound
		}
		content, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			// The cache was emptied just now
			return nil, notFound
		}
		if err != nil {
			return nil, err
		}
		return &wallPhotoOutput{
			ContentType: "image/jpeg", ContentLength: strconv.Itoa(len(content)),
			CacheControl: "public, max-age=86400", Body: content,
		}, nil
	})
}
