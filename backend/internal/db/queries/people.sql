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

-- name: PersonByID :one
SELECT * FROM people WHERE id = ?;

-- name: SetTries :one
-- What is counted against the person: wrong PINs and locks in a row.
UPDATE people SET failed_logins = ?, lockouts = ?, locked_until = ? WHERE id = ? RETURNING *;

-- name: SetPIN :exec
-- Ends every login made with the old PIN and lifts a lock.
UPDATE people SET pin_hash = ?, token_version = token_version + 1, failed_logins = 0, lockouts = 0, locked_until = NULL
WHERE id = ?;

-- name: EndLogins :exec
-- Every login of the person, on every device.
UPDATE people SET token_version = token_version + 1 WHERE id = ?;

-- name: People :many
SELECT * FROM people ORDER BY name_key;

-- name: NameTaken :one
-- Whether somebody else (than the person with this id; 0 is nobody) has the name.
SELECT EXISTS (SELECT 1 FROM people WHERE name_key = ? AND id != ?);

-- name: EmailTaken :one
-- Whether somebody else has the address, confirmed.
SELECT EXISTS (SELECT 1 FROM people WHERE email = ? AND id != ?);

-- name: OtherActiveParents :one
SELECT count(*) FROM people WHERE role = 'PARENT' AND active = 1 AND id != ?;

-- name: UpdatePerson :one
-- What people change about a person; a new PIN is SetPIN's.
UPDATE people SET name = ?, name_key = ?, email = ?, email_pending = ?, role = ?, active = ?, color = ?, language = ?,
	theme = ?, token_version = ?
WHERE id = ? RETURNING *;

-- name: DeletePerson :exec
-- With their browsers, links and app access (ON DELETE CASCADE). The id never comes back (AUTOINCREMENT).
DELETE FROM people WHERE id = ?;
