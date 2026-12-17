package backups

import (
	"errors"
	"strings"

	"litehost/internal/panel/store"
)

// minFreeBytes is the least free disk a holder must have (or twice the last backup's size).
const minFreeBytes = 200 << 20

// ErrNoTarget means no other machine can hold the backup.
var ErrNoTarget = errors.New("Nenhuma outra máquina online para guardar o backup.")

// sameAccount reports whether two machines are known to be in the same cloud account: both
// have the account filled in and it is the same (case and surrounding spaces ignored).
func sameAccount(a, b store.Node) bool {
	x, y := strings.TrimSpace(a.Account), strings.TrimSpace(b.Account)
	return x != "" && y != "" && strings.EqualFold(x, y)
}

// SafeHolder reports whether holder keeps a copy away from the bot's machine and its account
// (another machine, and not the same account when both accounts are filled in).
func SafeHolder(botNode, holder store.Node) bool {
	return holder.ID != botNode.ID && !sameAccount(botNode, holder)
}

type candidate struct {
	id    string
	free  int64
	known bool // free comes from the machine's metrics
}

// PickTarget chooses the machine that keeps the next backup of a bot living on botNode:
// online, not botNode, with free disk ≥ max(2×lastSize, 200 MB) according to its latest
// metrics (a machine that has sent none yet is allowed, after the ones known to fit), and in
// another cloud account when both accounts are filled in. Among those it keeps lastHolder (the
// machine of the previous backup) while it qualifies, else takes the one with the most free
// disk. With no machine of another account it falls back to one of the same account and
// reports sameAccount=true; with none at all it returns ErrNoTarget.
func (s *Service) PickTarget(botNode store.Node, nodes []store.Node, lastHolder string, lastSize int64) (nodeID string, sameAcc bool, err error) {
	need := max(2*lastSize, int64(minFreeBytes))
	var other, same []candidate
	for _, n := range nodes {
		if n.ID == botNode.ID || !s.isOnline(n.ID) {
			continue
		}
		free, known := s.freeBytes(n.ID)
		if known && free < need {
			continue
		}
		c := candidate{id: n.ID, free: free, known: known}
		if sameAccount(botNode, n) {
			same = append(same, c)
		} else {
			other = append(other, c)
		}
	}
	if id := choose(other, lastHolder); id != "" {
		return id, false, nil
	}
	if id := choose(same, lastHolder); id != "" {
		return id, true, nil
	}
	return "", false, ErrNoTarget
}

// choose returns lastHolder if it is a candidate, else the candidate with the most known free
// disk (machines without metrics last; ties keep the list order). "" when cs is empty.
func choose(cs []candidate, lastHolder string) string {
	best := -1
	for i, c := range cs {
		if c.id == lastHolder && lastHolder != "" {
			return c.id
		}
		if best < 0 || better(c, cs[best]) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	return cs[best].id
}

func better(a, b candidate) bool {
	if a.known != b.known {
		return a.known
	}
	return a.free > b.free
}
