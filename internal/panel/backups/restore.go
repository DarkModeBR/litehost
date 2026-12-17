package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/sched"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

const (
	// restoreConfirmTimeout is restore.confirm's deadline: the agent waits up to 10 min for
	// the restore to swap the files in.
	restoreConfirmTimeout = 10*time.Minute + 30*time.Second
	// botCallTimeout bounds bot.stop / bot.start / bot.delete (a delete's RemoveAll can be slow).
	botCallTimeout = 2 * time.Minute
	// ghostRetryEvery / ghostRetries: how a half-made copy that its machine refuses to delete
	// for now (the restore there still holds the bot) is retried in the background.
	ghostRetryEvery = 15 * time.Second
	ghostRetries    = 40
	// startRetryPause: before the second try to start the bot again on its machine after a
	// failed move or restore elsewhere.
	startRetryPause = 3 * time.Second
)

var (
	// ErrNodeNotFound: the chosen machine does not exist.
	ErrNodeNotFound = errors.New("Máquina não encontrada.")
	// ErrTargetOffline: the chosen machine is offline.
	ErrTargetOffline = errors.New("A máquina escolhida está offline.")
	// ErrBotNodeDown: a restore onto the bot's own machine, which is offline.
	ErrBotNodeDown = errors.New("A máquina do bot está offline. Escolha outra máquina para restaurar o backup nela.")
	// ErrNoRAM: the chosen machine has not enough free RAM for the bot (same rule as creating a bot).
	ErrNoRAM = errors.New("A máquina escolhida não tem RAM livre suficiente para este bot.")

	errInternal = errors.New("Erro interno durante a operação.")
)

// SitePortError: the bot's site is enabled and an enabled site of another bot on the chosen
// machine already uses its port (the bot would get the same PORT there).
type SitePortError struct{ Port int }

func (e *SitePortError) Error() string {
	return fmt.Sprintf("Outro bot da máquina de destino já usa a porta %d.", e.Port)
}

// checkSitePort refuses a machine where the bot's enabled site would clash (SitePortError).
func (s *Service) checkSitePort(bot store.Bot, nodeID string) error {
	if !bot.Site.Enabled {
		return nil
	}
	taken, err := s.St.SitePortTaken(nodeID, bot.Site.Port, bot.ID)
	if err != nil {
		return err
	}
	if taken {
		return &SitePortError{Port: bot.Site.Port}
	}
	return nil
}

// job is a restore or move about to run: the bot as read under its job lock, the machine it
// goes to, and what to release when it ends.
type job struct {
	name    string // restore | move
	bot     store.Bot
	backup  store.Backup // restore only
	target  store.Node
	unlock  func()
	release func() // backup protection (restore only)
}

func (j *job) end() {
	if j.release != nil {
		j.release()
	}
	j.unlock()
}

// lockBot takes the bot's job lock for name and reads the bot under it (so a move that just
// finished is seen). The caller must call unlock unless an error is returned.
func (s *Service) lockBot(botID, name string) (store.Bot, func(), error) {
	unlock, ok := s.Jobs.TryLock(botID, name)
	if !ok {
		return store.Bot{}, nil, ErrBusy
	}
	bot, err := s.St.GetBot(botID)
	if err != nil {
		unlock()
		return store.Bot{}, nil, err
	}
	return bot, unlock, nil
}

func (s *Service) node(id string) (store.Node, error) {
	if !protocol.ValidBotID(id) {
		return store.Node{}, ErrNodeNotFound
	}
	nodes, err := s.St.ListNodes()
	if err != nil {
		return store.Node{}, err
	}
	for _, n := range nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return store.Node{}, ErrNodeNotFound
}

// checkRAM applies the bot-creation rule (sched): the machine's free RAM, after what its bots
// reserve and the system reserve, must hold the bot's memory.
func (s *Service) checkRAM(bot store.Bot, nodeID string) error {
	nodes, err := s.St.ListNodes()
	if err != nil {
		return err
	}
	bots, err := s.St.ListBots()
	if err != nil {
		return err
	}
	for _, l := range sched.Loads(nodes, bots, s.isOnline) {
		if l.ID == nodeID {
			if l.Free() < bot.MemoryMB {
				return ErrNoRAM
			}
			return nil
		}
	}
	return ErrNodeNotFound
}

