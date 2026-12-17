package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

var errPeerClosed = errors.New("o painel encerrou o túnel")

// ServeBackups wires the backup engine into the client: the archive, restore, store-put and
// store-get tunnel kinds, and the backup.delete / backup.confirm commands. Call it before Run:
// it also repairs or removes what a previous run left half-done (interrupted restores,
// snapshots, spooled zips, partial backups), since nothing can be in flight yet.
func (c *Client) ServeBackups(d *Deployer, s *BackupStore) {
	c.Store = s
	if err := os.RemoveAll(filepath.Join(d.Lay.DataRoot, "tmp")); err != nil {
		slog.Warn("falha ao limpar a pasta temporária do agente", "error", err.Error())
	}
	s.removeParts()
	d.RepairRestores()
	c.HandleTunnel(protocol.TunnelArchive, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		ctx = watchPeer(ctx, conn)
		// The zip writer makes many small writes: 64 KB messages, not one per write.
		w := archiveWriter{
			Writer: bufio.NewWriterSize(tunnel.NewWriter(ctx, conn), 64<<10),
			beat:   func() error { return tunnel.Keepalive(ctx, conn) },
		}
		return peerCause(ctx, d.Archive(ctx, req.BotID, w))
	})
	c.HandleTunnel(protocol.TunnelRestore, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		return c.restoreTunnel(ctx, d, req, conn)
	})
	c.HandleTunnel(protocol.TunnelStorePut, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.StoreArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		_, err := s.Put(req.BotID, a.BackupID, tunnel.NewReader(ctx, conn))
		return err
	})
	c.HandleTunnel(protocol.TunnelStoreGet, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.StoreArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		f, err := s.Open(req.BotID, a.BackupID)
		if err != nil {
			return err
		}
		defer f.Close()
		ctx = watchPeer(ctx, conn)
		_, err = io.Copy(tunnel.NewWriter(ctx, conn), f)
		return peerCause(ctx, err)
	})
}

// ServePanelBackups wires the panel's own backups into the client: the panel-put tunnel kind
// and the panel.backup.confirm command. Call it before Run: partial files a previous run left
// are removed, since nothing can be in flight yet.
func (c *Client) ServePanelBackups(s *PanelStore) {
	c.PanelStore = s
	s.removeParts()
	c.HandleTunnel(protocol.TunnelPanelPut, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.PanelPutArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		_, err := s.Put(a.Name, tunnel.NewReader(ctx, conn))
		return err
	})
}

// handlePanelConfirm serves panel.backup.confirm.
func (c *Client) handlePanelConfirm(ctx context.Context, env protocol.Envelope) (any, error) {
	s := c.PanelStore
	if s == nil {
		return nil, errors.New("agente não configurado")
	}
	var req protocol.PanelBackupConfirmReq
	if env.Decode(&req) != nil {
		return nil, errBadRequest
	}
	return struct{}{}, s.Confirm(ctx, req.Name, req.Size)
}

// restoreTunnel spools the zip the panel sends into the agent's tmp dir, then restores it.
// The panel pipes the zip in and closes the tunnel as soon as it is sent, so the outcome
// travels through restore.confirm instead: it is recorded under the tunnel id when the
// restore hands off to install/start (success) or fails before that. A failed restore is
// also reported like a failed deploy (install log line + bot status).
func (c *Client) restoreTunnel(ctx context.Context, d *Deployer, req protocol.TunnelOpenReq, conn *websocket.Conn) (err error) {
	if !protocol.ValidBotID(req.BotID) {
		return fmt.Errorf("id de bot inválido: %q", req.BotID)
	}
	finish := c.restores.start(req.TunnelID, req.BotID)
	defer func() {
		if r := recover(); r != nil {
			finish(errors.New("erro interno no agente"))
			panic(r) // safeHandle turns it into the tunnel's error
		}
		finish(err) // no-op when the restore already handed off
	}()
	var a protocol.RestoreArgs
	if len(req.Args) > 0 && json.Unmarshal(req.Args, &a) != nil {
		return errBadRequest
	}
	name, err := d.spoolRestore(tunnel.NewReader(ctx, conn), restoreSpoolMax)
	if err != nil {
		return err
	}
	defer os.Remove(name)
	if err := d.restoreFrom(ctx, req.BotID, name, a, func() { finish(nil) }); err != nil {
		c.reportFailure(d, req.BotID, err)
		return err
	}
	return nil
}

// watchPeer returns a ctx that ends, with the reason as its cause, when the panel closes or
// drops conn. A handler that only writes would otherwise notice only when a write fails. The
// watcher reads conn until it closes, which runTunnel guarantees after the handler returns.
func watchPeer(ctx context.Context, conn *websocket.Conn) context.Context {
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		_, err := io.Copy(io.Discard, tunnel.NewReader(context.WithoutCancel(ctx), conn))
		if err == nil {
			err = errPeerClosed
		}
		cancel(err)
	}()
	return ctx
}

// peerCause replaces an error caused by watchPeer's cancellation with the panel's reason.
func peerCause(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

// handleBackupCmd serves backup.delete and backup.confirm.
func (c *Client) handleBackupCmd(ctx context.Context, env protocol.Envelope) (any, error) {
	s := c.Store
	if s == nil {
		return nil, errors.New("agente não configurado")
	}
	switch env.Type {
	case protocol.TypeBackupDelete:
		var req protocol.BackupDeleteReq
		if env.Decode(&req) != nil {
			return nil, errBadRequest
		}
		if req.All {
			return struct{}{}, s.DeleteAll(req.BotID)
		}
		return struct{}{}, s.Delete(req.BotID, req.BackupIDs)
	case protocol.TypeBackupConfirm:
		var req protocol.BackupConfirmReq
		if env.Decode(&req) != nil {
			return nil, errBadRequest
		}
		return struct{}{}, s.Confirm(ctx, req.BotID, req.BackupID, req.Size)
	}
	return nil, errors.New("comando desconhecido")
}

// archiveWriter is the archive tunnel's buffered writer; Archive flushes it at the end and
// beats through it while a database snapshot sends nothing (the panel's stall watchdog).
type archiveWriter struct {
	*bufio.Writer
	beat func() error
}

func (w archiveWriter) Beat() error { return w.beat() }
