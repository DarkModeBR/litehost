// Package tunnel carries raw byte streams over WebSocket connections between an agent and the
// panel (and from the panel to another agent).
//
// A stream is a sequence of binary messages. The way the connection is closed is its result:
// a normal closure (CloseOK) means "the stream ended and everything went well"; any other
// closure means it failed, and the close reason (CloseErr) carries a pt-BR message for the
// user. NewReader turns that into io.EOF or a *RemoteError, so a stream cut in the middle —
// an agent that dies, a panel that restarts, a dropped TCP connection — never looks like a
// complete one.
package tunnel

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const (
	// MaxMessage is the read limit for one tunnel message.
	MaxMessage = 1 << 20
	// maxChunk is the largest message a Writer sends.
	maxChunk = 64 << 10
	// copyBuf is Pipe's buffer: the relay uses constant memory per stream.
	copyBuf = 32 << 10
	// maxReason is the longest close reason sent (a close frame allows 123 bytes).
	maxReason = 120
	// lingerMax bounds the wait for a failed destination to finish closing.
	lingerMax = 5 * time.Second
)

const (
	reasonDropped   = "conexão interrompida"
	reasonFailed    = "a conexão foi encerrada com erro"
	reasonEarly     = "o destino encerrou a conexão antes do fim"
	reasonCancelled = "operação cancelada"
	reasonBadFrame  = "mensagem inesperada no túnel"
)

// RemoteError is a stream that ended with an error. Reason is the pt-BR message the other
// side sent (or a description of how the connection was lost).
type RemoteError struct {
	Reason string
}

func (e *RemoteError) Error() string { return e.Reason }

// NewWriter returns a writer that sends each Write as binary messages of at most 64 KB.
func NewWriter(ctx context.Context, c *websocket.Conn) io.Writer {
	return &writer{ctx: ctx, c: c}
}

type writer struct {
	ctx context.Context
	c   *websocket.Conn
}

// Keepalive sends an empty binary message on c: readers skip it, and PipeProgress reports it
// as progress, so a source that is busy before its next bytes (a database snapshot) does not
// look stalled.
func Keepalive(ctx context.Context, c *websocket.Conn) error {
	return c.Write(ctx, websocket.MessageBinary, nil)
}

