package agent

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// The file manager: list, read, write, mkdir, rename and delete inside a bot's app/, plus the
// file-get / file-put tunnels for downloads and uploads. Every path goes through an os.Root
// on app/, so nothing outside it can be reached, not even through a symlink the bot planted.
// File ops do not take the bot's lock: a daily backup holds it for minutes, and editing a
// config file meanwhile is fine (the archive may then hold either version).

// fsTempPrefix starts the name of the temp file a write or upload fills before renaming it
// into place (same dir, so the rename is atomic).
const fsTempPrefix = ".lh-tmp-"

// fsTempMaxAge: a temp file older than this was left by an agent stopped mid-write.
const fsTempMaxAge = time.Hour

// SweepFileTemps removes the file manager's temp files (fsTempPrefix) last modified before
// now - fsTempMaxAge under every bot's app/, left there by an agent killed or restarted in
// the middle of a write or upload. It works through os.Root: links are never followed.
func (d *Deployer) SweepFileTemps(now time.Time) {
	for _, spec := range d.State.All() {
		root, err := os.OpenRoot(d.Lay.AppDir(spec.ID))
		if err != nil {
			continue
		}
		var gone int
		_ = fs.WalkDir(root.FS(), ".", func(p string, de fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable or vanished: skip it
			}
			if !de.Type().IsRegular() || !strings.HasPrefix(de.Name(), fsTempPrefix) {
				return nil
			}
			fi, err := de.Info()
			if err != nil || now.Sub(fi.ModTime()) < fsTempMaxAge {
				return nil
			}
			if root.Remove(filepath.FromSlash(p)) == nil {
				gone++
			}
			return nil
		})
		root.Close()
		if gone > 0 {
			slog.Info("arquivos temporários antigos removidos", "bot", spec.ID, "files", gone)
		}
	}
}

const (
	maxFSPath      = 4096
	maxFSName      = 255
	maxReadEncoded = 3 << 20 // a read's JSON-escaped content must fit the panel's 4 MB message limit
)

var (
	errBadPath    = errors.New("Caminho inválido.")
	errFSNotFound = errors.New("Arquivo ou pasta não encontrado.")
	errFSExists   = errors.New("Já existe um arquivo ou pasta com esse nome.")
	errFSRoot     = errors.New("A pasta principal do bot não pode ser alterada.")
	errFSIsDir    = errors.New("É uma pasta.")
	errFSNotDir   = errors.New("Não é uma pasta.")
	errFSNotFile  = errors.New("Não é um arquivo comum (pipe, socket ou dispositivo): não pode ser aberto.")
	errFSLink     = errors.New("Este arquivo é um link simbólico; edite o arquivo para onde ele aponta.")
	errFSBinary   = errors.New("Arquivo binário: use Baixar.")
	errFSTooBig   = errors.New("Arquivo grande demais para o editor (máx. 1 MB): use Baixar.")
	errFSNoSpace  = errors.New("Sem espaço em disco na máquina do bot.")
	errFSShrunk   = errors.New("O arquivo mudou durante o download; tente de novo.")
	errFSUnknown  = errors.New("Operação de arquivo desconhecida.")
)

// cleanFSPath validates a path relative to app/ ("/"-separated) and returns it cleaned:
// "." for app/ itself. Absolute paths, ".." components, NUL bytes, backslashes on Windows
// and over-long names are refused (never silently rewritten).
func cleanFSPath(p string) (string, error) {
	if len(p) > maxFSPath || strings.ContainsRune(p, 0) || strings.HasPrefix(p, "/") || filepath.IsAbs(p) ||
		(filepath.Separator == '\\' && strings.ContainsAny(p, `\:`)) {
		return "", errBadPath
	}
	var parts []string
	for _, c := range strings.Split(p, "/") {
		switch {
		case c == "" || c == ".":
		case c == "..":
			return "", errBadPath
		case len(c) > maxFSName:
			return "", errBadPath
		default:
			parts = append(parts, c)
		}
	}
	if len(parts) == 0 {
		return ".", nil
	}
	return strings.Join(parts, "/"), nil
}

