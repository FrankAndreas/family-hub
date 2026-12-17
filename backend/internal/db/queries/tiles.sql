-- name: TileByKey :one
SELECT * FROM tiles WHERE app_key = ?;

-- name: TileByID :one
SELECT * FROM tiles WHERE id = ?;

-- name: Tiles :many
SELECT * FROM tiles ORDER BY position, id;

-- name: TilesFor :many
-- What the person sees: every plain link, and the apps they may use.
SELECT * FROM tiles
WHERE app_key IS NULL OR EXISTS (
	SELECT 1 FROM tile_access WHERE tile_access.tile_id = tiles.id AND tile_access.person_id = ?
)
ORDER BY position, id;

-- name: NextPosition :one
SELECT CAST(coalesce(max(position) + 1, 0) AS INTEGER) FROM tiles;

-- name: AddTile :one
INSERT INTO tiles (name, icon, local_url, remote_url, position, app_key, share_email, cf_audience)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateTile :one
UPDATE tiles SET name = ?, icon = ?, local_url = ?, remote_url = ?, app_key = ?, share_email = ?, cf_audience = ?
WHERE id = ? RETURNING *;

-- name: SetPosition :exec
UPDATE tiles SET position = ? WHERE id = ?;

-- name: DeleteTile :exec
-- With who may use it (ON DELETE CASCADE).
DELETE FROM tiles WHERE id = ?;

-- name: AccessWithRoles :many
-- Who may use each app, their role, and when they used it.
SELECT tile_access.*, people.role FROM tile_access JOIN people ON people.id = tile_access.person_id
ORDER BY tile_id, person_id;

-- name: LastUse :one
-- When the person last used the app; no row if they may not use it.
SELECT last_used_at FROM tile_access WHERE tile_id = ? AND person_id = ?;

-- name: NoteUse :exec
UPDATE tile_access SET first_used_at = coalesce(first_used_at, sqlc.arg(now)), last_used_at = sqlc.arg(now)
WHERE tile_id = sqlc.arg(tile_id) AND person_id = sqlc.arg(person_id);

-- name: ForgetUse :exec
UPDATE tile_access SET first_used_at = NULL, last_used_at = NULL WHERE tile_id = ?;

-- name: GiveAccess :exec
INSERT INTO tile_access (tile_id, person_id) VALUES (?, ?);

-- name: TakeAccess :exec
-- Their use is forgotten with it.
DELETE FROM tile_access WHERE tile_id = ? AND person_id = ?;

-- name: PeopleOfApp :many
-- The active people who may use the app, by name.
SELECT people.* FROM people JOIN tile_access ON tile_access.person_id = people.id
WHERE tile_access.tile_id = ? AND people.active = 1 ORDER BY people.name_key;
