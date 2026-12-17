package db

import "github.com/frankandreas/family-hub/backend/internal/db/stored"

// Time is a datetime column, and NullTime one that may be NULL.
type (
	Time     = stored.Time
	NullTime = stored.NullTime
)
