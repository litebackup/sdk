package litebackup

import (
	"net/url"
	"strconv"
)

// PageArgs selects one page of a list. Nil reads the first page of 100.
type PageArgs struct {
	// Cursor reads the page after the one that returned it as NextCursor;
	// "" reads the first page.
	Cursor string
	// Limit returns at most this many items, up to 1000; 100 when 0.
	Limit int
}

// defaultPageLimit is the page size when a page's Limit is 0.
const defaultPageLimit = 100

// maximumPageLimit is the largest page the daemon returns.
const maximumPageLimit = 1000

// pageLimit checks a page's limit and returns it, 100 for 0.
func pageLimit(limit int) (string, error) {
	if limit < 0 || limit > maximumPageLimit {
		return "", invalidArgument("the limit must be from 1 to 1000, or 0 for 100")
	}
	if limit == 0 {
		limit = defaultPageLimit
	}
	return strconv.Itoa(limit), nil
}

// nextCursor returns the cursor of the page after one read with cursor, and
// false when that page was the last: its next cursor is none, empty, or the
// cursor it was read with, so a daemon that repeats a cursor cannot make a
// list loop.
func nextCursor(next *string, cursor string) (string, bool) {
	if next == nil || *next == "" || *next == cursor {
		return "", false
	}
	return *next, true
}

// cursorQuery encodes a list's cursor, when there is one, and a limit,
// defaulting the limit to 100.
func cursorQuery(cursor string, limit int) (string, error) {
	size, err := pageLimit(limit)
	if err != nil {
		return "", err
	}
	query := url.Values{"limit": {size}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	return query.Encode(), nil
}
