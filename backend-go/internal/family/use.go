package family

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

// useResolution: when somebody last used an app is kept to the hour, so not every page of an app writes.
const useResolution = time.Hour

// AppByKey is the tile of the app with this key; false without one.
func AppByKey(ctx context.Context, conn *sql.DB, key string) (q.Tile, bool, error) {
	tile, err := q.New(conn).TileByKey(ctx, sql.NullString{String: key, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return q.Tile{}, false, nil
	}
	if err != nil {
		return q.Tile{}, false, failed(ctx, "looking up an app", err)
	}
	return tile, true, nil
}

// PeopleOfApp are the active people who may use the app, by name.
func PeopleOfApp(ctx context.Context, conn *sql.DB, tileID int64) ([]q.Person, error) {
	people, err := q.New(conn).PeopleOfApp(ctx, tileID)
	if err != nil {
		return nil, failed(ctx, "reading an app's people", err)
	}
	return people, nil
}

// UseApp tells whether the person may use the app. If so they do now, which is noted: the app asked the hub for its key
// with this person's login.
func UseApp(ctx context.Context, conn *sql.DB, tileID, personID int64, now time.Time) (bool, error) {
	last, err := q.New(conn).LastUse(ctx, q.LastUseParams{TileID: tileID, PersonID: personID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, failed(ctx, "looking up who may use an app", err)
	}
	if last.Valid && now.Sub(last.V.Time) < useResolution {
		return true, nil
	}
	return true, NoteUse(ctx, conn, tileID, personID, now)
}

// NoteUse stores that the person used the app now. Only a parent who did is protected against another parent
// (Tile.Locked). Nothing is stored for somebody who may not use it.
func NoteUse(ctx context.Context, conn *sql.DB, tileID, personID int64, now time.Time) error {
	err := q.New(conn).NoteUse(ctx, q.NoteUseParams{
		Now: db.NullTime{V: db.Time{Time: now}, Valid: true}, TileID: tileID, PersonID: personID,
	})
	if err != nil {
		return failed(ctx, "noting the use of an app", err)
	}
	return nil
}

// failed is the error of a query whose request may have gone away: then it is that, whatever the driver calls it, which
// is no fault of the database and not logged as one (apierr).
func failed(ctx context.Context, doing string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %w", doing, err)
}
