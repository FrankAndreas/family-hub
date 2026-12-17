package family

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/frankandreas/family-hub/backend/internal/apierr"
	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
	"github.com/frankandreas/family-hub/backend/internal/opt"
)

// Tiles are the apps on the start page in a database, and what parents may change about them. Every rule is checked on
// what is stored at the moment of the change, in its transaction.
type Tiles struct{ db *sql.DB }

// NewTiles is for the tiles in this database.
func NewTiles(conn *sql.DB) *Tiles { return &Tiles{conn} }

// Tile is an app with the people who may use it, by their id.
type Tile struct {
	q.Tile
	Access []q.AccessWithRolesRow
}

// Locked are the other parents who used the app under its current key: only they themselves can untick themselves, and
// while they are ticked the app can't be deleted nor its key changed. Someone who never used it loses nothing.
func (t Tile) Locked(actor q.Person) []int64 {
	locked := []int64{}
	for _, a := range t.Access {
		if a.Role == Parent && a.PersonID != actor.ID && a.FirstUsedAt.Valid {
			locked = append(locked, a.PersonID)
		}
	}
	return locked
}

// NewTile is an app to add.
type NewTile struct {
	Name, Icon, LocalURL          string
	RemoteURL, AppKey, CFAudience *string
	ShareEmail                    bool
	// People are the ids of those who may use it.
	People []int64
}

// TilePatch is a change of an app: what was sent. The outside address, the app key and the audience can be emptied with
// null; for anything else null changes nothing.
type TilePatch struct {
	Name       opt.Of[string]
	Icon       opt.Of[string]
	LocalURL   opt.Of[string]
	RemoteURL  opt.Of[string]
	AppKey     opt.Of[string]
	People     opt.Of[[]int64]
	ShareEmail opt.Of[bool]
	CFAudience opt.Of[string]
}

// For is what the person sees on the start page, in its order.
func (f *Tiles) For(ctx context.Context, personID int64) ([]q.Tile, error) {
	tiles, err := q.New(f.db).TilesFor(ctx, personID)
	if err != nil {
		return nil, apierr.Failed(ctx, "reading the tiles", err)
	}
	return tiles, nil
}

// List is every app, in the start page's order.
func (f *Tiles) List(ctx context.Context) ([]Tile, error) {
	queries := q.New(f.db)
	tiles, err := queries.Tiles(ctx)
	if err != nil {
		return nil, apierr.Failed(ctx, "reading the tiles", err)
	}
	access, err := queries.AccessWithRoles(ctx)
	if err != nil {
		return nil, apierr.Failed(ctx, "reading who may use the apps", err)
	}
	out := make([]Tile, 0, len(tiles))
	for _, t := range tiles {
		out = append(out, withAccess(t, access))
	}
	return out, nil
}

func withAccess(t q.Tile, access []q.AccessWithRolesRow) Tile {
	out := Tile{Tile: t}
	for _, a := range access {
		if a.TileID == t.ID {
			out.Access = append(out.Access, a)
		}
	}
	return out
}

// Add adds an app for this parent, at the end.
func (f *Tiles) Add(ctx context.Context, actor q.Person, n NewTile) (added Tile, err error) {
	err = db.InTx(ctx, f.db, func(tx *q.Queries) error {
		if err := stillParent(ctx, tx, actor); err != nil {
			return err
		}
		key := columnOf(n.AppKey)
		if err := freeKey(ctx, tx, key, 0); err != nil {
			return err
		}
		position, err := tx.NextPosition(ctx)
		if err != nil {
			return fmt.Errorf("looking for the last tile: %w", err)
		}
		tile, err := tx.AddTile(ctx, q.AddTileParams{
			Name: n.Name, Icon: n.Icon, LocalUrl: n.LocalURL, RemoteUrl: columnOf(n.RemoteURL), Position: position,
			AppKey: key, ShareEmail: n.ShareEmail, CfAudience: columnOf(n.CFAudience),
		})
		if err != nil {
			return fmt.Errorf("adding a tile: %w", err)
		}
		if err := setPeople(ctx, tx, Tile{Tile: tile}, n.People); err != nil {
			return err
		}
		added, err = stored(ctx, tx, tile)
		return err
	})
	return added, err
}

