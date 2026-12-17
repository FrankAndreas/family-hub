-- The schema at version 0010, as the former Alembic migrations left it: existing databases have exactly this.
CREATE TABLE alembic_version (
	version_num VARCHAR(32) NOT NULL, 
	CONSTRAINT alembic_version_pkc PRIMARY KEY (version_num)
);
CREATE TABLE email_confirms (
	id INTEGER NOT NULL, 
	person_id INTEGER NOT NULL, 
	email VARCHAR(254) NOT NULL, 
	token_hash VARCHAR(64) NOT NULL, 
	created_at DATETIME NOT NULL, 
	expires_at DATETIME NOT NULL, 
	used_at DATETIME, 
	CONSTRAINT pk_email_confirms PRIMARY KEY (id), 
	CONSTRAINT fk_email_confirms_person_id_people FOREIGN KEY(person_id) REFERENCES people (id) ON DELETE CASCADE, 
	CONSTRAINT uq_email_confirms_token_hash UNIQUE (token_hash)
);
CREATE TABLE ended_logins (
	jti VARCHAR(32) NOT NULL, 
	expires_at DATETIME NOT NULL, 
	CONSTRAINT pk_ended_logins PRIMARY KEY (jti)
);
CREATE TABLE known_devices (
	id INTEGER NOT NULL, 
	person_id INTEGER NOT NULL, 
	secret_hash VARCHAR(64) NOT NULL, 
	failed_logins INTEGER NOT NULL, 
	created_at DATETIME NOT NULL, 
	CONSTRAINT pk_known_devices PRIMARY KEY (id), 
	CONSTRAINT fk_known_devices_person_id_people FOREIGN KEY(person_id) REFERENCES people (id) ON DELETE CASCADE, 
	CONSTRAINT uq_known_devices_person_id UNIQUE (person_id, secret_hash)
);
CREATE TABLE people (
	id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, 
	name VARCHAR(50) NOT NULL, 
	name_key VARCHAR(50) NOT NULL, 
	email VARCHAR(254), 
	pin_hash VARCHAR NOT NULL, 
	role VARCHAR(6) NOT NULL, 
	active BOOLEAN NOT NULL, 
	color VARCHAR(7), 
	language VARCHAR(2), 
	failed_logins INTEGER NOT NULL, 
	locked_until DATETIME, 
	lockouts INTEGER NOT NULL, 
	token_version INTEGER NOT NULL, 
	created_at DATETIME NOT NULL, email_pending VARCHAR(254), theme VARCHAR(20), 
	CONSTRAINT uq_people_name_key UNIQUE (name_key), 
	CONSTRAINT uq_people_email UNIQUE (email)
);
CREATE TABLE pin_resets (
	id INTEGER NOT NULL, 
	person_id INTEGER NOT NULL, 
	token_hash VARCHAR(64) NOT NULL, 
	created_at DATETIME NOT NULL, 
	expires_at DATETIME NOT NULL, 
	used_at DATETIME, 
	CONSTRAINT pk_pin_resets PRIMARY KEY (id), 
	CONSTRAINT fk_pin_resets_person_id_people FOREIGN KEY(person_id) REFERENCES people (id) ON DELETE CASCADE, 
	CONSTRAINT uq_pin_resets_token_hash UNIQUE (token_hash)
);
CREATE TABLE tile_access (
	tile_id INTEGER NOT NULL, 
	person_id INTEGER NOT NULL, first_used_at DATETIME, last_used_at DATETIME, 
	CONSTRAINT pk_tile_access PRIMARY KEY (tile_id, person_id), 
	CONSTRAINT fk_tile_access_tile_id_tiles FOREIGN KEY(tile_id) REFERENCES tiles (id) ON DELETE CASCADE, 
	CONSTRAINT fk_tile_access_person_id_people FOREIGN KEY(person_id) REFERENCES people (id) ON DELETE CASCADE
);
CREATE TABLE "tiles" (
	id INTEGER NOT NULL, 
	name VARCHAR(50) NOT NULL, 
	icon VARCHAR(16) NOT NULL, 
	local_url VARCHAR(300) NOT NULL, 
	remote_url VARCHAR(300), 
	position INTEGER NOT NULL, 
	app_key VARCHAR(20), 
	share_email BOOLEAN DEFAULT 0 NOT NULL, cf_audience VARCHAR(64), 
	CONSTRAINT pk_tiles PRIMARY KEY (id), 
	CONSTRAINT uq_tiles_app_key UNIQUE (app_key)
);
CREATE TABLE wall_settings (
	id INTEGER NOT NULL, 
	latitude FLOAT, 
	longitude FLOAT, 
	calendar_seconds INTEGER NOT NULL, 
	clock_seconds INTEGER NOT NULL, 
	photo_seconds INTEGER NOT NULL, 
	photos_per_round INTEGER NOT NULL, 
	hold_minutes INTEGER NOT NULL, 
	night_from VARCHAR(5), 
	night_to VARCHAR(5), 
	night_style VARCHAR(5) NOT NULL, 
	theme VARCHAR(20), 
	CONSTRAINT pk_wall_settings PRIMARY KEY (id)
);
