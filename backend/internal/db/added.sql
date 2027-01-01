-- What this backend has added to the last migration's schema (create_0010.sql), made at every start where it is missing.
-- The version stays 0010, so the backend of before still takes the database after an undone update: only new tables here.

-- How long the wall shows today's chores and menu: the one row 1, beside wall_settings; without it the default
CREATE TABLE IF NOT EXISTS wall_today (
	id INTEGER NOT NULL,
	seconds INTEGER NOT NULL,
	CONSTRAINT pk_wall_today PRIMARY KEY (id)
);
