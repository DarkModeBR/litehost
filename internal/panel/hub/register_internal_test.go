package hub

import (
	"context"
	"testing"

	"litehost/internal/protocol"
)

// Two connections for one node whose hellos finish out of order: the one accepted last wins.
func TestRegisterKeepsNewestConnection(t *testing.T) {
	h := New(nil, "")
	mk := func() *agentConn {
		ctx, cancel := context.WithCancel(context.Background())
		return &agentConn{nodeID: "n1", ctx: ctx, cancel: cancel, out: make(chan protocol.Envelope, 4), gen: h.seq.Add(1)}
	}
	older, newer := mk(), mk()
	if !h.register(newer) {
		t.Fatal("newer connection refused")
	}
	if h.register(older) {
		t.Fatal("older connection replaced the newer one")
	}
	if h.agents["n1"] != newer || newer.ctx.Err() != nil {
		t.Fatal("newer connection must stay live")
	}
	newest := mk()
	if !h.register(newest) || newer.ctx.Err() == nil || h.agents["n1"] != newest {
		t.Fatal("a newer connection must replace and close the old one")
	}
}
