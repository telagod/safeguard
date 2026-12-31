package manager

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"time"
)

// watchBridgeDir blocks until ctx is done, invoking drain whenever files appear in
// reqDir (via Linux inotify events for instant wakeup) plus a slow 3s safety poll.
// It also sweeps orphan resDir/*.json files older than 5 minutes every 30s so
// crashed clients never accumulate tens of thousands of large response files.
func watchBridgeDir(ctx context.Context, reqDir, resDir string, concurrency int, handle func(filename string)) {
	if concurrency <= 0 {
		concurrency = 12
	}
	sem := make(chan struct{}, concurrency)
	// Kick initial drain for files already present on startup/resume.
	dispatch := func() {
		entries, err := os.ReadDir(reqDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() || len(e.Name()) < 5 || e.Name()[len(e.Name())-5:] != ".json" {
				continue
			}
			name := e.Name()
			select {
			case sem <- struct{}{}:
			default:
				// Queue full: leave file for next wakeup (picked up on loop continue).
				return
			}
			go func(fn string) {
				defer func() { <-sem }()
				defer func() { _ = recover() }()
				handle(fn)
			}(name)
		}
	}
	defer func() { _ = recover() }()
	defer sweepLoop(ctx, resDir)

	fd, err := syscallInotifyInit()
	if err != nil {
		// Fallback: inotify unavailable -> modest 1s polling ticker.
		fallbackTicker := time.NewTicker(time.Second)
		defer fallbackTicker.Stop()
		for {
			dispatch()
			select {
			case <-ctx.Done():
				return
			case <-fallbackTicker.C:
			}
		}
	}
	defer closeInotifyFD(fd)
	if err := addInotifyWatch(fd, reqDir); err != nil {
		fallbackTicker := time.NewTicker(time.Second)
		defer fallbackTicker.Stop()
		for {
			dispatch()
			select {
			case <-ctx.Done():
				return
			case <-fallbackTicker.C:
			}
		}
	}

	wake := make(chan struct{}, 64)
	go func() {
		buf := make([]byte, 64*1024)
		for {
			n, rerr := syscallRead(fd, buf)
			if rerr != nil || n <= 0 {
				return
			}
			// Parse inotify_event headers: wd(4) mask(4) cookie(4) len(4) = 16 bytes.
			for offset := 0; offset+16 <= n; {
				elen := int(binary.LittleEndian.Uint32(buf[offset+12 : offset+16]))
				nameBytes := buf[offset+16 : minIntLocal(offset+16+elen, n)]
				name := trimNulls(string(nameBytes))
				if len(name) > 5 && name[len(name)-5:] == ".json" {
					select {
					case wake <- struct{}{}:
					default:
					}
					break
				}
				offset += 16 + elen
			}
		}
	}()

	sweepTicker := time.NewTicker(30 * time.Second)
	defer sweepTicker.Stop()
	safetyTicker := time.NewTicker(3 * time.Second)
	defer safetyTicker.Stop()
	dispatch()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			dispatch()
		case <-safetyTicker.C:
			dispatch()
		case <-sweepTicker.C:
			sweepOldFiles(resDir)
		}
	}
}

func sweepLoop(ctx context.Context, resDir string) {
	sweepOldFiles(resDir)
}

func sweepOldFiles(dir string) {
	cutoff := time.Now().Add(-5 * time.Minute)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if st, serr := e.Info(); serr == nil && st.ModTime().Before(cutoff) {
			_ = os.Remove(p)
		}
	}
}

func trimNulls(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			return s[:i]
		}
	}
	return s
}

func minIntLocal(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func syscallInotifyInit() (int, error) {
	return syscallInotifyInit1()
}

func closeInotifyFD(fd int) {
	_ = syscallClose(fd)
}
