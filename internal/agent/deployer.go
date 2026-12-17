package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"litehost/internal/protocol"
	"litehost/internal/zipx"
)

// ErrBusy is returned when another operation is running on the same bot.
var ErrBusy = errors.New("Já existe uma operação em andamento neste bot.")

var errExists = errors.New("Este bot já existe; use a atualização.")

var (
	errNoBot      = errors.New(protocol.MsgBotNotFound)
	errNoPrev     = errors.New("Não há versão anterior para restaurar.")
	errInstFailed = errors.New("A instalação falhou; envie o zip novamente ou restaure a versão anterior.")
)

// Fetcher obtains the uploaded zip for a bot; cleanup is always called.
type Fetcher func(ctx context.Context, botID, versionID string) (zipPath string, cleanup func(), err error)

// Deployer composes the agent building blocks into the bot lifecycle.
type Deployer struct {
	Lay   Layout
	Sys   *System
	State *StateStore
	Fetch Fetcher
	Emit  func(protocol.Envelope) // bot.status and log events; may be nil

	mu         sync.Mutex
	busy       map[string]bool
	installing map[string]bool
	gen        map[string]uint64 // bumped on every status emission; lets PollStatuses spot stale samples

	// emitMu serialises "decide and emit a bot.status": every emitStatus and the status
	// watcher's report hold it, so a watcher sample can never overtake an operation's own
	// status. Lock order: emitMu, then mu (never the reverse); mu is never held while emitting.
	emitMu sync.Mutex

	backup func(appDir, prevDir string) error        // test hook; defaults to Backup
	chmod  func(path string, mode os.FileMode) error // test hook; defaults to os.Chmod
	// freeBytes reports the free bytes of the filesystem holding a path (test hook;
	// defaults to statfs on Linux, unlimited elsewhere).
	freeBytes func(path string) (uint64, error)
	// rename is a test hook for RestoreFrom's swap: when set, the swap uses the two-rename
	// fallback through it instead of the atomic exchange.
	rename       func(oldpath, newpath string) error
	archiveVisit func(rel string) // test hook: called before Archive handles each walked path
	// archiveSnapshot is a test hook called right before a SQLite snapshot starts (keepalives
	// already running); the func it returns is called right after.
	archiveSnapshot func(rel string) (after func())
	beatEvery       time.Duration // test hook: Archive's keepalive interval (0 = 20 s)
	// chownFile gives a file or dir the file manager created, by its open handle, to the
	// bot's user (test hook; defaults to f.Chown with the uid/gid of lh-<id>).
	chownFile  func(f *os.File, botID string) error
	maxFilePut int64 // test hook: file-put limit (0 = protocol.MaxFilePut)
}

// initLocked creates the maps; called with d.mu held.
func (d *Deployer) initLocked() {
	if d.busy == nil {
		d.busy, d.installing, d.gen = map[string]bool{}, map[string]bool{}, map[string]uint64{}
	}
}

func (d *Deployer) lock(id string) (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.initLocked()
	if d.busy[id] {
		return nil, ErrBusy
	}
	d.busy[id] = true
	return func() {
		d.mu.Lock()
		delete(d.busy, id)
		delete(d.installing, id)
		d.mu.Unlock()
	}, nil
}

func (d *Deployer) setInstalling(id string, v bool) {
	d.mu.Lock()
	d.initLocked()
	d.installing[id] = v
	d.mu.Unlock()
}

func (d *Deployer) emit(typ string, payload any) {
	if d.Emit == nil {
		return
	}
	if e, err := protocol.NewEnvelope("", typ, payload); err == nil {
		d.Emit(e)
	}
}

func (d *Deployer) emitStatus(id string, st protocol.BotStatus) {
	d.emitMu.Lock()
	defer d.emitMu.Unlock()
	d.mu.Lock()
	d.initLocked()
	d.gen[id]++
	d.mu.Unlock()
	d.emit(protocol.TypeBotStatus, protocol.BotState{ID: id, Status: st})
}

func (d *Deployer) emitCurrent(id string) { d.emitStatus(id, d.Status(id)) }

