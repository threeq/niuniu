package store

// BuildOwnerFilter returns a WHERE clause fragment and args for owner-scoped
// raw SQL queries. Intended for use with *store.DB which rewrites ? placeholders
// for PostgreSQL automatically.
//
// If ownerType is empty, returns a no-op filter ("1=1") with nil args so the
// query returns all rows regardless of owner. Otherwise restricts to the given
// (ownerType, ownerID) pair.
//
// Usage:
//
//	filter, args := store.BuildOwnerFilter(ownerType, ownerID)
//	query := "SELECT * FROM projects WHERE " + filter + " ORDER BY created_at DESC"
//	rows, err := db.QueryContext(ctx, query, args...)
func BuildOwnerFilter(ownerType string, ownerID int64) (sql string, args []interface{}) {
	if ownerType == "" {
		return "1=1", nil
	}
	return "owner_type = ? AND owner_id = ?", []interface{}{ownerType, ownerID}
}

// NewListSessionsForOwnersParams builds the sqlc params for
// ListSessionsForOwners. The query binds createdByFilter three times via plain
// `?` placeholders (Column3/Column4/Column5) so sqlc never emits a numbered
// ?N placeholder that would collide with the dynamically expanded org_ids
// slice. createdByFilter == 0 disables the creator filter.
func NewListSessionsForOwnersParams(ownerID int64, orgIDs []int64, createdByFilter int64) ListSessionsForOwnersParams {
	return ListSessionsForOwnersParams{
		OwnerID: ownerID,
		OrgIds:  orgIDs,
		Column3: createdByFilter,
		Column4: createdByFilter,
		Column5: createdByFilter,
	}
}
