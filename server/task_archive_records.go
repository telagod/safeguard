package server

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"time"

	"github.com/klauspost/compress/zstd"
	pgdb "github.com/telagod/safeguard/db"
)

// The snapshot must be taken in a single database transaction. Keep small
// histories in memory and spill larger histories as a private compressed
// stream outside the payload tree. Only the original NDJSON is written to
// the package. No extra database pass, alternate restore format or credentials
// are required, and the journal owns cleanup if the process is interrupted.
const inlineArchiveRecords = 128 << 10

type archiveRecords struct {
	dir     string
	inline  bytes.Buffer
	file    *os.File
	encoder *zstd.Encoder
	size    int64
	sealed  bool
}

func (s *archiveRecords) Write(p []byte) (int, error) {
	if s.sealed {
		return 0, os.ErrClosed
	}
	if int64(len(p)) > maxArchiveBytes-s.size {
		return 0, errors.New("model records exceed archive size limit")
	}
	if s.file == nil && s.size+int64(len(p)) <= inlineArchiveRecords {
		n, err := s.inline.Write(p)
		s.size += int64(n)
		return n, err
	}
	if s.file == nil {
		f, err := os.CreateTemp(s.dir, ".model-history-*.zst")
		if err != nil {
			return 0, err
		}
		s.file = f
		s.encoder, err = zstd.NewWriter(f, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(1)), zstd.WithEncoderCRC(true))
		if err != nil {
			return 0, err
		}
		if _, err = s.inline.WriteTo(s.encoder); err != nil {
			return 0, err
		}
		s.inline = bytes.Buffer{}
	}
	n, err := s.encoder.Write(p)
	s.size += int64(n)
	return n, err
}

func (s *archiveRecords) seal() error {
	if s.sealed {
		return os.ErrClosed
	}
	if s.encoder != nil {
		err := s.encoder.Close()
		s.encoder = nil
		if err != nil {
			return err
		}
		if err := s.file.Sync(); err != nil {
			return err
		}
	}
	s.sealed = true
	return nil
}

func (s *archiveRecords) appendTo(tw archiveEntryWriter, created time.Time) error {
	if !s.sealed {
		return errors.New("model history not sealed")
	}
	if err := tw.WriteHeader(&tar.Header{Name: pgdb.TaskArchiveLLMRecordsPath, Typeflag: tar.TypeReg, Mode: archiveFileMode, Size: s.size, ModTime: created}); err != nil {
		return err
	}
	var src io.Reader = bytes.NewReader(s.inline.Bytes())
	if s.file != nil {
		if _, err := s.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		decoder, err := zstd.NewReader(s.file)
		if err != nil {
			return err
		}
		defer decoder.Close()
		src = decoder
	}
	n, err := io.Copy(tw, io.LimitReader(src, s.size+1))
	if err != nil {
		return err
	}
	if n != s.size {
		return errors.New("model history changed during packaging")
	}
	return nil
}

func (s *archiveRecords) Close() error {
	s.sealed = true
	s.inline = bytes.Buffer{}
	var err error
	if s.encoder != nil {
		err = s.encoder.Close()
		s.encoder = nil
	}
	if s.file != nil {
		err = errors.Join(err, s.file.Close(), os.Remove(s.file.Name()))
		s.file = nil
	}
	return err
}