// Restore puts the bot back to the state of one of its backups, on targetNodeID ("" = the
// bot's machine). It holds the bot's job lock and protects the backup for its whole run, and
// reports through bot.job events (job "restore") ending in done or failed.
//
// On the bot's own machine: a safety backup of the current state first (failing it aborts
// with nothing changed), then the holder streams the backup (store-get) into the bot's
// machine (restore), which swaps the files in and reinstalls and starts the bot; the current
// version goes back to the backup's when it is still kept.
//
// On another machine (also the way to recover a bot whose machine is gone): a safety backup
// and a stop when the bot's machine is online, then the backup is restored there creating the
// bot (spec + env), the bot's machine becomes the target, and the old copy is deleted (or,
// when its machine is offline, tombstoned and deleted when it reconnects). A failure before
// the switch removes what was begun on the target and starts the bot again where it was.
func (s *Service) Restore(ctx context.Context, botID, backupID, targetNodeID string) error {
	j, err := s.planRestore(botID, backupID, targetNodeID)
	if err != nil {
		return err
	}
	return s.runJob(ctx, j, "Preparando a restauração…", s.restore)
}

// StartRestore is Restore in the background: the checks (job lock, backup, machines) fail
// here; the rest reports through bot.job events.
func (s *Service) StartRestore(botID, backupID, targetNodeID string) error {
	j, err := s.planRestore(botID, backupID, targetNodeID)
	if err != nil {
		return err
	}
	go func() { _ = s.runJob(context.Background(), j, "Preparando a restauração…", s.restore) }()
	return nil
}

func (s *Service) planRestore(botID, backupID, targetID string) (*job, error) {
	bot, unlock, err := s.lockBot(botID, "restore")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*job, error) {
		unlock()
		return nil, err
	}
	bk, err := s.get(botID, backupID)
	switch {
	case err != nil:
		return fail(err)
	case bk.Status == store.BackupRunning:
		return fail(ErrRunning)
	case bk.Status != store.BackupOK:
		return fail(ErrNotReady)
	case !s.isOnline(bk.NodeID):
		return fail(ErrUnavailable)
	}
	if targetID == "" {
		targetID = bot.NodeID
	}
	target, err := s.node(targetID)
	if err != nil {
		return fail(err)
	}
	if !s.isOnline(target.ID) {
		if target.ID == bot.NodeID {
			return fail(ErrBotNodeDown)
		}
		return fail(ErrTargetOffline)
	}
	if target.ID != bot.NodeID {
		if err := s.checkRAM(bot, target.ID); err != nil {
			return fail(err)
		}
		if err := s.checkSitePort(bot, target.ID); err != nil {
			return fail(err)
		}
	}
	return &job{name: "restore", bot: bot, backup: bk, target: target, unlock: unlock, release: s.Protect(bk.ID)}, nil
}

// runJob runs a planned job, releases it, and reports how it ended (a bot.job done with fn's
// message, or failed with its error). A panic is recovered and reported as a failure.
func (s *Service) runJob(ctx context.Context, j *job, first string, fn func(context.Context, *job) (string, error)) (err error) {
	defer j.end()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico em operação do bot", "job", j.name, "bot", j.bot.ID, "panic", fmt.Sprint(r))
			err = errInternal
			s.jobEvent(j.bot, j.name, "failed", err.Error(), 0)
		}
	}()
	s.jobEvent(j.bot, j.name, "running", first, 0)
	msg, err := fn(ctx, j)
	if err != nil {
		err = errors.New(message(err))
		slog.Warn("operação do bot falhou", "job", j.name, "bot", j.bot.ID, "target", j.target.ID, "error", err.Error())
		s.jobEvent(j.bot, j.name, "failed", err.Error(), 0)
		return err
	}
	slog.Info("operação do bot concluída", "job", j.name, "bot", j.bot.ID, "node", j.target.ID)
	s.jobEvent(j.bot, j.name, "done", msg, 0)
	return nil
}

