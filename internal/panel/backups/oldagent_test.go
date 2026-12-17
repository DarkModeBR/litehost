package backups

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"

	"litehost/internal/panel/hub/hubtest"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

// oldAgent connects an agent from before v0.3 for m: its hello has no caps and it answers every
// command it does not know (tunnel.open, backup.*) like the old agent did.
func (e *env) oldAgent(m machine) *hubtest.Agent {
	e.t.Helper()
	a, _, err := hubtest.Dial(e.srv.URL+"/api/agent/ws", m.token)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(a.Close)
	a.Handle(func(env protocol.Envelope) (any, error) {
		switch env.Type {
		case protocol.TypeStart, protocol.TypeStop, protocol.TypeRestart, protocol.TypeDelete:
			return struct{}{}, nil
		}
		return nil, errors.New("comando desconhecido")
	})
	if err := a.Hello(protocol.Hello{TotalMB: 1004, AgentVersion: "0.2.0"}); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "old agent online", func() bool { return e.h.Online(m.node.ID) })
	return a
}

// A backup whose bot machine or holder still runs a v0.2 agent fails with a message that
// says to update that agent, never the raw "comando desconhecido".
func TestOldAgentFailuresSayUpdate(t *testing.T) {
	e := newEnv(t)
	src, hold := e.machine("origem", "c1"), e.machine("guarda", "c2")
	b := e.bot("abcd1234", src.node.ID)
	e.oldAgent(src)
	e.agent(hold, 50)
	_, err := e.svc.Run(context.Background(), b.ID, store.BackupManual)
	if err == nil || err.Error() != protocol.MsgOldAgent {
		t.Fatalf("old source: %v", err)
	}

	e2 := newEnv(t)
	src2, hold2 := e2.machine("origem", "c1"), e2.machine("guarda", "c2")
	b2 := e2.bot("abcd1234", src2.node.ID)
	fs := e2.agent(src2, 50)
	fs.archive = sendArchive([]byte("zip"))
	e2.oldAgent(hold2)
	_, err = e2.svc.Run(context.Background(), b2.ID, store.BackupManual)
	if err == nil || err.Error() != msgOldHolder {
		t.Fatalf("old holder: %v", err)
	}
	for _, msg := range []string{protocol.MsgOldAgent, msgOldHolder} {
		if !strings.HasPrefix(msg, "Atualize o agente") {
			t.Fatalf("message %q", msg)
		}
	}
}

// The catch-up at start skips the bots of machines whose agent is too old for backups (it
// would only record a failure for each); bots of up-to-date or offline machines still run.
func TestCatchUpSkipsOldAgents(t *testing.T) {
	e := newEnv(t)
	oldM, newM, offM := e.machine("antiga", "c1"), e.machine("nova", "c2"), e.machine("desligada", "c3")
	e.bot("old00001", oldM.node.ID)
	e.bot("old00002", oldM.node.ID)
	e.bot("new00001", newM.node.ID)
	e.bot("off00001", offM.node.ID)
	e.oldAgent(oldM)
	e.agent(newM, 50)
	var mu sync.Mutex
	var ran []string
	sc := &Scheduler{Svc: e.svc, Hour: 4, run: func(_ context.Context, botID, _ string) (store.Backup, error) {
		mu.Lock()
		defer mu.Unlock()
		ran = append(ran, botID)
		return store.Backup{}, nil
	}}
	sc.CatchUp(context.Background())
	mu.Lock()
	defer mu.Unlock()
	sort.Strings(ran)
	if strings.Join(ran, ",") != "new00001,off00001" {
		t.Fatalf("ran %v", ran)
	}
}