// ownStatus is the status the deployer itself decides (installing, install_failed), or ""
// when the unit's state decides.
func (d *Deployer) ownStatus(id string) protocol.BotStatus {
	d.mu.Lock()
	inst := d.installing[id]
	d.mu.Unlock()
	if inst {
		return protocol.StatusInstalling
	}
	if d.State.InstallFailed(id) {
		return protocol.StatusInstallFailed
	}
	return ""
}

// Status is the last known status of a bot.
func (d *Deployer) Status(id string) protocol.BotStatus {
	if !protocol.ValidBotID(id) {
		return protocol.StatusMissing
	}
	if _, ok := d.State.Get(id); !ok {
		return protocol.StatusMissing
	}
	if st := d.ownStatus(id); st != "" {
		return st
	}
	st, err := d.Sys.UnitStatus(id)
	if err != nil {
		return protocol.StatusStopped
	}
	return st
}

// States reports the status of every known bot (the hello snapshot). The units are read
// with one systemctl call; a bot the batch did not answer for falls back to Status.
func (d *Deployer) States(ctx context.Context) []protocol.BotState {
	specs := d.State.All()
	ids := make([]string, 0, len(specs))
	for _, s := range specs {
		ids = append(ids, s.ID)
	}
	units, err := d.Sys.UnitStatuses(ids)
	out := make([]protocol.BotState, 0, len(specs))
	for _, id := range ids {
		st := d.ownStatus(id)
		if st == "" {
			if u, ok := units[id]; ok && err == nil {
				st = u
			} else {
				st = d.Status(id)
			}
		}
		out = append(out, protocol.BotState{ID: id, Status: st})
	}
	return out
}

// PollStatuses samples every known bot with one systemctl call and passes the samples that
// are still current to report (R29). The deployer's own state wins over the unit's:
// install_failed bots are reported as such, and bots busy with an operation (installing,
// stopping, …) are skipped because the operation reports its own status. A bot whose status
// was emitted while sampling is skipped too. report runs with emitMu held, so no operation
// can emit between the staleness check and report; it must not call back into the Deployer.
func (d *Deployer) PollStatuses(report func([]protocol.BotState)) error {
	specs := d.State.All()
	if len(specs) == 0 {
		return nil
	}
	gens := make(map[string]uint64, len(specs))
	d.mu.Lock()
	d.initLocked()
	for _, s := range specs {
		if !d.busy[s.ID] {
			gens[s.ID] = d.gen[s.ID]
		}
	}
	d.mu.Unlock()
	var query []string
	for _, s := range specs {
		if _, ok := gens[s.ID]; ok && !d.State.InstallFailed(s.ID) {
			query = append(query, s.ID)
		}
	}
	units, err := d.Sys.UnitStatuses(query)
	if err != nil {
		return err
	}
	d.emitMu.Lock()
	defer d.emitMu.Unlock()
	var out []protocol.BotState
	for _, s := range specs {
		g, ok := gens[s.ID]
		if !ok {
			continue
		}
		d.mu.Lock()
		stale := d.busy[s.ID] || d.gen[s.ID] != g
		d.mu.Unlock()
		if _, known := d.State.Get(s.ID); stale || !known {
			continue
		}
		st, ok := units[s.ID]
		if d.State.InstallFailed(s.ID) {
			st, ok = protocol.StatusInstallFailed, true
		}
		if ok {
			out = append(out, protocol.BotState{ID: s.ID, Status: st})
		}
	}
	if len(out) > 0 {
		report(out)
	}
	return nil
}

// begin validates the id and takes the per-bot lock.
func (d *Deployer) begin(id string) (func(), error) {
	if !protocol.ValidBotID(id) {
		return nil, fmt.Errorf("id de bot inválido: %q", id)
	}
	return d.lock(id)
}

func (d *Deployer) writeUnit(spec protocol.BotSpec) error {
	unit, err := RenderUnit(spec, d.Lay)
	if err != nil {
		return err
	}
	return writeAtomic(d.Lay.UnitPath(spec.ID), []byte(unit), 0o644, 0o755)
}