func (s *Service) restore(ctx context.Context, j *job) (string, error) {
	same := j.target.ID == j.bot.NodeID
	oldOnline := s.isOnline(j.bot.NodeID)
	missing := false // the bot's machine answered that it does not have the bot
	if same || oldOnline {
		if rec, err := s.RunLocked(ctx, j.bot.ID, store.BackupSafety, j.backup.ID); err != nil {
			if message(err) != protocol.MsgBotNotFound {
				return "", fmt.Errorf("Não foi possível fazer o backup de segurança, então nada foi alterado: %s", message(err))
			}
			// The machine lost the bot (it ran on a panel machine reinstalled from a panel
			// backup): there is nothing there to protect, and on that machine the restore
			// creates the bot again. The failed safety record would only confuse the list.
			missing = true
			slog.Info("bot ausente na máquina; a restauração vai recriá-lo", "bot", j.bot.ID, "node", j.bot.NodeID)
			if rec.ID != "" {
				if derr := s.St.DeleteBackupRecord(rec.ID); derr != nil {
					slog.Warn("falha ao apagar o registro do backup de segurança", "bot", j.bot.ID, "error", derr.Error())
				}
			}
		}
	}
	args, _ := json.Marshal(protocol.StoreArgs{BackupID: j.backup.ID})
	src := protocol.TunnelOpenReq{Kind: protocol.TunnelStoreGet, BotID: j.bot.ID, Args: args}
	msg := "Backup restaurado. O bot está reinstalando as dependências e liga em seguida."
	if same {
		ra, err := s.restoreArgs(j.bot, missing)
		if err != nil {
			return "", err
		}
		var opened bool
		if err := s.pipeRestore(ctx, j, j.backup.NodeID, src, holderErr, ra, nil, &opened); err != nil {
			if strings.HasPrefix(message(err), protocol.RestoreSwappedPrefix) {
				s.pointVersion(j) // the files are the backup's even though the bot did not come up
			} else if missing && opened {
				s.dropHalfMade(j.bot.ID, j.target.ID)
			}
			return "", err
		}
	} else {
		if err := s.relocate(ctx, j, j.backup.NodeID, src, holderErr, oldOnline && !missing); err != nil {
			return "", err
		}
		msg = fmt.Sprintf("Backup restaurado na máquina %s. O bot está reinstalando as dependências e liga em seguida.", j.target.Name)
	}
	s.pointVersion(j)
	return msg, nil
}

// pointVersion makes the backup's version the bot's current one again when it is still kept;
// otherwise no version is current and the bot is marked as running the code of the backup
// (the Versões tab says "Código restaurado do backup de <data>"). It runs only at the end of
// a restore this panel process saw: a panel restarted while the agent swapped the files in
// leaves the pointer on the version from before (accepted; docs/INSTALACAO.md tells the user
// to run the restore again, which sets it).
func (s *Service) pointVersion(j *job) {
	vid := j.backup.VersionID
	if vid != "" {
		if _, err := s.St.GetVersion(j.bot.ID, vid); err == nil {
			if err := s.St.SetCurrentVersion(j.bot.ID, vid); err != nil {
				slog.Warn("falha ao marcar a versão do backup como atual", "bot", j.bot.ID, "version", vid, "error", err.Error())
			}
			return
		}
	}
	if err := s.St.MarkCodeRestored(j.bot.ID, j.backup.CreatedAt); err != nil {
		slog.Warn("falha ao marcar o código como restaurado do backup", "bot", j.bot.ID, "backup", j.backup.ID, "error", err.Error())
	}
}

func specOf(b store.Bot) protocol.BotSpec {
	return protocol.BotSpec{ID: b.ID, Name: b.Name, Language: b.Language, Entry: b.Entry, MemoryMB: b.MemoryMB, Enabled: b.Enabled}
}

// restoreArgs are the restore tunnel's args: the panel's spec and env of the bot (a restore
// reapplies the panel's current variables, with the site's PORT; backups never carry them).
func (s *Service) restoreArgs(bot store.Bot, create bool) (protocol.RestoreArgs, error) {
	env, err := s.St.AgentEnv(bot)
	if err != nil {
		return protocol.RestoreArgs{}, err
	}
	spec := specOf(bot)
	return protocol.RestoreArgs{Create: create, Spec: &spec, Env: env}, nil
}

