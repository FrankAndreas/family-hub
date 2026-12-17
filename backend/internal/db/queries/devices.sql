-- name: KnownDevice :one
-- The browser with this secret (its hash), if this person logged in with it before.
SELECT * FROM known_devices WHERE person_id = ? AND secret_hash = ?;

-- name: AddKnownDevice :exec
INSERT INTO known_devices (person_id, secret_hash, failed_logins, created_at) VALUES (?, ?, 0, ?);

-- name: SetDeviceTries :exec
UPDATE known_devices SET failed_logins = ? WHERE id = ?;

-- name: ForgetDevice :exec
DELETE FROM known_devices WHERE id = ?;

-- name: ForgetOldDevices :exec
-- All of the person's browsers but the newest.
DELETE FROM known_devices WHERE known_devices.person_id = sqlc.arg(person_id) AND known_devices.id NOT IN (
	SELECT newest.id FROM known_devices AS newest WHERE newest.person_id = sqlc.arg(person_id)
	ORDER BY newest.id DESC LIMIT sqlc.arg(keep)
);
