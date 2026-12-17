package tunnel

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"testing"
)

func TestChunkRoundTrip(t *testing.T) {
	data := make([]byte, 300<<10)
	rand.New(rand.NewSource(1)).Read(data)
	var buf bytes.Buffer
	w := NewChunkWriter(&buf)
	// Uneven writes, an empty one included, then the end marker.
	for _, n := range []int{0, 1, 70 << 10, 5, 200 << 10} {
		if _, err := w.Write(data[:n]); err != nil {
			t.Fatal(err)
		}
		data = data[n:]
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	buf.WriteString("trailing bytes are never read")

	var want bytes.Buffer
	src := make([]byte, 300<<10)
	rand.New(rand.NewSource(1)).Read(src)
	want.Write(src)

	got, err := io.ReadAll(NewChunkReader(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("got %d bytes, want %d", len(got), want.Len())
	}
}

func TestChunkReaderNeedsEndMarker(t *testing.T) {
	var buf bytes.Buffer
	w := NewChunkWriter(&buf)
	w.Write([]byte("partial"))
	// no Close: the stream ends without its end marker
	_, err := io.ReadAll(NewChunkReader(&buf))
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want ErrUnexpectedEOF", err)
	}

	// A truncated chunk body is not a complete stream either.
	buf.Reset()
	w = NewChunkWriter(&buf)
	w.Write([]byte("0123456789"))
	trunc := buf.Bytes()[:buf.Len()-3]
	if _, err := io.ReadAll(NewChunkReader(bytes.NewReader(trunc))); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated body: %v", err)
	}
}

func TestChunkReaderRejectsHugeChunk(t *testing.T) {
	hdr := []byte{0x7f, 0xff, 0xff, 0xff}
	_, err := io.ReadAll(NewChunkReader(bytes.NewReader(hdr)))
	if err == nil || errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("err = %v, want a framing error", err)
	}
}

func TestChunkReaderPassesSourceError(t *testing.T) {
	boom := &RemoteError{Reason: "conexão interrompida"}
	r := io.MultiReader(bytes.NewReader([]byte{0, 0, 0, 4, 'a', 'b'}), errReader{boom})
	_, err := io.ReadAll(NewChunkReader(r))
	if err != boom {
		t.Fatalf("err = %v, want the source's error", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
