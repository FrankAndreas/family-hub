-- name: AddPINReset :exec
INSERT INTO pin_resets (person_id, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?);

-- name: AddEmailConfirm :exec
INSERT INTO email_confirms (person_id, email, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?);

-- name: PINResetsSince :one
-- Those made for the person after this time, used or not.
SELECT count(*) FROM pin_resets WHERE person_id = ? AND created_at > ?;

-- name: EmailConfirmsSince :one
SELECT count(*) FROM email_confirms WHERE person_id = ? AND created_at > ?;

-- name: ClaimPINReset :one
-- The link with this token (its hash) is used from now on, if it still works: finding and marking it are one step, so
-- of two uses at the same moment only one finds it unused.
UPDATE pin_resets SET used_at = sqlc.arg(now)
WHERE token_hash = sqlc.arg(token_hash) AND used_at IS NULL AND expires_at >= sqlc.arg(now)
RETURNING person_id;

-- name: PINResetOpen :one
-- Whether the link with this token (its hash) still works; ClaimPINReset is what uses it.
SELECT EXISTS (SELECT 1 FROM pin_resets WHERE token_hash = sqlc.arg(token_hash) AND used_at IS NULL AND expires_at >= sqlc.arg(now));

-- name: ClaimEmailConfirm :one
-- As ClaimPINReset.
UPDATE email_confirms SET used_at = sqlc.arg(now)
WHERE token_hash = sqlc.arg(token_hash) AND used_at IS NULL AND expires_at >= sqlc.arg(now)
RETURNING person_id, email;

-- name: EndPINResets :exec
-- The person's unused links stop working.
UPDATE pin_resets SET used_at = ? WHERE person_id = ? AND used_at IS NULL;

-- name: EndEmailConfirms :exec
UPDATE email_confirms SET used_at = ? WHERE person_id = ? AND used_at IS NULL;

-- name: HasPINReset :one
-- Whether the person has a link that still works.
SELECT EXISTS (SELECT 1 FROM pin_resets WHERE person_id = ? AND used_at IS NULL AND expires_at >= ?);

-- name: HasEmailConfirm :one
SELECT EXISTS (SELECT 1 FROM email_confirms WHERE person_id = ? AND used_at IS NULL AND expires_at >= ?);

-- name: DropPINResets :exec
-- Those that expired before this time.
DELETE FROM pin_resets WHERE expires_at < ?;

-- name: DropEmailConfirms :exec
DELETE FROM email_confirms WHERE expires_at < ?;
