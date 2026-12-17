-- name: AlembicVersion :many
SELECT version_num FROM alembic_version;

-- name: RecordVersion :exec
INSERT INTO alembic_version (version_num) VALUES (?);