func (d *Deployer) writeEnv(id string, env map[string]string) error {
	txt, err := RenderEnvFile(env)
	if err != nil {
		return err
	}
	return writeAtomic(d.Lay.EnvPath(id), []byte(txt), 0o600, 0o700)
}

// openZip fetches and inspects the uploaded zip. The returned cleanup must be called.
func (d *Deployer) openZip(ctx context.Context, id, versionID string) (*zipx.Listing, func(), error) {
	if d.Fetch == nil {
		return nil, nil, errors.New("envio de zip não configurado")
	}
	p, cleanup, err := d.Fetch(ctx, id, versionID)
	if err != nil {
		return nil, nil, fmt.Errorf("falha ao obter o zip: %w", err)
	}
	done := func() {
		if cleanup != nil {
			cleanup()
		}
	}
	f, err := os.Open(p)
	if err != nil {
		done()
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		done()
		return nil, nil, err
	}
	l, err := zipx.Inspect(f, fi.Size(), zipx.DefaultLimits)
	if err != nil {
		f.Close()
		done()
		return nil, nil, err
	}
	return l, func() { f.Close(); done() }, nil
}

// PrepareDeploy performs every synchronous check (id, mode, env/unit rendering,
// existing-bot check, per-bot lock) and returns an error without side effects.
// On success the returned run does the work (fetch, extract, install, start) and
// releases the lock; it must be called exactly once.
func (d *Deployer) PrepareDeploy(req protocol.DeployReq) (func(ctx context.Context) error, error) {
	id := req.Spec.ID
	if req.Mode != "create" && req.Mode != "update" {
		if !protocol.ValidBotID(id) {
			return nil, fmt.Errorf("id de bot inválido: %q", id)
		}
		return nil, fmt.Errorf("modo de envio inválido: %q", req.Mode)
	}
	unlock, err := d.begin(id)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (func(context.Context) error, error) {
		unlock()
		return nil, err
	}
	spec := req.Spec
	if _, err := RenderUnit(spec, d.Lay); err != nil {
		return fail(err)
	}
	if req.Mode == "create" {
		if _, err := RenderEnvFile(req.Env); err != nil {
			return fail(err)
		}
		if _, exists := d.State.Get(id); exists {
			return fail(errExists)
		}
	} else {
		if _, ok := d.State.Get(id); !ok {
			return fail(errNoBot)
		}
		if req.Env != nil {
			if _, err := RenderEnvFile(req.Env); err != nil {
				return fail(err)
			}
		}
	}
	return func(ctx context.Context) error {
		defer unlock()
		if req.Mode == "create" {
			return d.create(ctx, req)
		}
		return d.update(ctx, req)
	}, nil
}

// Deploy creates or updates a bot. It is synchronous.
func (d *Deployer) Deploy(ctx context.Context, req protocol.DeployReq) error {
	run, err := d.PrepareDeploy(req)
	if err != nil {
		return err
	}
	return run(ctx)
}

// failInstall records and announces a failed install/deploy step.
func (d *Deployer) failInstall(id string, err error) error {
	d.setInstalling(id, false)
	_ = d.State.SetInstallFailed(id, true)
	d.emitStatus(id, protocol.StatusInstallFailed)
	return err
}

func (d *Deployer) create(ctx context.Context, req protocol.DeployReq) error {
	spec, id := req.Spec, req.Spec.ID
	// Validate everything renderable before touching the disk.
	if _, err := RenderUnit(spec, d.Lay); err != nil {
		return err
	}
	if _, err := RenderEnvFile(req.Env); err != nil {
		return err
	}
	if _, exists := d.State.Get(id); exists {
		return errExists
	}
	l, closeZip, err := d.openZip(ctx, id, req.VersionID)
	if err != nil {
		return err
	}
	defer closeZip()
	if err := d.State.Put(spec); err != nil {
		return err
	}
	err = func() error {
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
		written, err := zipx.ExtractTo(l, d.Lay.AppDir(id), nil)
		if err != nil {
			return err
		}
		m, err := d.hashWritten(id, written)
		if err != nil {
			return err
		}
		if err := m.Save(d.Lay.ManifestPath(id)); err != nil {
			return err
		}
		if err := d.writeEnv(id, req.Env); err != nil {
			return err
		}
		if err := d.writeUnit(spec); err != nil {
			return err
		}
		return d.Sys.DaemonReload()
	}()
	if err != nil {
		return d.failInstall(id, err)
	}
	return d.installAndStart(ctx, spec)
}

