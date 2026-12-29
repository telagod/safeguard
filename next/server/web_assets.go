package server

// Static-asset serving for the embedded Next.js export (adapted from the main
// branch's webui_assets.go).
//
// embed.FS files have a zero modtime, so without explicit validators the
// browser re-downloads the whole bundle on every load, and without compression
// ~1.5 MB of JS/CSS crosses the wire. Assets are digested and gzipped once,
// lazily, and held in memory. Content-hashed Next chunks get immutable caching;
// HTML stays revalidate-only so a rebuild is never served stale.

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	assetGzipMinBytes = 1024
	immutablePrefix   = "_next/static/"
	immutableValue    = "public, max-age=31536000, immutable"
	revalidateValue   = "no-cache"
)

type assetEntry struct {
	raw    []byte
	gz     []byte
	etag   string
	gzETag string
	ctype  string
}

var assetCache sync.Map

func readWebFile(fsys http.FileSystem, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, errIsDir
	}
	return io.ReadAll(io.LimitReader(f, 64<<20))
}

type webErr string

func (e webErr) Error() string { return string(e) }

const errIsDir = webErr("is a directory")

func loadAsset(fsys http.FileSystem, name string) (*assetEntry, error) {
	if v, ok := assetCache.Load(name); ok {
		return v.(*assetEntry), nil
	}
	raw, err := readWebFile(fsys, name)
	if err != nil {
		return nil, err
	}
	e := &assetEntry{raw: raw, ctype: assetContentType(name)}
	sum := sha256.Sum256(raw)
	e.etag = `"` + hex.EncodeToString(sum[:16]) + `"`
	if len(raw) >= assetGzipMinBytes && assetCompressible(e.ctype) {
		var buf bytes.Buffer
		if zw, zerr := gzip.NewWriterLevel(&buf, gzip.BestCompression); zerr == nil {
			_, _ = zw.Write(raw)
			_ = zw.Close()
			if buf.Len() < len(raw) {
				e.gz = buf.Bytes()
				gzSum := sha256.Sum256(e.gz)
				e.gzETag = `"` + hex.EncodeToString(gzSum[:16]) + `-gzip"`
			}
		}
	}
	actual, _ := assetCache.LoadOrStore(name, e)
	return actual.(*assetEntry), nil
}

func assetContentType(name string) string {
	switch path.Ext(name) {
	case ".webmanifest":
		return "application/manifest+json"
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func assetCompressible(ctype string) bool {
	base := ctype
	if i := strings.IndexByte(base, ';'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "text/html", "text/css", "text/javascript", "application/javascript",
		"application/json", "image/svg+xml", "text/plain":
		return true
	}
	return false
}

// gzipAccepted reports whether the client accepts gzip with a non-zero q-value.
func gzipAccepted(r *http.Request) bool {
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		coding := strings.ToLower(strings.TrimSpace(fields[0]))
		if coding != "gzip" && coding != "*" {
			continue
		}
		q := 1.0
		for _, attr := range fields[1:] {
			attr = strings.TrimSpace(attr)
			if after, ok := strings.CutPrefix(attr, "q="); ok {
				if v, err := strconv.ParseFloat(after, 64); err == nil {
					q = v
				}
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

// serveWebAsset writes name from fsys with validators, gzipped when the client
// accepts it. Returns false when the file is absent or unreadable.
func serveWebAsset(w http.ResponseWriter, r *http.Request, fsys http.FileSystem, name string, immutable bool) bool {
	e, err := loadAsset(fsys, name)
	if err != nil {
		return false
	}
	h := w.Header()
	h.Set("Content-Type", e.ctype)
	h.Add("Vary", "Accept-Encoding")
	if immutable {
		h.Set("Cache-Control", immutableValue)
	} else if strings.HasSuffix(name, ".txt") {
		// RSC navigation payloads (static export index.txt): cacheable in browser and CDN
		// for 2 minutes so sidebar prefetches/navigation never block on a round-trip per click.
		h.Set("Cache-Control", "public, max-age=120, stale-while-revalidate=600")
	} else {
		h.Set("Cache-Control", revalidateValue)
	}
	body := e.raw
	etag := e.etag
	if e.gz != nil && gzipAccepted(r) {
		h.Set("Content-Encoding", "gzip")
		body = e.gz
		etag = e.gzETag
	}
	h.Set("ETag", etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
	return true
}

// webuiImmutable reports whether name may be cached forever. Only the
// content-hashed Next build output qualifies; HTML must revalidate.
func webuiImmutable(name string) bool {
	return strings.HasPrefix(name, immutablePrefix)
}
