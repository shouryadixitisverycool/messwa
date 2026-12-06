package store

import "errors"

// Sentinel errors mapped by higher layers (MCP, dashboard) without matching
// English error text.
var (
	ErrConflictRevision = errors.New("resource changed concurrently; reload and retry")
	ErrNotFound         = errors.New("not found")
)
