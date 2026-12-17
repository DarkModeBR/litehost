package sched

import (
	"errors"
	"testing"

	"litehost/internal/panel/store"
)

func TestPickNode(t *testing.T) {
	nodes := []NodeLoad{
		{ID: "A", Online: true, TotalMB: 1004, ReservedMB: 256, ExtraReserveMB: 100}, // free 498
		{ID: "B", Online: true, TotalMB: 1004, ReservedMB: 128},                      // free 726
		{ID: "C", Online: false, TotalMB: 4000},                                      // offline: never picked
	}
	id, fits, err := PickNode(nodes, 256)
	if err != nil || id != "B" || !fits {
		t.Fatalf("want B fits: %q %v %v", id, fits, err)
	}
	id, fits, err = PickNode(nodes, 900)
	if err != nil || id != "B" || fits {
		t.Fatalf("want B not fitting: %q %v %v", id, fits, err)
	}
	// exact fit counts as fitting
	if _, fits, _ := PickNode(nodes, 726); !fits {
		t.Fatal("726 should fit exactly")
	}
	_, _, err = PickNode([]NodeLoad{{ID: "A", TotalMB: 1004}, {ID: "B", TotalMB: 1004}}, 128)
	if !errors.Is(err, ErrNoNodesOnline) || err.Error() != "Nenhuma máquina online." {
		t.Fatalf("want ErrNoNodesOnline, got %v", err)
	}
	if _, _, err := PickNode(nil, 128); !errors.Is(err, ErrNoNodesOnline) {
		t.Fatalf("empty: %v", err)
	}
}

func TestPickNodeTieLowestID(t *testing.T) {
	nodes := []NodeLoad{
		{ID: "z9", Online: true, TotalMB: 1004},
		{ID: "a1", Online: true, TotalMB: 1004},
		{ID: "m5", Online: true, TotalMB: 1004},
	}
	if id, _, _ := PickNode(nodes, 128); id != "a1" {
		t.Fatalf("tie → lowest id, got %q", id)
	}
}

func TestLoads(t *testing.T) {
	nodes := []store.Node{{ID: "A", TotalMB: 1004, IsLocal: true}, {ID: "B", TotalMB: 1004}, {ID: "C", TotalMB: 2000}}
	bots := []store.Bot{{ID: "b1", NodeID: "A", MemoryMB: 256}, {ID: "b2", NodeID: "B", MemoryMB: 128}, {ID: "b3", NodeID: "B", MemoryMB: 64}}
	online := map[string]bool{"A": true, "B": true}
	got := Loads(nodes, bots, func(id string) bool { return online[id] })
	want := []NodeLoad{
		{ID: "A", Online: true, TotalMB: 1004, ReservedMB: 256, ExtraReserveMB: LocalExtraReserveMB},
		{ID: "B", Online: true, TotalMB: 1004, ReservedMB: 192},
		{ID: "C", Online: false, TotalMB: 2000},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%d: %+v want %+v", i, got[i], want[i])
		}
	}
	if got[0].Free() != 1004-256-SystemReserveMB-LocalExtraReserveMB {
		t.Fatalf("free %d", got[0].Free())
	}
}