// relocate brings the bot up on j.target from a stream that srcReq opens on srcNode (the
// bot's archive for a move, a stored backup for a restore elsewhere), then makes j.target
// the bot's machine and deletes the copy on the old one. With stopOld the bot is first
// stopped on its old machine (never two copies running). Until the switch, a failure (or a
// panic) deletes what was begun on the target and starts the bot again on its old machine;
// a start that fails twice is added to the error.
//
// Every copy the panel cannot delete at once is tombstoned (store), so the hub deletes it when
// its machine reconnects: the target's before the restore begins (until the switch it is a
// copy to discard, even if the panel stops half-way), the old machine's at the switch.
func (s *Service) relocate(ctx context.Context, j *job, srcNode string, srcReq protocol.TunnelOpenReq,
	srcErr func(error) error, stopOld bool) (err error) {
	oldNode := j.bot.NodeID
	ra, err := s.restoreArgs(j.bot, true)
	if err != nil {
		return err
	}
	added, err := s.St.AddTombstone(j.bot.ID, j.target.ID)
	if err != nil {
		return err
	}
	var stopTried, opened, switched bool
	defer func() {
		if r := recover(); r != nil {
			slog.Error("pânico ao mudar o bot de máquina", "bot", j.bot.ID, "panic", fmt.Sprint(r))
			err = errInternal
		}
		if err == nil || switched {
			return
		}
		switch {
		case opened: // RestoreFrom create may have left a half-made bot there
			s.dropGhost(j.bot.ID, j.target.ID)
		case added: // nothing was begun there (an older tombstone is kept)
			s.forgetTombstone(j.bot.ID, j.target.ID)
		}
		if stopTried && j.bot.Enabled {
			if serr := s.startAgain(oldNode, j.bot.ID); serr != nil {
				why := strings.TrimSuffix(message(nodeErr(serr, "do bot")), ".")
				err = fmt.Errorf("%s Não foi possível religar o bot na máquina atual (%s); use Ligar.", sentence(message(err)), why)
			}
		}
	}()
	ready := func() error {
		if !stopOld {
			return nil
		}
		stopTried = true
		s.jobEvent(j.bot, j.name, "running", "Parando o bot na máquina atual…", 0)
		if err := s.botCall(ctx, oldNode, protocol.TypeStop, j.bot.ID); err != nil {
			return fmt.Errorf("Não foi possível parar o bot na máquina atual: %s", message(nodeErr(err, "do bot")))
		}
		return nil
	}
	if err := s.pipeRestore(ctx, j, srcNode, srcReq, srcErr, ra, ready, &opened); err != nil {
		return err
	}
	// One write: the new machine, its status (the new machine's first statuses arrived while
	// the bot still belonged to the old one; later ones win) and the old copy's tombstone.
	if err := s.St.SetBotNode(j.bot.ID, j.target.ID, protocol.StatusInstalling); err != nil {
		slog.Error("falha ao trocar a máquina do bot", "bot", j.bot.ID, "error", err.Error())
		return errors.New("Não foi possível registrar a nova máquina do bot.")
	}
	switched = true
	j.bot.NodeID = j.target.ID
	// Browsers see installing first; from RehomeBot on, the new machine's statuses, log lines
	// and metrics are accepted (and its log followed), the old machine's refused.
	s.broadcast(hub.Event{Type: "bot.status", NodeID: j.target.ID, BotID: j.bot.ID, Status: protocol.StatusInstalling})
	s.Hub.RehomeBot(j.bot.ID, j.target.ID)
	if !s.isOnline(oldNode) {
		slog.Info("cópia antiga do bot será removida quando a máquina voltar", "bot", j.bot.ID, "node", oldNode)
		return nil
	}
	s.jobEvent(j.bot, j.name, "running", "Removendo o bot da máquina anterior…", 0)
	if err := s.botCall(ctx, oldNode, protocol.TypeDelete, j.bot.ID); err != nil && message(err) != protocol.MsgBotNotFound {
		slog.Warn("falha ao remover o bot da máquina anterior; será removido quando ela reconectar",
			"bot", j.bot.ID, "node", oldNode, "error", err.Error())
		return nil
	}
	s.forgetTombstone(j.bot.ID, oldNode)
	return nil
}

