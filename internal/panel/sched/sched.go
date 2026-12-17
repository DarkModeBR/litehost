// Package sched picks the machine a new bot runs on.
package sched

import (
	"errors"

	"litehost/internal/panel/store"
)

// SystemReserveMB is the RAM kept free on every node for the OS and the agent.
const SystemReserveMB = 150

// LocalExtraReserveMB is also kept free on the node that runs the panel.
const LocalExtraReserveMB = 100

// NodeLoad is a node as seen by the scheduler.
// ExtraReserveMB is additional RAM kept free (100 for the node that also runs the panel).
type NodeLoad struct {
	ID                                  string
	Online                              bool
	TotalMB, ReservedMB, ExtraReserveMB int
}

// ErrNoNodesOnline is returned when no node is online.
var ErrNoNodesOnline = errors.New("Nenhuma máquina online.")

// Free is the RAM still available for bots on n.
func (n NodeLoad) Free() int {
	return n.TotalMB - n.ReservedMB - SystemReserveMB - n.ExtraReserveMB
}

// PickNode returns the online node with the most free RAM (ties → lowest ID) and whether
// wantMB fits in it. The best node is returned even when it does not fit, so the caller can
// ask the user to choose.
func PickNode(nodes []NodeLoad, wantMB int) (id string, fits bool, err error) {
	best := -1
	for i, n := range nodes {
		if !n.Online {
			continue
		}
		if best < 0 || n.Free() > nodes[best].Free() || (n.Free() == nodes[best].Free() && n.ID < nodes[best].ID) {
			best = i
		}
	}
	if best < 0 {
		return "", false, ErrNoNodesOnline
	}
	return nodes[best].ID, nodes[best].Free() >= wantMB, nil
}

// Loads is every node's load: the RAM its bots reserve and, for the panel's own node, the
// extra reserve. online reports whether a node is connected.
func Loads(nodes []store.Node, bots []store.Bot, online func(nodeID string) bool) []NodeLoad {
	reserved := map[string]int{}
	for _, b := range bots {
		reserved[b.NodeID] += b.MemoryMB
	}
	out := make([]NodeLoad, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, LoadOf(n, reserved[n.ID], online(n.ID)))
	}
	return out
}

// LoadOf is node n's load given the RAM its bots reserve.
func LoadOf(n store.Node, reservedMB int, online bool) NodeLoad {
	l := NodeLoad{ID: n.ID, Online: online, TotalMB: n.TotalMB, ReservedMB: reservedMB}
	if n.IsLocal {
		l.ExtraReserveMB = LocalExtraReserveMB
	}
	return l
}
