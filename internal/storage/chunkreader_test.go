package storage

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestChunkReader(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 3*readChunk/16)
	data = append(data, "tail"...)
	calls := 0
	readAt := func(p []byte, off int64) (int, error) {
		calls++
		if len(p) > readChunk {
			t.Errorf("chunk of %d bytes, want at most %d", len(p), readChunk)
		}
		return ReadChunk(bytes.NewReader(data), p, off)
	}

	for _, tt := range []struct{ offset, length int64 }{
		{0, 0}, {5, 0}, {5, 7}, {readChunk - 1, readChunk + 2}, {int64(len(data)) - 2, 100}, {int64(len(data)), 0},
	} {
		want := data[tt.offset:]
		if tt.length > 0 {
			want = want[:min(tt.length, int64(len(want)))]
		}
		r, err := NewChunkReader(readAt, tt.offset, tt.length)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%+v: got %d bytes, err %v, want %d bytes", tt, len(got), err, len(want))
		}
	}

	// Nothing is read ahead of the client beyond one chunk.
	calls = 0
	if _, err := NewChunkReader(readAt, 0, 0); err != nil || calls != 1 {
		t.Errorf("open: %d chunks read, err %v, want 1 chunk", calls, err)
	}
	if _, err := NewChunkReader(func([]byte, int64) (int, error) { return 0, ErrNotFound }, 0, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("error of the first chunk: got %v, want ErrNotFound", err)
	}
}

type shortReaderAt struct{ *bytes.Reader }

func (r shortReaderAt) ReadAt(p []byte, off int64) (int, error) {
	return r.Reader.ReadAt(p[:min(len(p), 3)], off)
}

func TestReadChunk_ShortReads(t *testing.T) {
	p := make([]byte, 8)
	if n, err := ReadChunk(shortReaderAt{bytes.NewReader([]byte("0123456789"))}, p, 1); n != 8 || err != nil || string(p) != "12345678" {
		t.Errorf("got %d %q %v, want 8 bytes", n, p, err)
	}
	if n, err := ReadChunk(shortReaderAt{bytes.NewReader([]byte("0123"))}, p, 1); n != 3 || err != io.EOF {
		t.Errorf("at the end: got %d %v, want 3 EOF", n, err)
	}
}
