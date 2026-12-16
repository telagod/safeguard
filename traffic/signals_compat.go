package traffic

import (
	"bufio"
	"compress/flate"
	"compress/zlib"
	"io"
	"strings"
)

// shortContentType returns the lower-case media type without parameters.
// Shared by the passive signal analyzer (ported from upstream traffic/surface.go).
func shortContentType(raw string) string {
	mime, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), ";")
	return strings.TrimSpace(mime)
}

// newDeflateReader accepts both zlib-wrapped (RFC 9110) and raw deflate
// streams, matching the upstream traffic analyzer's decoder.
func newDeflateReader(r io.Reader) (io.Reader, error) {
	br := bufio.NewReader(r)
	prefix, _ := br.Peek(2)
	if len(prefix) == 2 && prefix[0]&0x0f == 8 && prefix[0]>>4 <= 7 &&
		prefix[1]&0x20 == 0 && (uint16(prefix[0])<<8|uint16(prefix[1]))%31 == 0 {
		return zlib.NewReader(br)
	}
	return flate.NewReader(br), nil
}
