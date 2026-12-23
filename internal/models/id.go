package models

import "strconv"

// parseID converts an ID from a request into a number. GORM treats a
// non-numeric string condition as raw SQL, so IDs must never reach it unparsed.
func parseID(id string) (uint64, error) {
	return strconv.ParseUint(id, 10, 63)
}
