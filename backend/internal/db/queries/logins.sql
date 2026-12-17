-- name: PersonOfLogin :one
-- The person a session token names, unless it counts no more: logged out (the login's id), logged out everywhere (the
-- version), or the person is inactive.
SELECT * FROM people
WHERE people.id = ? AND token_version = ? AND active = 1
	AND NOT EXISTS (SELECT 1 FROM ended_logins WHERE ended_logins.jti = ?);

-- name: EndLogin :exec
-- Ended before: the later of the two times counts.
INSERT INTO ended_logins (jti, expires_at) VALUES (?, ?)
ON CONFLICT (jti) DO UPDATE SET expires_at = max(ended_logins.expires_at, excluded.expires_at);

-- name: DropEndedLogins :exec
-- Those of which every token has run out by now.
DELETE FROM ended_logins WHERE expires_at < ?;
