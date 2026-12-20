package server

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
)

// A partially decoded history query can silently discard the filter that
// limits the rows an administrator is reviewing. Keep the original page
// numbering of each endpoint, but reject ambiguous or overflowing offsets.
func historyQuery(r *http.Request, firstPage int, sizeKey string, filters ...string) (url.Values, int, int, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, 0, 0, false
	}
	for _, key := range filters {
		if len(q[key]) > 1 {
			return nil, 0, 0, false
		}
	}
	number := func(key string, fallback int) int {
		if !q.Has(key) {
			return fallback
		}
		n, err := strconv.ParseUint(q.Get(key), 10, strconv.IntSize-1)
		if err != nil || len(q[key]) != 1 {
			return -1
		}
		return int(n)
	}
	page, size := number("page", firstPage), number(sizeKey, 50)
	if page < firstPage || size < 1 || size > 200 || page-firstPage > math.MaxInt/size {
		return nil, 0, 0, false
	}
	return q, page, size, true
}