// sentence ends msg with a period, so another sentence can follow it.
func sentence(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" || strings.HasSuffix(msg, ".") || strings.HasSuffix(msg, "!") || strings.HasSuffix(msg, "?") {
		return msg
	}
	return msg + "."
}

// startAgain starts the bot on nodeID after a failed move or restore elsewhere stopped it
// there, trying twice.
func (s *Service) startAgain(nodeID, botID string) error {
	err := s.botCall(context.Background(), nodeID, protocol.TypeStart, botID)
	if err == nil {
		return nil
	}
	pause := s.startRetry
	if pause <= 0 {
		pause = startRetryPause
	}
	time.Sleep(pause)
	return s.botCall(context.Background(), nodeID, protocol.TypeStart, botID)
}

func (s *Service) forgetTombstone(botID, nodeID string) {
	if err := s.St.DeleteTombstone(botID, nodeID); err != nil {
		slog.Warn("falha ao apagar marca de remoção do bot", "bot", botID, "node", nodeID, "error", err.Error())
	}
}

// dropGhost deletes the copy of the bot that a failed move or restore elsewhere began on
// nodeID, and its tombstone once that worked. If the machine refuses for now (its restore may
// still hold the bot, e.g. after a confirm timeout), it retries in the background, each time
// under the bot's job lock and only while the bot does not live on that machine. While the
// machine is offline, or after the retries, the tombstone stays and the hub deletes the copy
// when the machine reconnects.
// dropHalfMade removes, best effort, what a failed restore that was creating the bot on its
// own machine may have left there: the bot was missing on it before, so it is missing again.
// No tombstone: the bot still belongs to that machine and a later restore recreates it.
func (s *Service) dropHalfMade(botID, nodeID string) {
	if err := s.botCall(context.Background(), nodeID, protocol.TypeDelete, botID); err != nil && message(err) != protocol.MsgBotNotFound {
		slog.Warn("falha ao remover a cópia incompleta do bot", "bot", botID, "node", nodeID, "error", err.Error())
	}
}

func (s *Service) dropGhost(botID, nodeID string) {
	if _, err := s.St.AddTombstone(botID, nodeID); err != nil { // normally already there (relocate)
		slog.Warn("falha ao marcar a cópia incompleta do bot para remoção", "bot", botID, "node", nodeID, "error", err.Error())
	}
	err := s.botCall(context.Background(), nodeID, protocol.TypeDelete, botID)
	if err == nil {
		s.forgetTombstone(botID, nodeID)
		return
	}
	if errors.Is(err, hub.ErrNodeOffline) {
		slog.Info("cópia incompleta do bot será removida quando a máquina voltar", "bot", botID, "node", nodeID)
		return
	}
	every := s.ghostRetry
	if every <= 0 {
		every = ghostRetryEvery
	}
	go func() {
		for i := 0; i < ghostRetries; i++ {
			time.Sleep(every)
			unlock, ok := s.Jobs.TryLock(botID, "cleanup")
			if !ok {
				continue
			}
			b, gerr := s.St.GetBot(botID)
			switch {
			case gerr == nil && b.NodeID == nodeID: // it lives there now (a later move or restore)
				unlock()
				return
			case gerr != nil && !errors.Is(gerr, store.ErrNotFound):
				unlock()
				continue
			}
			err := s.botCall(context.Background(), nodeID, protocol.TypeDelete, botID)
			if err == nil {
				s.forgetTombstone(botID, nodeID)
			}
			unlock()
			if err == nil || errors.Is(err, hub.ErrNodeOffline) {
				return
			}
		}
		slog.Error("não foi possível remover a cópia incompleta do bot; nova tentativa quando a máquina reconectar",
			"bot", botID, "node", nodeID)
	}()
}