func (d *Deployer) update(ctx context.Context, req protocol.DeployReq) error {
	spec, id := req.Spec, req.Spec.ID
	old, ok := d.State.Get(id)
	if !ok {
		return errNoBot
	}
	d.resetInstallLog(id)
	spec.Enabled = old.Enabled
	if _, err := RenderUnit(spec, d.Lay); err != nil {
		return err
	}
	if req.Env != nil {
		if _, err := RenderEnvFile(req.Env); err != nil {
			return err
		}
	}
	l, closeZip, err := d.openZip(ctx, id, req.VersionID)
	if err != nil {
		return err
	}
	defer closeZip()
	if err := d.Sys.StopUnit(id); err != nil {
		return err
	}
	app := d.Lay.AppDir(id)
	// Phase 1: nothing in app/ changes; a failure resumes the bot as it was.
	oldM, current, err := d.prepareUpdate(id, app)
	if err != nil {
		return d.resume(old, fmt.Errorf("Falha ao preparar a atualização; o bot foi mantido na versão atual: %w", err))
	}
	// Phase 2: app/ is being modified.
	err = func() error {
		if req.ReplaceAll {
			root, err := os.OpenRoot(app)
			if err != nil {
				return err
			}
			err = clearDir(root, ".")
			root.Close()
			if err != nil {
				return err
			}
			oldM = Manifest{}
		}
		plan := PlanUpdate(current, oldM, l.Paths(), req.Overwrite, req.ReplaceAll)
		keep := map[string]bool{}
		for _, p := range plan.Write {
			keep[p] = true
		}
		written, err := zipx.ExtractTo(l, app, func(p string) bool { return keep[p] })
		if err != nil {
			return err
		}
		wm, err := d.hashWritten(id, written)
		if err != nil {
			return err
		}
		if err := NextManifest(oldM, current, wm).Save(d.Lay.ManifestPath(id)); err != nil {
			return err
		}
		if req.Env != nil {
			if err := d.writeEnv(id, req.Env); err != nil {
				return err
			}
		}
		if err := d.writeUnit(spec); err != nil {
			return err
		}
		if err := d.State.Put(spec); err != nil {
			return err
		}
		return d.Sys.DaemonReload()
	}()
	if err != nil {
		return d.failInstall(id, err)
	}
	return d.installAndStart(ctx, spec)
}

// prepareUpdate reads the current state and takes the backup. The rollback
// point (prev/ + prev-manifest.json) is replaced only if both are ready.
func (d *Deployer) prepareUpdate(id, app string) (oldM, current Manifest, err error) {
	if oldM, err = LoadManifest(d.Lay.ManifestPath(id)); err != nil {
		return nil, nil, err
	}
	if current, err = HashTree(app); err != nil {
		return nil, nil, err
	}
	staging := d.Lay.PrevManifestPath(id) + ".next"
	// Only entries still present and unchanged are code that prev/ holds.
	if err = NextManifest(oldM, current, nil).Save(staging); err != nil {
		return nil, nil, err
	}
	defer os.Remove(staging)
	backup := d.backup
	if backup == nil {
		backup = Backup
	}
	if err = backup(app, d.Lay.PrevDir(id)); err != nil {
		return nil, nil, err
	}
	if err = os.Rename(staging, d.Lay.PrevManifestPath(id)); err != nil {
		return nil, nil, err
	}
	return oldM, current, nil
}

// resume restarts a bot that was stopped for an operation that failed before
// app/ changed; it does not mark the install as failed.
func (d *Deployer) resume(spec protocol.BotSpec, cause error) error {
	if spec.Enabled {
		if err := d.Sys.StartUnit(spec.ID); err != nil {
			cause = fmt.Errorf("%w (e não foi possível religar o bot: %v)", cause, err)
		}
	}
	d.emitCurrent(spec.ID)
	return cause
}

