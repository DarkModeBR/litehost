package tunnel

import (
	"encoding/binary"
	"errors"
	"io"
)

// Chunked streams let a sender end its data without closing the tunnel, so the receiver can
// still report how it finished (for example a file renamed into place) by the way it closes:
// a WebSocket close is a full close, and once the sender closed, nothing can travel back.
//
// The format is a sequence of chunks, each a 4-byte big-endian length followed by that many
// bytes; a zero length ends the stream.

// maxChunkBody is the largest chunk a ChunkReader accepts (a ChunkWriter sends at most 32 KB).
const maxChunkBody = 1 << 20

const chunkBody = 32 << 10

var errChunkFrame = errors.New("dados corrompidos no túnel")

// ChunkWriter frames writes as chunks; Close sends the end marker.
type ChunkWriter struct {
	w   io.Writer
	buf []byte
}

// NewChunkWriter returns a ChunkWriter over w. It uses one 32 KB buffer.
func NewChunkWriter(w io.Writer) *ChunkWriter {
	return &ChunkWriter{w: w, buf: make([]byte, 4+chunkBody)}
}

// Write sends p as one or more chunks, each in a single Write to the underlying writer.
func (c *ChunkWriter) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		k := min(len(p), chunkBody)
		binary.BigEndian.PutUint32(c.buf, uint32(k))
		copy(c.buf[4:], p[:k])
		if _, err := c.w.Write(c.buf[:4+k]); err != nil {
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

// Close sends the end marker. It does not close the underlying writer.
func (c *ChunkWriter) Close() error {
	_, err := c.w.Write([]byte{0, 0, 0, 0})
	return err
}

// NewChunkReader returns the data of a chunked stream read from r: io.EOF after the end
// marker (anything after it is left unread), io.ErrUnexpectedEOF when r ends before the
// marker, and r's own error otherwise.
func NewChunkReader(r io.Reader) io.Reader { return &chunkReader{r: r} }

type chunkReader struct {
	r    io.Reader
	left uint32 // bytes left in the current chunk
	done bool
	err  error
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	if c.done {
		return 0, io.EOF
	}
	if c.left == 0 {
		var hdr [4]byte
		if _, err := io.ReadFull(c.r, hdr[:]); err != nil {
			return 0, c.fail(err)
		}
		c.left = binary.BigEndian.Uint32(hdr[:])
		if c.left == 0 {
			c.done = true
			return 0, io.EOF
		}
		if c.left > maxChunkBody {
			c.err = errChunkFrame
			return 0, c.err
		}
	}
	if uint32(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= uint32(n)
	if err != nil {
		if c.left == 0 && err == io.EOF && n > 0 {
			return n, nil // the next Read looks for the next header and reports the EOF
		}
		return n, c.fail(err)
	}
	return n, nil
}

// fail records err, turning a plain end of the source into ErrUnexpectedEOF: only the end
// marker ends a chunked stream.
func (c *chunkReader) fail(err error) error {
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	c.err = err
	return err
}