func (w *writer) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		k := min(len(p), maxChunk)
		if err := w.c.Write(w.ctx, websocket.MessageBinary, p[:k]); err != nil {
			if w.ctx.Err() != nil {
				return n, w.ctx.Err()
			}
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

// NewReader returns a reader over the binary messages of c. It returns io.EOF once the peer
// closes normally and a *RemoteError on any other closure (including a lost connection or
// StatusGoingAway). It sets c's read limit to MaxMessage. Only one reader may read c.
func NewReader(ctx context.Context, c *websocket.Conn) io.Reader {
	c.SetReadLimit(MaxMessage)
	return &reader{ctx: ctx, c: c}
}

type reader struct {
	ctx     context.Context
	c       *websocket.Conn
	cur     io.Reader
	got     bool   // bytes were read from cur
	onEmpty func() // called for every empty message (a keepalive); may be nil
	err     error  // sticky
}

func (r *reader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for {
		if r.cur == nil {
			typ, mr, err := r.c.Reader(r.ctx)
			if err != nil {
				r.err = closeResult(r.ctx, err)
				return 0, r.err
			}
			if typ != websocket.MessageBinary {
				r.err = &RemoteError{Reason: reasonBadFrame}
				return 0, r.err
			}
			r.cur, r.got = mr, false
		}
		n, err := r.cur.Read(p)
		if n > 0 {
			r.got = true
		}
		if err == io.EOF {
			r.cur = nil
			if !r.got && r.onEmpty != nil {
				r.onEmpty()
			}
			if n == 0 && len(p) > 0 {
				continue
			}
			return n, nil
		}
		if err != nil {
			r.err = closeResult(r.ctx, err)
			return n, r.err
		}
		return n, nil
	}
}

// closeResult maps a read error of a tunnel connection: normal closure → io.EOF, a close
// frame with any other status → *RemoteError with its reason, anything else → *RemoteError
// "conexão interrompida" (or ctx's error when ctx ended).
func closeResult(ctx context.Context, err error) error {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		if ce.Code == websocket.StatusNormalClosure {
			return io.EOF
		}
		if ce.Reason == "" {
			return &RemoteError{Reason: reasonFailed}
		}
		return &RemoteError{Reason: ce.Reason}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &RemoteError{Reason: reasonDropped}
}

// CloseOK ends the stream successfully (normal closure).
func CloseOK(c *websocket.Conn) error {
	return c.Close(websocket.StatusNormalClosure, "")
}

// CloseErr ends the stream with an error; reason (pt-BR, shown to the user) is cut to 120
// bytes on a rune boundary.
func CloseErr(c *websocket.Conn, reason string) error {
	return c.Close(websocket.StatusInternalError, truncReason(reason))
}

func truncReason(s string) string {
	s = strings.ToValidUTF8(s, "")
	if s == "" {
		return reasonFailed
	}
	if len(s) <= maxReason {
		return s
	}
	s = s[:maxReason]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

type copyResult struct {
	n        int64
	err      error
	dstWrite bool // err came from writing dst
}

// Pipe relays one stream from src to dst with a 32 KB buffer and propagates how it ended:
//   - src closes normally → CloseOK(dst); returns (n, nil) unless dst had already failed;
//   - src closes with an error (or is lost) → CloseErr(dst, reason); returns *RemoteError;
//   - dst closes first (with an error, or normally before src ended) or a write to dst
//     fails → CloseErr(src, reason); returns *RemoteError with dst's reason;
//   - ctx ends → both are closed with "operação cancelada"; returns ctx's error.
//
// Pipe is the only reader of both connections while it runs (it drains dst to see its
// close frame), so it carries exactly one direction; dst's peer must not send data.
func Pipe(ctx context.Context, src, dst *websocket.Conn) (int64, error) {
	return PipeProgress(ctx, src, dst, nil)
}

// PipeProgress is Pipe that also calls progress (if non-nil) with the running total of bytes
// written to dst after each chunk, and with the same total for every empty message src sends
// (a Keepalive: the source is alive, only busy). progress runs on Pipe's copy goroutine and
// must be quick.
func PipeProgress(ctx context.Context, src, dst *websocket.Conn, progress func(total int64)) (int64, error) {
	ioCtx := context.WithoutCancel(ctx) // cancellation is handled below, with our own reason
	watch := make(chan error, 1)
	go func() { watch <- drain(ioCtx, dst) }()
	done := make(chan copyResult, 1)
	go func() { done <- copyStream(ioCtx, src, dst, progress) }()

	select {
	case r := <-done:
		switch {
		case r.err == nil:
			_ = CloseOK(dst)
			if re := dstFailure(<-watch, false); re != nil {
				return r.n, re
			}
			return r.n, nil
		case r.dstWrite:
			re := dstFailure(waitClosed(dst, watch), true)
			_ = CloseErr(src, re.Reason)
			return r.n, re
		default:
			re := asRemote(r.err)
			_ = CloseErr(dst, re.Reason)
			return r.n, re
		}
	case werr := <-watch:
		re := dstFailure(werr, true)
		_ = CloseErr(dst, re.Reason)
		_ = CloseErr(src, re.Reason)
		r := <-done
		return r.n, re
	case <-ctx.Done():
		closeBoth(src, dst, reasonCancelled)
		r := <-done
		return r.n, ctx.Err()
	}
}

func copyStream(ctx context.Context, src, dst *websocket.Conn, progress func(int64)) copyResult {
	var n int64
	rd := NewReader(ctx, src).(*reader)
	if progress != nil {
		rd.onEmpty = func() { progress(n) }
	}
	w := NewWriter(ctx, dst)
	buf := make([]byte, copyBuf)
	for {
		nr, rerr := rd.Read(buf)
		if nr > 0 {
			if _, werr := w.Write(buf[:nr]); werr != nil {
				return copyResult{n: n, err: werr, dstWrite: true}
			}
			n += int64(nr)
			if progress != nil {
				progress(n)
			}
		}
		if rerr == io.EOF {
			return copyResult{n: n}
		}
		if rerr != nil {
			return copyResult{n: n, err: rerr}
		}
	}
}

// waitClosed returns drain's result once dst is gone (closing it if it lingers).
func waitClosed(dst *websocket.Conn, watch <-chan error) error {
	t := time.NewTimer(lingerMax)
	defer t.Stop()
	select {
	case err := <-watch:
		return err
	case <-t.C:
		_ = dst.CloseNow()
		return <-watch
	}
}

// drain reads (and discards) dst until it is closed, returning the read error.
func drain(ctx context.Context, c *websocket.Conn) error {
	for {
		_, mr, err := c.Reader(ctx)
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, mr); err != nil {
			return err
		}
	}
}

// dstFailure interprets how dst ended. With early=false (we closed dst normally ourselves)
// only an error close frame from dst counts as a failure; with early=true dst ending at all
// is a failure, and the result is never nil.
func dstFailure(err error, early bool) *RemoteError {
	var ce websocket.CloseError
	if errors.As(err, &ce) && ce.Code != websocket.StatusNormalClosure {
		if ce.Reason == "" {
			return &RemoteError{Reason: reasonFailed}
		}
		return &RemoteError{Reason: ce.Reason}
	}
	if !early {
		return nil
	}
	if errors.As(err, &ce) {
		return &RemoteError{Reason: reasonEarly}
	}
	return &RemoteError{Reason: reasonDropped}
}

func asRemote(err error) *RemoteError {
	var re *RemoteError
	if errors.As(err, &re) {
		return re
	}
	return &RemoteError{Reason: reasonDropped}
}

func closeBoth(a, b *websocket.Conn, reason string) {
	done := make(chan struct{})
	go func() { _ = CloseErr(a, reason); close(done) }()
	_ = CloseErr(b, reason)
	<-done
}
