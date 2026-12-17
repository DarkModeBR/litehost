package sched

import (
	"errors"
	"testing"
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