// hashWritten hashes only the files an extraction wrote, without reading the rest of the
// tree: the data an update kept (SQLite files, caches) was already hashed by prepareUpdate.
func (d *Deployer) hashWritten(id string, written []string) (Manifest, error) {
	return HashFiles(d.Lay.AppDir(id), written)
}

// setMode chmods path (through the test hook when set).
func (d *Deployer) setMode(path string, mode os.FileMode) error {
	if d.chmod != nil {
		return d.chmod(path, mode)
	}
	return os.Chmod(path, mode)
}

// lockDown gives a bot's tree its modes (M3): the bot dir only traversable (0711), app/ and
// home/ private to the bot's user (0700, after the chown), so no other bot or local user can
// read its code, data or tokens. Root and the bot's user can still traverse to app/ and home/,
// which is all the bot unit and the install unit need. Every path is a direct child of the
// root-owned bot dir, which the bot cannot write, so none of them can be a planted link (R6).
func (d *Deployer) lockDown(id string) error {
	if err := d.setMode(d.Lay.BotDir(id), 0o711); err != nil {
		return err
	}
	for _, p := range []string{d.Lay.AppDir(id), d.Lay.HomeDir(id)} {
		if err := d.setMode(p, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// installAndStart is the shared tail: chown, install deps, start if enabled.
func (d *Deployer) installAndStart(ctx context.Context, spec protocol.BotSpec) error {
	id := spec.ID
	d.setInstalling(id, true)
	// Persisted until the install succeeds (M2): if the agent dies mid-install, the restarted
	// agent reports install_failed instead of a stopped bot that "Ligar" would start half-installed.
	if err := d.State.SetInstallFailed(id, true); err != nil {
		return d.failInstall(id, err)
	}
	d.emitStatus(id, protocol.StatusInstalling)
	err := func() error {
		if err := d.Sys.Chown(id, d.Lay.AppDir(id)); err != nil {
			return err
		}
		if err := d.Sys.Chown(id, d.Lay.HomeDir(id)); err != nil {
			return err
		}
		if err := d.lockDown(id); err != nil {
			return err
		}
		argv, err := InstallArgv(spec, d.Lay)
		if err != nil {
			return err
		}
		logf, err := os.OpenFile(d.Lay.InstallLogPath(id), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		defer logf.Close()
		if err := d.setMode(d.Lay.InstallLogPath(id), 0o600); err != nil { // an older log may be 0644
			return err
		}
		err = d.Sys.R.Stream(ctx, func(line string) {
			fmt.Fprintln(logf, line)
			d.emit(protocol.TypeLog, protocol.LogLine{BotID: id, Source: "install", Line: line, Time: time.Now().UnixMilli()})
		}, argv[0], argv[1:]...)
		if err != nil {
			return fmt.Errorf("falha ao instalar as dependências: %w", err)
		}
		return nil
	}()
	if err != nil {
		return d.failInstall(id, err)
	}
	d.setInstalling(id, false)
	if err := d.State.SetInstallFailed(id, false); err != nil {
		return err
	}
	if spec.Enabled {
		if err := d.Sys.StartUnit(id); err != nil {
			d.emitCurrent(id)
			return err
		}
	}
	d.emitCurrent(id)
	return nil
}

const (
	previewListMax   = 1000
	previewListBytes = 256 << 10
)

// capList keeps at most previewListMax entries and previewListBytes bytes of l (M4).
func capList(l []string) []string {
	size := 0
	for i, s := range l {
		size += len(s)
		if i == previewListMax || size > previewListBytes {
			return l[:i]
		}
	}
	return l
}

// PreviewUpdate tells which files the bot changed and which would conflict.
func (d *Deployer) PreviewUpdate(ctx context.Context, botID string, zipFiles []string) (protocol.PreviewUpdateResp, error) {
	if !protocol.ValidBotID(botID) {
		return protocol.PreviewUpdateResp{}, fmt.Errorf("id de bot inválido: %q", botID)
	}
	if _, ok := d.State.Get(botID); !ok {
		return protocol.PreviewUpdateResp{}, errNoBot
	}
	current, err := HashTree(d.Lay.AppDir(botID))
	if err != nil {
		return protocol.PreviewUpdateResp{}, err
	}
	old, err := LoadManifest(d.Lay.ManifestPath(botID))
	if err != nil {
		return protocol.PreviewUpdateResp{}, err
	}
	plan := PlanUpdate(current, old, zipFiles, nil, false)
	return protocol.PreviewUpdateResp{
		DataFiles: capList(plan.DataFiles), DataFileCount: len(plan.DataFiles),
		Conflicts: capList(plan.Conflicts), ConflictCount: len(plan.Conflicts),
	}, nil
}

// PrepareRestore does Restore's synchronous checks (id, per-bot lock, bot exists, prev/ and
// prev-manifest.json present) and returns an error without side effects (R30). On success
// the returned run stops the bot, puts the previous code back, reinstalls and releases the
// lock; it must be called exactly once.
func (d *Deployer) PrepareRestore(id string) (func(context.Context) error, error) {
	unlock, err := d.begin(id)
	if err != nil {
		return nil, err
	}
	spec, ok := d.State.Get(id)
	if !ok {
		unlock()
		return nil, errNoBot
	}
	if fi, err := os.Lstat(d.Lay.PrevDir(id)); err != nil || !fi.IsDir() {
		unlock()
		return nil, errNoPrev
	}
	if fi, err := os.Lstat(d.Lay.PrevManifestPath(id)); err != nil || !fi.Mode().IsRegular() {
		unlock()
		return nil, errNoPrev
	}
	return func(ctx context.Context) error {
		defer unlock()
		return d.restore(ctx, spec)
	}, nil
}

// Restore puts the previous version back and reinstalls dependencies. It is synchronous.
func (d *Deployer) Restore(ctx context.Context, id string) error {
	run, err := d.PrepareRestore(id)
	if err != nil {
		return err
	}
	return run(ctx)
}

func (d *Deployer) restore(ctx context.Context, spec protocol.BotSpec) error {
	id := spec.ID
	d.resetInstallLog(id)
	if err := d.Sys.StopUnit(id); err != nil {
		return err
	}
	prevM, err := LoadManifest(d.Lay.PrevManifestPath(id))
	if err != nil {
		return d.resume(spec, fmt.Errorf("Falha ao ler a versão anterior: %w", err))
	}
	curM, err := LoadManifest(d.Lay.ManifestPath(id))
	if err != nil {
		return d.resume(spec, fmt.Errorf("Falha ao ler o manifesto atual: %w", err))
	}
	if err := RestoreCode(d.Lay.PrevDir(id), d.Lay.AppDir(id), prevM, curM); err != nil {
		if errors.Is(err, ErrRestorePreflight) {
			return d.resume(spec, fmt.Errorf("Falha ao restaurar; nada foi alterado: %w", err))
		}
		return d.failInstall(id, err)
	}
	if err := prevM.Save(d.Lay.ManifestPath(id)); err != nil {
		return d.failInstall(id, err)
	}
	return d.installAndStart(ctx, spec)
}

// resetInstallLog removes the previous operation's install.log, so a failure that happens
// before the dependency install is not mixed with old lines. Removing never follows links.
func (d *Deployer) resetInstallLog(id string) {
	if err := os.Remove(d.Lay.InstallLogPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("falha ao limpar install.log", "bot", id, "error", err.Error())
	}
}

// AppendInstallLog appends line to the bot's install.log (M8), so the error that ended an
// operation is part of the replay after a panel restart. It does nothing when the bot dir
// does not exist and never writes through a link (R6).
func (d *Deployer) AppendInstallLog(id, line string) {
	if !protocol.ValidBotID(id) {
		return
	}
	if fi, err := os.Lstat(d.Lay.BotDir(id)); err != nil || !fi.IsDir() {
		return
	}
	p := d.Lay.InstallLogPath(id)
	if fi, err := os.Lstat(p); err == nil && !fi.Mode().IsRegular() {
		return
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		slog.Warn("falha ao escrever no install.log", "bot", id, "error", err.Error())
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

// Start enables and starts a bot.
func (d *Deployer) Start(ctx context.Context, id string) error {
	return d.power(id, true, false)
}

// Stop disables and stops a bot.
func (d *Deployer) Stop(ctx context.Context, id string) error {
	return d.power(id, false, false)
}

// Restart restarts a bot (starting it if it was stopped).
func (d *Deployer) Restart(ctx context.Context, id string) error {
	return d.power(id, true, true)
}

func (d *Deployer) power(id string, on, restart bool) error {
	unlock, err := d.begin(id)
	if err != nil {
		return err
	}
	defer unlock()
	spec, ok := d.State.Get(id)
	if !ok {
		return errNoBot
	}
	if on && d.State.InstallFailed(id) {
		return errInstFailed
	}
	wasEnabled := spec.Enabled
	spec.Enabled = on
	if err := d.State.Put(spec); err != nil {
		return err
	}
	switch {
	case !on:
		err = d.Sys.StopUnit(id)
	case restart && wasEnabled:
		err = d.Sys.RestartUnit(id)
	default:
		err = d.Sys.StartUnit(id)
	}
	d.emitCurrent(id)
	return err
}

// SetEnv rewrites the env file and restarts the bot if it is running.
func (d *Deployer) SetEnv(ctx context.Context, id string, env map[string]string) error {
	unlock, err := d.begin(id)
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok := d.State.Get(id); !ok {
		return errNoBot
	}
	if err := d.writeEnv(id, env); err != nil {
		return err
	}
	return d.restartIfRunning(id)
}

// WriteEnv rewrites the env file only: the bot gets it at its next start (the panel offers
// the restart, e.g. after a bot site's PORT changed).
func (d *Deployer) WriteEnv(ctx context.Context, id string, env map[string]string) error {
	unlock, err := d.begin(id)
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok := d.State.Get(id); !ok {
		return errNoBot
	}
	return d.writeEnv(id, env)
}

// SetConfig rewrites the unit and restarts the bot if it is running.
func (d *Deployer) SetConfig(ctx context.Context, spec protocol.BotSpec) error {
	unlock, err := d.begin(spec.ID)
	if err != nil {
		return err
	}
	defer unlock()
	old, ok := d.State.Get(spec.ID)
	if !ok {
		return errNoBot
	}
	spec.Enabled = old.Enabled
	if err := d.writeUnit(spec); err != nil { // renders (validates) first
		return err
	}
	if err := d.Sys.DaemonReload(); err != nil {
		return err
	}
	if err := d.State.Put(spec); err != nil {
		return err
	}
	return d.restartIfRunning(spec.ID)
}

func (d *Deployer) restartIfRunning(id string) error {
	st, err := d.Sys.UnitStatus(id)
	if err != nil || (st != protocol.StatusRunning && st != protocol.StatusRestarting) {
		return nil
	}
	return d.Sys.RestartUnit(id)
}

// Delete removes a bot completely; best-effort, returns the first error. It is idempotent
// (R17): a missing unit, user, env file or bot dir counts as already removed, so a retry
// after a partial or timed-out delete, or a delete of a bot whose install never got far,
// succeeds.
func (d *Deployer) Delete(ctx context.Context, id string) error {
	unlock, err := d.begin(id)
	if err != nil {
		return err
	}
	defer unlock()
	var first error
	note := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	note(d.Sys.StopUnit(id))
	if err := os.Remove(d.Lay.UnitPath(id)); err != nil && !os.IsNotExist(err) {
		note(err)
	}
	note(d.Sys.DaemonReload())
	if err := os.Remove(d.Lay.EnvPath(id)); err != nil && !os.IsNotExist(err) {
		note(err)
	}
	note(os.RemoveAll(d.Lay.BotDir(id)))
	note(d.Sys.DeleteUser(id))
	note(d.State.Delete(id))
	return first
}
