package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

// RestoreArgs says how RestoreFrom treats the bot (see protocol.RestoreArgs).
type RestoreArgs = protocol.RestoreArgs

// restoreLimits bound a backup zip: a bot's whole app/ with its data, not an upload.
var restoreLimits = zipx.Limits{MaxFiles: 200_000, MaxTotalBytes: 32 << 30}

var (
	errRestoreSpec = errors.New("Faltam os dados do bot para restaurá-lo nesta máquina.")
	errRestoreDisk = errors.New("Espaço em disco insuficiente para restaurar o backup.")
)

const (
	restoreStagingPrefix = "app.restore-"
	restoreAsidePrefix   = "app.old-"
	restoreManifestName  = ".manifest-restore.json"
)

func (d *Deployer) renameFn() func(oldpath, newpath string) error {
	if d.rename != nil {
		return d.rename
	}
	return os.Rename
}

// RestoreFrom replaces the bot's app/ with the content of a backup zip (an Archive) and
// reinstalls and starts it like a deploy. It holds the bot's lock throughout.
//
// With a.Create the bot must not exist here: it is created from a.Spec and a.Env first
// (user, dirs, env file, unit), as a deploy "create" does. Otherwise the bot must exist and
// a non-nil a.Spec / a.Env replace its unit config / env file.
//
// The zip is validated (zipx.Inspect) and extracted into bots/<id>/app.restore-*; then the
// bot is stopped and app/ is swapped for it with two renames. Until the swap, a failure
// leaves an existing bot exactly as it was (restarted if it was enabled). The manifest comes
// from the zip's .litehost/manifest.json (removed from app/); a zip without one treats every
// file as code. The previous-version point (prev/) belonged to the replaced app and is
// removed.
func (d *Deployer) RestoreFrom(ctx context.Context, botID, zipPath string, a RestoreArgs) error {
	unlock, err := d.begin(botID)
	if err != nil {
		return err
	}
	defer unlock()
	spec, err := d.restoreSpec(botID, a)
	if err != nil {
		return err
	}
	f, err := os.Open(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	l, err := zipx.Inspect(f, fi.Size(), restoreLimits)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.Lay.DataRoot, 0o755); err != nil {
		return err
	}
	if free, err := d.free(d.Lay.DataRoot); err != nil || free < l.TotalBytes+l.TotalBytes/10 {
		return errRestoreDisk
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// abort reports a failure before the swap: an existing bot is left as it was; a bot
	// being created is recorded as a failed install, like a failed deploy "create".
	stopped := false
	abort := func(err error) error {
		if a.Create {
			return d.failInstall(botID, err)
		}
		err = fmt.Errorf("Falha ao restaurar o backup; o bot foi mantido como estava: %w", err)
		if stopped {
			return d.resume(spec, err)
		}
		return err
	}
	if a.Create {
		if err := d.State.Put(spec); err != nil {
			return err
		}
		if err := d.setupBot(spec, a.Env); err != nil {
			return d.failInstall(botID, err)
		}
	} else {
		d.resetInstallLog(botID)
	}
	d.removeRestoreLeftovers(botID)

	botDir := d.Lay.BotDir(botID)
	staging, err := os.MkdirTemp(botDir, restoreStagingPrefix)
	if err != nil {
		return abort(err)
	}
	mtmp := filepath.Join(botDir, restoreManifestName)
	keepStaging := false
	defer func() {
		if !keepStaging {
			_ = os.RemoveAll(staging)
		}
		_ = os.Remove(mtmp)
	}()
	if err := os.Chmod(staging, 0o700); err != nil {
		return abort(err)
	}
	written, err := zipx.ExtractTo(l, staging, nil)
	if err != nil {
		return abort(err)
	}
	m, err := restoredManifest(staging, written)
	if err != nil {
		return abort(err)
	}
	if err := m.Save(mtmp); err != nil {
		return abort(err)
	}
	if err := d.Sys.StopUnit(botID); err != nil {
		return abort(err)
	}
	stopped = true

	ren := d.renameFn()
	app := d.Lay.AppDir(botID)
	aside := filepath.Join(botDir, restoreAsidePrefix+strings.TrimPrefix(filepath.Base(staging), restoreStagingPrefix))
	hasOld := false
	if _, err := os.Lstat(app); err == nil {
		if err := ren(app, aside); err != nil {
			return abort(err)
		}
		hasOld = true
	}
	if err := ren(staging, app); err != nil {
		if hasOld {
			if rerr := ren(aside, app); rerr != nil {
				keepStaging = true
				return d.failInstall(botID, fmt.Errorf("falha ao restaurar o backup e ao recolocar a versão anterior: %v; %v", err, rerr))
			}
		}
		return abort(err)
	}
	keepStaging = true // it is app/ now
	if hasOld {
		if err := os.RemoveAll(aside); err != nil {
			slog.Warn("falha ao apagar a pasta antiga do bot", "bot", botID, "error", err.Error())
		}
	}

	// The swap happened: from here on a failure is a failed install.
	err = func() error {
		if err := os.Rename(mtmp, d.Lay.ManifestPath(botID)); err != nil {
			return err
		}
		if err := os.RemoveAll(d.Lay.PrevDir(botID)); err != nil {
			return err
		}
		if err := os.Remove(d.Lay.PrevManifestPath(botID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if a.Create {
			return nil
		}
		if a.Env != nil {
			if err := d.writeEnv(botID, a.Env); err != nil {
				return err
			}
		}
		if a.Spec != nil {
			if err := d.writeUnit(spec); err != nil {
				return err
			}
			if err := d.State.Put(spec); err != nil {
				return err
			}
			return d.Sys.DaemonReload()
		}
		return nil
	}()
	if err != nil {
		return d.failInstall(botID, err)
	}
	return d.installAndStart(ctx, spec)
}

// restoreSpec validates a's bot data against this machine and returns the spec to use.
func (d *Deployer) restoreSpec(botID string, a RestoreArgs) (protocol.BotSpec, error) {
	if a.Spec != nil && a.Spec.ID != botID {
		return protocol.BotSpec{}, errRestoreSpec
	}
	if a.Env != nil || a.Create {
		if _, err := RenderEnvFile(a.Env); err != nil {
			return protocol.BotSpec{}, err
		}
	}
	if a.Create {
		if a.Spec == nil {
			return protocol.BotSpec{}, errRestoreSpec
		}
		if _, err := RenderUnit(*a.Spec, d.Lay); err != nil {
			return protocol.BotSpec{}, err
		}
		if _, exists := d.State.Get(botID); exists {
			return protocol.BotSpec{}, errExists
		}
		return *a.Spec, nil
	}
	old, ok := d.State.Get(botID)
	if !ok {
		return protocol.BotSpec{}, errNoBot
	}
	if a.Spec == nil {
		return old, nil
	}
	spec := *a.Spec
	spec.Enabled = old.Enabled
	if _, err := RenderUnit(spec, d.Lay); err != nil {
		return protocol.BotSpec{}, err
	}
	return spec, nil
}

// setupBot does a deploy "create"'s steps other than the code: the bot's user, its dirs with
// their modes (R7), env file and unit.
func (d *Deployer) setupBot(spec protocol.BotSpec, env map[string]string) error {
	id := spec.ID
	if err := d.Sys.EnsureUser(id); err != nil {
		return err
	}
	if err := os.MkdirAll(d.Lay.BotDir(id), 0o711); err != nil {
		return err
	}
	for _, p := range []string{d.Lay.AppDir(id), d.Lay.HomeDir(id)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			return err
		}
	}
	if err := d.writeEnv(id, env); err != nil {
		return err
	}
	if err := d.writeUnit(spec); err != nil {
		return err
	}
	return d.Sys.DaemonReload()
}

// removeRestoreLeftovers removes what an interrupted restore left in the bot dir: staging
// dirs always, and the set-aside old app only when app/ itself is in place.
func (d *Deployer) removeRestoreLeftovers(id string) {
	botDir := d.Lay.BotDir(id)
	ents, err := os.ReadDir(botDir)
	if err != nil {
		return
	}
	_, appErr := os.Lstat(d.Lay.AppDir(id))
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, restoreStagingPrefix) || (appErr == nil && strings.HasPrefix(n, restoreAsidePrefix)) {
			_ = os.RemoveAll(filepath.Join(botDir, n))
		}
	}
	_ = os.Remove(filepath.Join(botDir, restoreManifestName))
}

// restoredManifest reads the archive's manifest out of the extracted dir and removes the
// archive's own dir from it. Without one, every extracted file counts as code.
func restoredManifest(dir string, written []string) (Manifest, error) {
	var m Manifest
	var err error
	mp := filepath.Join(dir, filepath.FromSlash(archiveManifest))
	if fi, lerr := os.Lstat(mp); lerr == nil && fi.Mode().IsRegular() {
		m, err = LoadManifest(mp)
	} else {
		var files []string
		for _, p := range written {
			if p != archiveMetaDir && !strings.HasPrefix(p, archiveMetaDir+"/") {
				files = append(files, p)
			}
		}
		m, err = HashFiles(dir, files)
	}
	if err != nil {
		return nil, err
	}
	if err := os.RemoveAll(filepath.Join(dir, archiveMetaDir)); err != nil {
		return nil, err
	}
	return m, nil
}
