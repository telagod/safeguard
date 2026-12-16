package traffic

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/andybalholm/brotli"
)

const identityBodyLimit = 1 << 20

// identityResponseBody decodes a complete inline response body for passive
// classification. Unlike the recorder preview decoder it refuses truncated or
// unsupported encodings instead of comparing a partial body.
func identityResponseBody(r io.Reader, encoding string) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, identityBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > identityBodyLimit {
		return nil, errors.New("response body exceeds the 1 MiB comparison limit")
	}
	var decoded io.Reader
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return body, nil
	case "gzip", "x-gzip":
		decoded, err = gzip.NewReader(bytes.NewReader(body))
	case "deflate":
		decoded, err = newDeflateReader(bytes.NewReader(body))
	case "br":
		decoded = brotli.NewReader(bytes.NewReader(body))
	default:
		return nil, errors.New("unsupported or stacked response Content-Encoding")
	}
	if err != nil {
		return nil, errors.New("response Content-Encoding could not be decoded completely")
	}
	if closer, ok := decoded.(io.Closer); ok {
		defer closer.Close()
	}
	body, err = io.ReadAll(io.LimitReader(decoded, identityBodyLimit+1))
	if err != nil {
		return nil, errors.New("response Content-Encoding could not be decoded completely")
	}
	if len(body) > identityBodyLimit {
		return nil, errors.New("decoded response exceeds the 1 MiB comparison limit")
	}
	return body, nil
}

func sortedInts(m map[int]bool) []int {
	if len(m) == 0 {
		return nil
	}
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortedCappedStrings(m map[string]bool, capN int) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	if len(out) > capN {
		out = out[:capN]
	}
	return out
}
