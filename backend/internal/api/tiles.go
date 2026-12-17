package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-hub/backend/internal/auth"
	"github.com/frankandreas/family-hub/backend/internal/family"
)

type tileLinksOutput struct{ Body []TileLink }

type tileOutput struct{ Body TileOut }

type tilesOutput struct{ Body []TileOut }

type addTileInput struct{ Body TileIn }

type changeTileInput struct {
	ID   int64 `path:"tile_id"`
	Body TilePatch
}

type tileInput struct {
	ID int64 `path:"tile_id"`
}

type orderTilesInput struct{ Body []int64 }

// registerTiles adds the start page's tiles. At home every app links to its home address; outside (through the tunnel)
// only the apps with an outside address are shown, and no home address ever leaves the house.
func (s *server) registerTiles() {
	register(s, person, huma.Operation{
		OperationID: "tiles", Method: http.MethodGet, Path: "/api/tiles",
	}, func(ctx context.Context, _ *struct{}) (*tileLinksOutput, error) {
		tiles, err := s.tiles.For(ctx, viewer(ctx).ID)
		if err != nil {
			return nil, err
		}
		outside := auth.Outside(request(ctx))
		out := &tileLinksOutput{Body: make([]TileLink, 0, len(tiles))}
		for _, t := range tiles {
			link := TileLink{ID: t.ID, Name: t.Name, Icon: t.Icon, URL: t.LocalUrl, HomeOnly: !t.RemoteUrl.Valid}
			if outside {
				if link.URL = t.RemoteUrl.String; link.URL == "" {
					continue
				}
			}
			out.Body = append(out.Body, link)
		}
		return out, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "manage-tiles", Method: http.MethodGet, Path: "/api/tiles/manage",
	}, func(ctx context.Context, _ *struct{}) (*tilesOutput, error) {
		tiles, err := s.tiles.List(ctx)
		if err != nil {
			return nil, err
		}
		out := &tilesOutput{Body: make([]TileOut, 0, len(tiles))}
		for _, t := range tiles {
			out.Body = append(out.Body, tileOut(t, viewer(ctx)))
		}
		return out, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "add-tile", Method: http.MethodPost, Path: "/api/tiles", DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *addTileInput) (*tileOutput, error) {
		t, err := s.tiles.Add(ctx, viewer(ctx), family.NewTile{
			Name: in.Body.Name, Icon: in.Body.Icon.Value, LocalURL: in.Body.LocalURL, RemoteURL: in.Body.RemoteURL,
			AppKey: in.Body.AppKey, CFAudience: in.Body.CFAudience, ShareEmail: in.Body.ShareEmail.Value,
			People: in.Body.People.Value,
		})
		if err != nil {
			return nil, err
		}
		return &tileOutput{tileOut(t, viewer(ctx))}, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "change-tile", Method: http.MethodPatch, Path: "/api/tiles/{tile_id}",
	}, func(ctx context.Context, in *changeTileInput) (*tileOutput, error) {
		t, err := s.tiles.Change(ctx, viewer(ctx), in.ID, family.TilePatch(in.Body))
		if err != nil {
			return nil, err
		}
		return &tileOutput{tileOut(t, viewer(ctx))}, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "delete-tile", Method: http.MethodDelete, Path: "/api/tiles/{tile_id}",
	}, func(ctx context.Context, in *tileInput) (*deletedOutput, error) {
		if err := s.tiles.Delete(ctx, viewer(ctx), in.ID); err != nil {
			return nil, err
		}
		out := &deletedOutput{}
		out.Body.Deleted = in.ID
		return out, nil
	})

	register(s, parent, huma.Operation{
		OperationID: "order-tiles", Method: http.MethodPut, Path: "/api/tiles/order",
	}, func(ctx context.Context, in *orderTilesInput) (*okOutput, error) {
		if err := s.tiles.Order(ctx, viewer(ctx), in.Body); err != nil {
			return nil, err
		}
		return done(nil), nil
	})
}