// fsErr turns an os.Root error into a pt-BR message without host paths.
func fsErr(err error) error {
	if err == nil {
		return nil
	}
	// Only OS errors are translated; the file manager's own (pt-BR) errors pass through.
	var pe *fs.PathError
	var le *os.LinkError
	var se *os.SyscallError
	var errno syscall.Errno
	if !errors.As(err, &pe) && !errors.As(err, &le) && !errors.As(err, &se) && !errors.As(err, &errno) {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("O envio foi interrompido.")
		}
		return err
	}
	switch {
	case strings.Contains(err.Error(), "escapes from parent"):
		return errBadPath
	case errors.Is(err, fs.ErrNotExist):
		return errFSNotFound
	case errors.Is(err, fs.ErrExist):
		return errFSExists
	case errors.Is(err, syscall.ENOSPC):
		return errFSNoSpace
	case errors.Is(err, fs.ErrPermission):
		return errors.New("Sem permissão para acessar esse caminho.")
	case errors.Is(err, syscall.ENOTDIR):
		return errors.New("Uma parte do caminho não é uma pasta.")
	case errors.Is(err, syscall.EISDIR):
		return errFSIsDir
	case errors.Is(err, syscall.EINVAL):
		return errors.New("Não é possível mover uma pasta para dentro dela mesma.")
	case errors.Is(err, syscall.ENAMETOOLONG):
		return errBadPath
	}
	if pe != nil {
		return fmt.Errorf("Falha ao acessar %q: %v", filepath.ToSlash(pe.Path), pe.Err)
	}
	if le != nil {
		return fmt.Errorf("Falha ao renomear: %v", le.Err)
	}
	return fmt.Errorf("Falha na operação de arquivo: %v", err)
}

// openApp opens the bot's app/ as an os.Root.
func (d *Deployer) openApp(botID string) (*os.Root, error) {
	if !protocol.ValidBotID(botID) {
		return nil, errBadRequest
	}
	if _, ok := d.State.Get(botID); !ok {
		return nil, errNoBot
	}
	root, err := os.OpenRoot(d.Lay.AppDir(botID))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoBot
	}
	return root, err
}

// rp converts a cleaned "/" path to the OS form os.Root takes.
func rp(rel string) string { return filepath.FromSlash(rel) }

// giveToBot makes the open file or dir f owned by the bot's user. It works on the handle,
// never on a path: app/ belongs to the bot, which could swap a name for a hard link to
// another inode between a create and a chown by path.
func (d *Deployer) giveToBot(f *os.File, botID string) error {
	if d.chownFile != nil {
		return d.chownFile(f, botID)
	}
	u, err := user.Lookup(UserName(botID))
	if err != nil {
		return fmt.Errorf("usuário do bot não encontrado: %w", err)
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("usuário do bot inválido: %s:%s", u.Uid, u.Gid)
	}
	return f.Chown(uid, gid)
}