// botCall sends a bot command (stop, start, delete) with a 2 min deadline. Errors are
// returned and also logged.
func (s *Service) botCall(ctx context.Context, nodeID, typ, botID string) error {
	cctx, cancel := context.WithTimeout(ctx, botCallTimeout)
	defer cancel()
	err := s.Hub.Call(cctx, nodeID, typ, protocol.BotRef{BotID: botID}, nil)
	if err != nil {
		slog.Warn("comando do bot falhou", "type", typ, "node", nodeID, "bot", botID, "error", err.Error())
	}
	return err
}

func (s *Service) restoreConfirmLimit() time.Duration {
	if s.restoreWait > 0 {
		return s.restoreWait
	}
	return restoreConfirmTimeout
}

// pipeRestore streams what srcReq opens on srcNode into a restore tunnel on j.target with
// args, then waits for restore.confirm: only its success means the files were swapped in (a
// piped tunnel cannot carry the restore's result). ready runs once the heavy-transfer slot is
// taken, before any tunnel; opened (when non-nil) is set once the restore tunnel exists.
func (s *Service) pipeRestore(ctx context.Context, j *job, srcNode string, srcReq protocol.TunnelOpenReq,
	srcErr func(error) error, args protocol.RestoreArgs, ready func() error, opened *bool) error {
	s.jobEvent(j.bot, j.name, "running", "Aguardando a vez para copiar…", 0)
	release, err := s.Jobs.Heavy(ctx, srcNode)
	if err != nil {
		return err
	}
	defer release()
	if ready != nil {
		if err := ready(); err != nil {
			return err
		}
	}
	s.Hub.ClearInstallLog(j.bot.ID) // the restore reinstalls: its install log starts afresh
	copying := "Copiando o backup para a máquina…"
	if j.name == "move" {
		copying = "Copiando os arquivos para a nova máquina…"
	}
	s.jobEvent(j.bot, j.name, "running", copying, 0)

	tctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	src, err := s.Hub.OpenTunnel(tctx, srcNode, srcReq)
	if err != nil {
		return srcErr(err)
	}
	defer src.CloseNow()
	raw, _ := json.Marshal(args)
	dst, tunnelID, err := s.Hub.OpenTunnelID(tctx, j.target.ID, protocol.TunnelOpenReq{Kind: protocol.TunnelRestore, BotID: j.bot.ID, Args: raw})
	if err != nil {
		_ = tunnel.CloseErr(src, "a máquina de destino não abriu a conexão")
		return nodeErr(err, "de destino")
	}
	if opened != nil {
		*opened = true
	}
	defer dst.CloseNow()

	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var lastEvent time.Time
	progress := func(n int64) {
		t := time.Now()
		last.Store(t.UnixNano())
		if t.Sub(lastEvent) >= eventEvery {
			lastEvent = t
			s.jobEvent(j.bot, j.name, "running", copying, n)
		}
	}
	stop := make(chan struct{})
	go s.watch(tctx, cancel, &last, stop)
	n, err := tunnel.PipeProgress(tctx, src, dst, progress)
	close(stop)
	if err != nil {
		if errors.Is(context.Cause(tctx), errStalled) {
			err = errStalled
		}
		return err
	}

	s.jobEvent(j.bot, j.name, "running", "Restaurando os arquivos na máquina…", n)
	cctx, ccancel := context.WithTimeout(ctx, s.restoreConfirmLimit())
	defer ccancel()
	err = s.Hub.Call(cctx, j.target.ID, protocol.TypeRestoreConfirm, protocol.RestoreConfirmReq{BotID: j.bot.ID, TunnelID: tunnelID}, nil)
	if err != nil {
		return nodeErr(err, "de destino")
	}
	return nil
}

// nodeErr words a hub failure about a machine ("do bot", "de destino").
func nodeErr(err error, who string) error {
	switch {
	case errors.Is(err, hub.ErrNodeOffline):
		return fmt.Errorf("A máquina %s ficou offline.", who)
	case errors.Is(err, hub.ErrTimeout):
		return fmt.Errorf("A máquina %s não respondeu a tempo.", who)
	case protocol.IsUnknownCommand(err.Error()):
		if who == "de destino" {
			return errors.New(msgOldTarget)
		}
		return errors.New(protocol.MsgOldAgent)
	}
	return err
}
