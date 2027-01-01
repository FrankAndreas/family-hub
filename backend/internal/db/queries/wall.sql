-- name: WallSettings :one
SELECT * FROM wall_settings WHERE id = 1;

-- name: SaveWallSettings :exec
INSERT INTO wall_settings (id, latitude, longitude, calendar_seconds, clock_seconds, photo_seconds, photos_per_round,
	hold_minutes, night_from, night_to, night_style, theme)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET latitude = excluded.latitude, longitude = excluded.longitude,
	calendar_seconds = excluded.calendar_seconds, clock_seconds = excluded.clock_seconds,
	photo_seconds = excluded.photo_seconds, photos_per_round = excluded.photos_per_round,
	hold_minutes = excluded.hold_minutes, night_from = excluded.night_from, night_to = excluded.night_to,
	night_style = excluded.night_style, theme = excluded.theme;

-- name: WallTodaySeconds :one
SELECT seconds FROM wall_today WHERE id = 1;

-- name: SaveWallTodaySeconds :exec
INSERT INTO wall_today (id, seconds) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET seconds = excluded.seconds;
