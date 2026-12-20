package server

import (
	"net/http"
	"strconv"
	"time"
)

// A single canonical, strong numeric ETag pins a review. Wildcards, lists,
// weak validators and alternative JSON escapes have no review semantics.
func reviewedVersion(w http.ResponseWriter, r *http.Request, minRevision int64) (int64, bool) {
	headers := r.Header.Values("If-Match")
	if len(headers) == 0 {
		writeErr(w, http.StatusPreconditionRequired, "review requires If-Match")
		return 0, false
	}
	tag, tagErr := strconv.Unquote(headers[0])
	revision, err := strconv.ParseInt(tag, 10, 64)
	if len(headers) != 1 || tagErr != nil || err != nil || revision < minRevision || headers[0] != strconv.Quote(strconv.FormatInt(revision, 10)) {
		writeErr(w, http.StatusPreconditionFailed, "invalid review revision")
		return 0, false
	}
	return revision, true
}

// The browser passes the original JSON timestamp, retaining its offset
// and fractional precision. Comparing an exact tag excludes weak or
// multiple validators and equivalent but differently serialized instants.
func reviewedTimestamp(w http.ResponseWriter, r *http.Request, current time.Time) bool {
	tags := r.Header.Values("If-Match")
	if len(tags) == 0 {
		writeErr(w, http.StatusPreconditionRequired, "review requires If-Match")
		return false
	}
	tag, err := current.MarshalJSON()
	if err != nil || current.IsZero() || len(tags) != 1 || tags[0] != string(tag) {
		writeErr(w, http.StatusPreconditionFailed, "settings changed, refresh and review before continuing")
		return false
	}
	return true
}
