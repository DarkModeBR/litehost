package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// pair returns the two ends (client, server) of a fresh WebSocket connection.
func pair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	srvConns := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		srvConns <- c
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cc, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	var sc *websocket.Conn
	select {
	case sc = <-srvConns:
	case <-ctx.Done():
		t.Fatal("no server conn")
	}
	t.Cleanup(func() { _ = cc.CloseNow(); _ = sc.CloseNow() })
	return cc, sc
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func randBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReaderWriterRoundTrip(t *testing.T) {
	ctx := testCtx(t)
	a, b := pair(t)
	data := randBytes(t, 5<<20)
	go func() {
		w := NewWriter(ctx, a)
		if _, err := w.Write(data); err != nil { // one big write: must be split
			_ = CloseErr(a, err.Error())
			return
		}
		_ = CloseOK(a)
	}()
	got, err := io.ReadAll(NewReader(ctx, b))
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("data differs: got %d bytes, want %d", len(got), len(data))
	}
}

func TestWriterSplitsMessages(t *testing.T) {
	ctx := testCtx(t)
	a, b := pair(t)
	go func() {
		_, _ = NewWriter(ctx, a).Write(make([]byte, 200<<10))
		_ = CloseOK(a)
	}()
	b.SetReadLimit(MaxMessage)
	total := 0
	for {
		typ, msg, err := b.Read(ctx)
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				t.Fatalf("read: %v", err)
			}
			break
		}
		if typ != websocket.MessageBinary || len(msg) > 64<<10 {
			t.Fatalf("message type %v len %d", typ, len(msg))
		}
		total += len(msg)
	}
	if total != 200<<10 {
		t.Fatalf("total %d", total)
	}
}

func TestReaderErrorClose(t *testing.T) {
	ctx := testCtx(t)
	a, b := pair(t)
	go func() {
		_, _ = NewWriter(ctx, a).Write([]byte("abc"))
		_ = CloseErr(a, "disco cheio")
	}()
	got, err := io.ReadAll(NewReader(ctx, b))
	var re *RemoteError
	if !errors.As(err, &re) || re.Reason != "disco cheio" || err.Error() != "disco cheio" {
		t.Fatalf("err = %#v", err)
	}
	if string(got) != "abc" {
		t.Fatalf("got %q", got)
	}
}

func TestReaderAbruptDrop(t *testing.T) {
	ctx := testCtx(t)
	a, b := pair(t)
	_ = a.CloseNow()
	_, err := io.ReadAll(NewReader(ctx, b))
	var re *RemoteError
	if !errors.As(err, &re) || re.Reason == "" {
		t.Fatalf("err = %#v", err)
	}
}

func TestReaderGoingAwayIsNotEOF(t *testing.T) {
	ctx := testCtx(t)
	a, b := pair(t)
	go func() { _ = a.Close(websocket.StatusGoingAway, "") }()
	_, err := io.ReadAll(NewReader(ctx, b))
	var re *RemoteError
	if !errors.As(err, &re) {
		t.Fatalf("going away must not look like success: %#v", err)
	}
}

func TestCloseErrTruncatesReason(t *testing.T) {
	ctx := testCtx(t)
	a, b := pair(t)
	long := strings.Repeat("é", 100) // 200 bytes
	go func() { _ = CloseErr(a, long) }()
	_, err := io.ReadAll(NewReader(ctx, b))
	var re *RemoteError
	if !errors.As(err, &re) {
		t.Fatalf("err = %#v", err)
	}
	if len(re.Reason) > 120 || !utf8.ValidString(re.Reason) || !strings.HasPrefix(long, re.Reason) || len(re.Reason) < 100 {
		t.Fatalf("reason %q (%d bytes)", re.Reason, len(re.Reason))
	}
}

// pipeFixture: producer → (srcPeer=src) panel Pipe (dst=dstPeer) → consumer.
type pipeFixture struct {
	producer, src, dst, consumer *websocket.Conn
}

func newPipeFixture(t *testing.T) pipeFixture {
	p, s := pair(t)
	d, c := pair(t)
	return pipeFixture{producer: p, src: s, dst: d, consumer: c}
}

