package storage

import (
	"bufio"
	"io"
	"math"
)

const readChunk = 1 << 20

type readAtFunc func(p []byte, off int64) (int, error)

func (f readAtFunc) ReadAt(p []byte, off int64) (int, error) { return f(p, off) }

// NewChunkReader reads from offset, up to length bytes if length > 0, and calls
// readAt for one chunk at a time. Backends that share one connection take
// their lock in readAt, so a slow client neither blocks others nor keeps a
// whole blob in memory.
func NewChunkReader(readAt func(p []byte, off int64) (int, error), offset, length int64) (io.ReadCloser, error) {
	size := int64(readChunk)
	if length > 0 {
		size = min(size, length)
	} else {
		length = math.MaxInt64 - offset
	}
	buf := bufio.NewReaderSize(io.NewSectionReader(readAtFunc(readAt), offset, length), int(size))
	// Report an error of the first chunk now, while the caller can still answer with it.
	if _, err := buf.Peek(1); err != nil && err != io.EOF {
		return nil, err
	}
	return io.NopCloser(buf), nil
}

// ReadChunk fills p from off, even if r returns less per call.
func ReadChunk(r io.ReaderAt, p []byte, off int64) (int, error) {
	n, err := io.ReadFull(io.NewSectionReader(r, off, int64(len(p))), p)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	return n, err
}
