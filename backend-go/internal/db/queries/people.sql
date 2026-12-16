-- name: AddPerson :one
INSERT INTO people (name, name_key, email, pin_hash, role, active, color, language, failed_logins, lockouts,
	token_version, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, ?)
RETURNING *;

-- name: AnyPeople :one
SELECT EXISTS (SELECT 1 FROM people);

-- name: PersonByNameKey :one
SELECT * FROM people WHERE name_key = ?;

-- name: ActivePersonByEmail :one
SELECT * FROM people WHERE email = ? AND active = 1;

-- name: ActivePeople :many
SELECT * FROM people WHERE active = 1 ORDER BY name_key;