// Change changes an app for this parent. They can't take it away from another parent who uses it (security review
// 2026-10-30): not by unticking them, and not by moving the app's key to another tile. A key typed wrong or someone who
// never opened the app can be corrected: that takes nothing from anyone.
func (f *Tiles) Change(ctx context.Context, actor q.Person, id int64, patch TilePatch) (changed Tile, err error) {
	err = db.InTx(ctx, f.db, func(tx *q.Queries) error {
		t, err := tileFor(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		locked := t.Locked(actor)
		for _, person := range locked {
			if given(patch.People) && !slices.Contains(patch.People.Value, person) {
				return otherParent()
			}
		}
		key := column(patch.AppKey)
		keyChanges := patch.AppKey.Set && key != t.AppKey
		if keyChanges {
			if len(locked) > 0 {
				return apierr.New(http.StatusForbidden, "tile_key_in_use", nil)
			}
			if err := freeKey(ctx, tx, key, id); err != nil {
				return err
			}
			t.AppKey = key
		}
		if given(patch.Name) {
			t.Name = patch.Name.Value
		}
		if given(patch.Icon) {
			t.Icon = patch.Icon.Value
		}
		if given(patch.LocalURL) {
			t.LocalUrl = patch.LocalURL.Value
		}
		if given(patch.ShareEmail) {
			t.ShareEmail = patch.ShareEmail.Value
		}
		if patch.RemoteURL.Set {
			t.RemoteUrl = column(patch.RemoteURL)
		}
		if patch.CFAudience.Set {
			t.CfAudience = column(patch.CFAudience)
		}
		if given(patch.People) {
			if err := setPeople(ctx, tx, t, patch.People.Value); err != nil {
				return err
			}
		}
		if keyChanges {
			// Under the new key nobody has used the app yet
			if err := tx.ForgetUse(ctx, id); err != nil {
				return fmt.Errorf("forgetting the use of an app: %w", err)
			}
		}
		tile, err := tx.UpdateTile(ctx, q.UpdateTileParams{
			Name: t.Name, Icon: t.Icon, LocalUrl: t.LocalUrl, RemoteUrl: t.RemoteUrl, AppKey: t.AppKey,
			ShareEmail: t.ShareEmail, CfAudience: t.CfAudience, ID: id,
		})
		if err != nil {
			return fmt.Errorf("changing a tile: %w", err)
		}
		changed, err = stored(ctx, tx, tile)
		return err
	})
	return changed, err
}

// Delete removes an app from the start page for this parent, unless another parent uses it.
func (f *Tiles) Delete(ctx context.Context, actor q.Person, id int64) error {
	return db.InTx(ctx, f.db, func(tx *q.Queries) error {
		t, err := tileFor(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if len(t.Locked(actor)) > 0 {
			return otherParent()
		}
		if err := tx.DeleteTile(ctx, id); err != nil {
			return fmt.Errorf("deleting a tile: %w", err)
		}
		return nil
	})
}

// Order puts the apps in this order for this parent. It must name every one, once.
func (f *Tiles) Order(ctx context.Context, actor q.Person, ids []int64) error {
	return db.InTx(ctx, f.db, func(tx *q.Queries) error {
		if err := stillParent(ctx, tx, actor); err != nil {
			return err
		}
		tiles, err := tx.Tiles(ctx)
		if err != nil {
			return fmt.Errorf("reading the tiles: %w", err)
		}
		there := make([]int64, 0, len(tiles))
		for _, t := range tiles {
			there = append(there, t.ID)
		}
		slices.Sort(there)
		if !slices.Equal(slices.Sorted(slices.Values(ids)), there) {
			return apierr.New(http.StatusBadRequest, "tile_order_incomplete", nil)
		}
		for position, id := range ids {
			if err := tx.SetPosition(ctx, q.SetPositionParams{Position: int64(position), ID: id}); err != nil {
				return fmt.Errorf("ordering the tiles: %w", err)
			}
		}
		return nil
	})
}

func otherParent() error { return apierr.New(http.StatusForbidden, "tile_other_parent", nil) }

// tileFor is the app as stored now, for this parent to change.
func tileFor(ctx context.Context, tx *q.Queries, actor q.Person, id int64) (Tile, error) {
	if err := stillParent(ctx, tx, actor); err != nil {
		return Tile{}, err
	}
	t, err := tx.TileByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Tile{}, apierr.New(http.StatusNotFound, "tile_not_found", nil)
	}
	if err != nil {
		return Tile{}, fmt.Errorf("reading a tile: %w", err)
	}
	return stored(ctx, tx, t)
}

// stored is the tile with who may use it now.
func stored(ctx context.Context, tx *q.Queries, t q.Tile) (Tile, error) {
	access, err := tx.AccessWithRoles(ctx)
	if err != nil {
		return Tile{}, fmt.Errorf("reading who may use an app: %w", err)
	}
	return withAccess(t, access), nil
}

// freeKey refuses an app key that another tile than this one has.
func freeKey(ctx context.Context, tx *q.Queries, key sql.NullString, id int64) error {
	if !key.Valid {
		return nil
	}
	other, err := tx.TileByKey(ctx, key)
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && other.ID == id:
		return nil
	case err != nil:
		return fmt.Errorf("looking for an app key: %w", err)
	}
	return apierr.New(http.StatusConflict, "app_key_taken", nil)
}

// setPeople makes these the people who may use the app. Those who stay keep their use, those who go lose it.
func setPeople(ctx context.Context, tx *q.Queries, t Tile, ids []int64) error {
	people, err := tx.People(ctx)
	if err != nil {
		return fmt.Errorf("reading the people: %w", err)
	}
	wanted := map[int64]bool{}
	for _, id := range ids {
		if !slices.ContainsFunc(people, func(p q.Person) bool { return p.ID == id }) {
			return apierr.New(http.StatusBadRequest, "person_not_found", nil)
		}
		wanted[id] = true
	}
	for _, a := range t.Access {
		if wanted[a.PersonID] {
			delete(wanted, a.PersonID)
			continue
		}
		if err := tx.TakeAccess(ctx, q.TakeAccessParams{TileID: t.ID, PersonID: a.PersonID}); err != nil {
			return fmt.Errorf("taking access to an app: %w", err)
		}
	}
	for id := range wanted {
		if err := tx.GiveAccess(ctx, q.GiveAccessParams{TileID: t.ID, PersonID: id}); err != nil {
			return fmt.Errorf("giving access to an app: %w", err)
		}
	}
	return nil
}