// FS runs one bot.fs command. The reply is a protocol.FSListResp (list), FSReadResp
// (read), FSWriteResp (write) or an empty struct.
func (d *Deployer) FS(ctx context.Context, req protocol.FSReq) (any, error) {
	rel, err := cleanFSPath(req.Path)
	if err != nil {
		return nil, err
	}
	root, err := d.openApp(req.BotID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	switch req.Op {
	case protocol.FSOpList:
		return fsList(root, rel)
	case protocol.FSOpRead:
		return fsRead(root, rel)
	case protocol.FSOpWrite:
		return d.fsWrite(root, req.BotID, rel, req.Content, req.ExpectMtime)
	case protocol.FSOpMkdir:
		return struct{}{}, d.fsMkdir(root, req.BotID, rel)
	case protocol.FSOpRename:
		to, err := cleanFSPath(req.NewPath)
		if err != nil {
			return nil, err
		}
		return struct{}{}, fsRename(root, rel, to)
	case protocol.FSOpDelete:
		return struct{}{}, fsDelete(root, rel)
	}
	return nil, errFSUnknown
}

func cmpEntries(a, b protocol.FSEntry) int {
	if a.Dir != b.Dir {
		if a.Dir {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.Name, b.Name))
}

func fsList(root *os.Root, rel string) (protocol.FSListResp, error) {
	out := protocol.FSListResp{Entries: []protocol.FSEntry{}}
	if fi, err := root.Stat(rp(rel)); err != nil {
		return out, fsErr(err)
	} else if !fi.IsDir() {
		return out, errFSNotDir
	}
	f, err := root.OpenFile(rp(rel), os.O_RDONLY|openDirFlag|openNonblock, 0)
	if err != nil {
		return out, fsErr(err)
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return out, fsErr(err)
	} else if !fi.IsDir() {
		return out, errFSNotDir
	}
	for {
		batch, err := f.ReadDir(256)
		for _, de := range batch {
			if len(out.Entries) == protocol.MaxFSList {
				out.Truncated = true
				break
			}
			if en, ok := fsEntry(root, rel, de); ok {
				out.Entries = append(out.Entries, en)
			}
		}
		if out.Truncated || errors.Is(err, io.EOF) || (err == nil && len(batch) == 0) {
			break
		}
		if err != nil {
			return out, fsErr(err)
		}
	}
	slices.SortFunc(out.Entries, cmpEntries)
	return out, nil
}

func fsEntry(root *os.Root, dir string, de fs.DirEntry) (protocol.FSEntry, bool) {
	fi, err := de.Info()
	if err != nil {
		return protocol.FSEntry{}, false // removed while listing
	}
	en := protocol.FSEntry{Name: de.Name(), Mtime: fi.ModTime().UnixMilli()}
	if fi.Mode()&fs.ModeSymlink != 0 {
		en.Link = true
		fi, err = root.Stat(rp(path.Join(dir, de.Name()))) // only when it resolves inside app/
		if err != nil {
			return en, true
		}
	}
	switch {
	case fi.IsDir():
		en.Dir = true
	case fi.Mode().IsRegular():
		en.Size = fi.Size()
	default:
		en.Other = true // FIFO, socket or device: listed, never opened
	}
	return en, true
}

// openRegular opens rel for reading only if it is a regular file (following links inside
// app/). A FIFO, socket or device is refused before it is opened, and the open itself is
// non-blocking, so a FIFO swapped in meanwhile can't hang the agent: the handle's own type
// is checked again.
func openRegular(root *os.Root, rel string, dirErr error) (*os.File, fs.FileInfo, error) {
	fi, err := root.Stat(rp(rel))
	switch {
	case err != nil:
		return nil, nil, fsErr(err)
	case fi.IsDir():
		return nil, nil, dirErr
	case !fi.Mode().IsRegular():
		return nil, nil, errFSNotFile
	}
	f, err := root.OpenFile(rp(rel), os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, nil, fsErr(err)
	}
	fi, err = f.Stat()
	switch {
	case err != nil:
		f.Close()
		return nil, nil, fsErr(err)
	case fi.IsDir():
		f.Close()
		return nil, nil, dirErr
	case !fi.Mode().IsRegular():
		f.Close()
		return nil, nil, errFSNotFile
	}
	return f, fi, nil
}

func fsRead(root *os.Root, rel string) (protocol.FSReadResp, error) {
	var out protocol.FSReadResp
	f, fi, err := openRegular(root, rel, errFSIsDir)
	if err != nil {
		return out, err
	}
	defer f.Close()
	if fi.Size() > protocol.MaxFSRead {
		return out, errFSTooBig
	}
	b, err := io.ReadAll(io.LimitReader(f, protocol.MaxFSRead+1))
	if err != nil {
		return out, fsErr(err)
	}
	if len(b) > protocol.MaxFSRead {
		return out, errFSTooBig
	}
	if !utf8.Valid(b) || slices.Contains(b, 0) {
		return out, errFSBinary
	}
	if enc, _ := json.Marshal(string(b)); len(enc) > maxReadEncoded {
		return out, errFSTooBig
	}
	return protocol.FSReadResp{Content: string(b), Mtime: fi.ModTime().UnixMilli(), Size: int64(len(b))}, nil
}

// existingFile checks the target of a write or upload: its mode when it is a regular file,
// ok=false when it does not exist.
func existingFile(root *os.Root, rel string) (perm fs.FileMode, mtime int64, ok bool, err error) {
	fi, err := root.Lstat(rp(rel))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return 0o644, 0, false, nil
	case err != nil:
		return 0, 0, false, fsErr(err)
	case fi.Mode()&fs.ModeSymlink != 0:
		return 0, 0, false, errFSLink
	case fi.IsDir():
		return 0, 0, false, errFSIsDir
	case !fi.Mode().IsRegular():
		return 0, 0, false, errFSNotFile
	}
	return fi.Mode().Perm(), fi.ModTime().UnixMilli(), true, nil
}