func TestPipeCopiesAndPropagatesNormalClose(t *testing.T) {
	ctx := testCtx(t)
	f := newPipeFixture(t)
	data := randBytes(t, 3<<20)
	go func() {
		_, _ = NewWriter(ctx, f.producer).Write(data)
		_ = CloseOK(f.producer)
	}()
	type res struct {
		n   int64
		err error
	}
	done := make(chan res, 1)
	go func() {
		n, err := Pipe(ctx, f.src, f.dst)
		done <- res{n, err}
	}()
	got, err := io.ReadAll(NewReader(ctx, f.consumer))
	if err != nil {
		t.Fatalf("consumer: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("data differs: %d vs %d", len(got), len(data))
	}
	r := <-done
	if r.err != nil || r.n != int64(len(data)) {
		t.Fatalf("Pipe = %d, %v", r.n, r.err)
	}
}

func TestPipePropagatesErrorReason(t *testing.T) {
	ctx := testCtx(t)
	f := newPipeFixture(t)
	go func() {
		_, _ = NewWriter(ctx, f.producer).Write([]byte("parcial"))
		_ = CloseErr(f.producer, "disco cheio")
	}()
	done := make(chan error, 1)
	go func() {
		_, err := Pipe(ctx, f.src, f.dst)
		done <- err
	}()
	got, err := io.ReadAll(NewReader(ctx, f.consumer))
	var re *RemoteError
	if !errors.As(err, &re) || re.Reason != "disco cheio" {
		t.Fatalf("consumer err = %#v", err)
	}
	if string(got) != "parcial" {
		t.Fatalf("got %q", got)
	}
	perr := <-done
	if !errors.As(perr, &re) || re.Reason != "disco cheio" {
		t.Fatalf("Pipe err = %#v", perr)
	}
}

// The destination failing (e.g. disk full while storing) is reported back to the source.
func TestPipePropagatesDestinationError(t *testing.T) {
	ctx := testCtx(t)
	f := newPipeFixture(t)
	prodErr := make(chan error, 1)
	go func() {
		w := NewWriter(ctx, f.producer)
		buf := make([]byte, 32<<10)
		// the producer only writes; it learns of the failure by reading the close
		rd := make(chan error, 1)
		go func() { _, err := io.Copy(io.Discard, NewReader(ctx, f.producer)); rd <- err }()
		for {
			if _, err := w.Write(buf); err != nil {
				prodErr <- <-rd
				return
			}
			select {
			case err := <-rd:
				prodErr <- err
				return
			default:
			}
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := Pipe(ctx, f.src, f.dst)
		done <- err
	}()
	r := NewReader(ctx, f.consumer)
	if _, err := io.ReadFull(r, make([]byte, 100<<10)); err != nil {
		t.Fatal(err)
	}
	_ = CloseErr(f.consumer, "sem espaço em disco")
	var re *RemoteError
	if err := <-done; !errors.As(err, &re) || re.Reason != "sem espaço em disco" {
		t.Fatalf("Pipe err = %#v", err)
	}
	if err := <-prodErr; !errors.As(err, &re) || re.Reason != "sem espaço em disco" {
		t.Fatalf("producer err = %#v", err)
	}
}

func TestPipeCancelled(t *testing.T) {
	bg := testCtx(t)
	ctx, cancel := context.WithCancel(bg)
	f := newPipeFixture(t)
	go func() { _, _ = io.Copy(io.Discard, NewReader(bg, f.producer)) }() // answers the close
	consumed := make(chan error, 1)
	go func() { _, err := io.ReadAll(NewReader(bg, f.consumer)); consumed <- err }()
	done := make(chan error, 1)
	go func() {
		_, err := Pipe(ctx, f.src, f.dst)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled Pipe returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Pipe did not return after cancel")
	}
	var re *RemoteError
	if err := <-consumed; !errors.As(err, &re) || re.Reason != reasonCancelled {
		t.Fatalf("consumer must see an error close, got %#v", err)
	}
}

func TestPipeProgressReportsRunningTotal(t *testing.T) {
	ctx := testCtx(t)
	f := newPipeFixture(t)
	data := randBytes(t, 1<<20)
	go func() {
		_, _ = NewWriter(ctx, f.producer).Write(data)
		_ = CloseOK(f.producer)
	}()
	var seen []int64
	done := make(chan error, 1)
	go func() {
		n, err := PipeProgress(ctx, f.src, f.dst, func(total int64) { seen = append(seen, total) })
		if err == nil && n != int64(len(data)) {
			err = errors.New("wrong count")
		}
		done <- err
	}()
	if _, err := io.ReadAll(NewReader(ctx, f.consumer)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(seen) < 2 || seen[len(seen)-1] != int64(len(data)) {
		t.Fatalf("progress %v", seen)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] <= seen[i-1] {
			t.Fatalf("not increasing: %v", seen)
		}
	}
}

// Keepalives (empty messages) carry no bytes but count as progress, with the same total, so a
// stall watchdog sees a busy source as alive.
func TestPipeProgressCountsKeepalives(t *testing.T) {
	ctx := testCtx(t)
	f := newPipeFixture(t)
	go func() {
		for i := 0; i < 3; i++ {
			_ = Keepalive(ctx, f.producer)
		}
		_, _ = NewWriter(ctx, f.producer).Write([]byte("dados"))
		_ = Keepalive(ctx, f.producer)
		_ = CloseOK(f.producer)
	}()
	var seen []int64
	done := make(chan error, 1)
	go func() {
		_, err := PipeProgress(ctx, f.src, f.dst, func(total int64) { seen = append(seen, total) })
		done <- err
	}()
	got, err := io.ReadAll(NewReader(ctx, f.consumer))
	if err != nil || string(got) != "dados" {
		t.Fatalf("consumer: %q, %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seen) != "[0 0 0 5 5]" {
		t.Fatalf("progress %v", seen)
	}
}
