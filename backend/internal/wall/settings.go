// Package wall has the wall's settings: what the screen on the wall shows and when.
package wall

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/frankandreas/family-hub/backend/internal/config"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

// Settings are the wall's. A nil Latitude and Longitude (both or neither): no weather; a nil NightFrom and NightTo
// (likewise): no night mode.
type Settings struct {
	Latitude, Longitude *float64
	CalendarSeconds     int64
	TodaySeconds        int64
	ClockSeconds        int64
	PhotoSeconds        int64
	PhotosPerRound      int64
	HoldMinutes         int64
	NightFrom, NightTo  *string
	NightStyle          string
	Theme               string
}

// Defaults are the settings until a parent saves.
func Defaults() Settings {
	from, to := "22:00", "06:30"
	return Settings{
		CalendarSeconds: 30, TodaySeconds: 20, ClockSeconds: 15, PhotoSeconds: 8, PhotosPerRound: 4, HoldMinutes: 3,
		NightFrom: &from, NightTo: &to, NightStyle: "dim", Theme: config.DefaultTheme,
	}
}

// Load is the stored settings, or the defaults if none were saved: reading never stores them.
func Load(ctx context.Context, conn *sql.DB) (Settings, error) {
	row, err := q.New(conn).WallSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Defaults(), nil
	}
	todaySeconds := Defaults().TodaySeconds
	if err == nil {
		// Apart, in a table added later: settings saved before have none
		var saved int64
		if saved, err = q.New(conn).WallTodaySeconds(ctx); err == nil {
			todaySeconds = saved
		} else if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return Settings{}, ctx.Err()
		}
		return Settings{}, fmt.Errorf("reading the wall's settings: %w", err)
	}
	s := Settings{
		Latitude: float(row.Latitude), Longitude: float(row.Longitude),
		CalendarSeconds: row.CalendarSeconds, TodaySeconds: todaySeconds, ClockSeconds: row.ClockSeconds, PhotoSeconds: row.PhotoSeconds,
		PhotosPerRound: row.PhotosPerRound, HoldMinutes: row.HoldMinutes,
		NightFrom: text(row.NightFrom), NightTo: text(row.NightTo), NightStyle: row.NightStyle,
		Theme: row.Theme.String,
	}
	if s.Theme == "" {
		s.Theme = config.DefaultTheme
	}
	return s, nil
}

// Save stores the settings for this parent, with the coordinates rounded to two decimals (about a kilometre): only those
// are kept, and so only those leave the house.
func Save(ctx context.Context, conn *sql.DB, actor q.Person, s Settings) error {
	return db.InTx(ctx, conn, func(tx *q.Queries) error {
		if err := family.CheckParent(ctx, tx, actor); err != nil {
			return err
		}
		err := tx.SaveWallSettings(ctx, q.SaveWallSettingsParams{
			Latitude: column(rounded(s.Latitude)), Longitude: column(rounded(s.Longitude)),
			CalendarSeconds: s.CalendarSeconds, ClockSeconds: s.ClockSeconds, PhotoSeconds: s.PhotoSeconds,
			PhotosPerRound: s.PhotosPerRound, HoldMinutes: s.HoldMinutes,
			NightFrom: nullable(s.NightFrom), NightTo: nullable(s.NightTo), NightStyle: s.NightStyle,
			Theme: sql.NullString{String: s.Theme, Valid: true},
		})
		if err == nil {
			err = tx.SaveWallTodaySeconds(ctx, s.TodaySeconds)
		}
		if err != nil {
			return fmt.Errorf("saving the wall's settings: %w", err)
		}
		return nil
	})
}

// rounded is the value to two decimals as Python's round does it: by the number's exact value, ties to even. Formatting
// does the same.
func rounded(v *float64) *float64 {
	if v == nil {
		return nil
	}
	r, err := strconv.ParseFloat(strconv.FormatFloat(*v, 'f', 2, 64), 64)
	if err != nil {
		panic(err) // a number formatted by FormatFloat
	}
	return &r
}

func float(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func column(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func text(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func nullable(v *string) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *v, Valid: true}
}