func (d *Deployer) fsWrite(root *os.Root, botID, rel, content string, expect int64) (protocol.FSWriteResp, error) {
	var out protocol.FSWriteResp
	if rel == "." {
		return out, errFSRoot
	}
	if len(content) > protocol.MaxFSRead {
		return out, errors.New("O conteúdo passa de 1 MB, o limite do editor.")
	}
	perm, mtime, exists, err := existingFile(root, rel)
	switch {
	case err != nil:
		return out, err
	case exists && expect == 0:
		return out, errFSExists
	case exists && mtime != expect, !exists && expect != 0:
		return out, errors.New(protocol.FSConflict)
	}
	err = d.replaceFile(root, botID, rel, perm, func(f *os.File) error {
		_, err := io.WriteString(f, content)
		return err
	})
	if err != nil {
		return out, err
	}
	fi, err := root.Lstat(rp(rel))
	if err != nil {
		return out, fsErr(err)
	}
	out.Mtime = fi.ModTime().UnixMilli()
	return out, nil
}

// replaceFile fills a temp file next to rel, gives it to the bot with perm, and renames it
// over rel: readers see the old file or the new one, never a half-written one. On any
// failure the temp file is removed and rel is left as it was.
func (d *Deployer) replaceFile(root *os.Root, botID, rel string, perm fs.FileMode, fill func(*os.File) error) (err error) {
	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	tmp := path.Join(path.Dir(rel), fsTempPrefix+hex.EncodeToString(rnd[:]))
	f, err := root.OpenFile(rp(tmp), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fsErr(err)
	}
	closed := false
	defer func() {
		if !closed {
			f.Close()
		}
		if err != nil {
			_ = root.Remove(rp(tmp))
		}
	}()
	if err := fill(f); err != nil {
		return fsErr(err)
	}
	// Owner and mode go on the open handle, before the name is ever exposed as the file.
	if err := d.giveToBot(f, botID); err != nil {
		return err
	}
	if err := f.Chmod(perm); err != nil {
		return fsErr(err)
	}
	if err := f.Sync(); err != nil {
		return fsErr(err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return fsErr(err)
	}
	return fsErr(root.Rename(rp(tmp), rp(rel)))
}

func (d *Deployer) fsMkdir(root *os.Root, botID, rel string) error {
	if rel == "." {
		return errFSRoot
	}
	if err := root.Mkdir(rp(rel), 0o755); err != nil {
		return fsErr(err)
	}
	// Owner and mode go through a handle, never the path: the bot could swap the new name
	// for something else at any moment. os.Root resolves links itself (inside app/), so
	// O_NOFOLLOW alone doesn't refuse one: the handle must also be the very directory Lstat
	// saw at that name, which was a real dir (a hard link can't point at one). On any
	// failure the new dir is removed (if it is still empty).
	err := func() error {
		before, err := root.Lstat(rp(rel))
		if err != nil {
			return fsErr(err)
		}
		if !before.IsDir() {
			return errFSNotDir
		}
		f, err := root.OpenFile(rp(rel), os.O_RDONLY|openDirFlag|openNoFollow|openNonblock, 0)
		if err != nil {
			return fsErr(err)
		}
		defer f.Close()
		if fi, err := f.Stat(); err != nil {
			return fsErr(err)
		} else if !fi.IsDir() || !os.SameFile(before, fi) {
			return errors.New("A pasta mudou enquanto era criada; tente de novo.")
		}
		if err := d.giveToBot(f, botID); err != nil {
			return err
		}
		return fsErr(f.Chmod(0o755))
	}()
	if err != nil {
		_ = root.Remove(rp(rel))
	}
	return err
}

func fsRename(root *os.Root, from, to string) error {
	if from == "." || to == "." {
		return errFSRoot
	}
	if _, err := root.Lstat(rp(from)); err != nil {
		return fsErr(err)
	}
	if _, err := root.Lstat(rp(to)); err == nil {
		return errFSExists // rename(2) would silently replace a file
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fsErr(err)
	}
	return fsErr(root.Rename(rp(from), rp(to)))
}

func fsDelete(root *os.Root, rel string) error {
	if rel == "." {
		return errFSRoot
	}
	if _, err := root.Lstat(rp(rel)); err != nil {
		return fsErr(err)
	}
	return fsErr(root.RemoveAll(rp(rel))) // a link is removed, never followed
}

// GetFile writes the file's size (8 bytes, big-endian) and then exactly that many bytes of
// it to w: a log the bot keeps appending to is sent as it was when opened.
func (d *Deployer) GetFile(ctx context.Context, botID, p string, w io.Writer) error {
	rel, err := cleanFSPath(p)
	if err != nil {
		return err
	}
	root, err := d.openApp(botID)
	if err != nil {
		return err
	}
	defer root.Close()
	f, fi, err := openRegular(root, rel, errors.New("Não é possível baixar uma pasta."))
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [8]byte
	binary.BigEndian.PutUint64(hdr[:], uint64(fi.Size()))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := io.CopyN(w, f, fi.Size()); err != nil {
		if errors.Is(err, io.EOF) {
			return errFSShrunk
		}
		return err
	}
	return nil
}

// PutFile writes r (up to the file-put limit) to p through a temp file renamed into place,
// owned by the bot, mode 0644 (or the replaced file's mode). r must end cleanly (io.EOF);
// any other error leaves p as it was.
func (d *Deployer) PutFile(ctx context.Context, botID, p string, r io.Reader) error {
	rel, err := cleanFSPath(p)
	if err != nil {
		return err
	}
	if rel == "." {
		return errFSRoot
	}
	root, err := d.openApp(botID)
	if err != nil {
		return err
	}
	defer root.Close()
	perm, _, _, err := existingFile(root, rel)
	if err != nil {
		return err
	}
	max := d.maxFilePut
	if max <= 0 {
		max = protocol.MaxFilePut
	}
	return d.replaceFile(root, botID, rel, perm, func(f *os.File) error {
		n, err := io.Copy(f, io.LimitReader(r, max+1))
		if err != nil {
			return err
		}
		if n > max {
			return fmt.Errorf("O arquivo passa do limite de envio (%s).", sizeText(max))
		}
		return nil
	})
}

// sizeText is "100 MB" or, below 1 MB, "1000 bytes".
func sizeText(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// ServeFiles wires the file manager into the client: the bot.fs command and the file-get /
// file-put tunnel kinds. Call it before Run.
func (c *Client) ServeFiles(d *Deployer) {
	c.mu.Lock()
	c.files = d
	c.mu.Unlock()
	go d.SweepFileTemps(time.Now())
	c.HandleTunnel(protocol.TunnelFileGet, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.FileArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		ctx = watchPeer(ctx, conn)
		return peerCause(ctx, d.GetFile(ctx, req.BotID, a.Path, tunnel.NewWriter(ctx, conn)))
	})
	c.HandleTunnel(protocol.TunnelFilePut, func(ctx context.Context, req protocol.TunnelOpenReq, conn *websocket.Conn) error {
		var a protocol.FileArgs
		if json.Unmarshal(req.Args, &a) != nil {
			return errBadRequest
		}
		return d.PutFile(ctx, req.BotID, a.Path, tunnel.NewChunkReader(tunnel.NewReader(ctx, conn)))
	})
}

// handleFS serves bot.fs.
func (c *Client) handleFS(ctx context.Context, env protocol.Envelope) (any, error) {
	c.mu.Lock()
	d := c.files
	c.mu.Unlock()
	if d == nil {
		return nil, errors.New("agente não configurado")
	}
	var req protocol.FSReq
	if env.Decode(&req) != nil {
		return nil, errBadRequest
	}
	return d.FS(ctx, req)
}
