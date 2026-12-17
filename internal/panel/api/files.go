package api

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"litehost/internal/panel/hub"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
	"litehost/internal/tunnel"
)

// The file manager (aba Arquivos): every request is forwarded to the bot's agent, which
// resolves the path inside the bot's app/ through os.Root. The panel only relays: listings
// and edits through bot.fs, downloads and uploads streamed through file-get / file-put
// tunnels with a 32 KB buffer, never holding a whole file. File ops wait for nothing but are
// refused (409) while a restore or move is changing the bot's machine (quickLock).

const (
	msgFSConflict   = "O arquivo mudou desde que você abriu. Recarregue antes de salvar."
	msgFSTooBig     = "O conteúdo passa de 1 MB, o limite do editor."
	msgFSNoFile     = `Envie o arquivo no campo "file".`
	msgFSBadName    = "Nome de arquivo inválido."
	msgFSInterrupt  = "O envio foi interrompido."
	msgFSOldAgent   = "O agente da máquina do bot é de uma versão sem o gerenciador de arquivos. Atualize o agente dessa máquina."
	maxFSWriteBody  = 8 << 20 // a JSON body carrying up to 1 MB of escaped text
	maxFSEnvelope   = 3<<20 + 512<<10
	fsCopyBuffer    = 32 << 10
	filePutResultIn = 2 * time.Minute // the agent's fsync + rename after the last byte
)

// fsBot loads the bot and holds it as a quick command (409 while it is relocating).
func (s *server) fsBot(w http.ResponseWriter, r *http.Request) (store.Bot, func(), bool) {
	b, ok := s.loadBot(w, r)
	if !ok {
		return b, nil, false
	}
	return s.quickLock(w, r, b)
}

// fsCall sends a bot.fs command to the bot's machine; on failure it answers and returns false.
func (s *server) fsCall(w http.ResponseWriter, r *http.Request, b store.Bot, req protocol.FSReq, out any) bool {
	req.BotID = b.ID
	err := s.hub.Call(callCtx(r), b.NodeID, protocol.TypeFS, req, out)
	switch {
	case err == nil:
		return true
	case err.Error() == protocol.FSConflict:
		writeError(w, http.StatusConflict, msgFSConflict)
	default:
		fsError(w, r, err)
	}
	return false
}

// fsError is callError plus an agent too old to know bot.fs or the file tunnels.
func fsError(w http.ResponseWriter, r *http.Request, err error) {
	if msg := err.Error(); msg == "comando desconhecido" || msg == "tipo de túnel desconhecido" {
		writeError(w, http.StatusServiceUnavailable, msgFSOldAgent)
		return
	}
	callError(w, r, err)
}

func (s *server) listFiles(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	p := r.URL.Query().Get("path")
	var out protocol.FSListResp
	if !s.fsCall(w, r, b, protocol.FSReq{Op: protocol.FSOpList, Path: p}, &out) {
		return
	}
	if out.Entries == nil {
		out.Entries = []protocol.FSEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "entries": out.Entries, "truncated": out.Truncated})
}

func (s *server) readFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	var out protocol.FSReadResp
	if s.fsCall(w, r, b, protocol.FSReq{Op: protocol.FSOpRead, Path: r.URL.Query().Get("path")}, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *server) writeFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	var body struct {
		Path        string  `json:"path"`
		Content     *string `json:"content"`
		ExpectMtime int64   `json:"expectMtime"`
	}
	if !decodeBodyLimit(w, r, &body, false, maxFSWriteBody) {
		return
	}
	if body.Content == nil {
		writeError(w, http.StatusBadRequest, msgBadRequest)
		return
	}
	req := protocol.FSReq{Op: protocol.FSOpWrite, Path: body.Path, Content: *body.Content, ExpectMtime: body.ExpectMtime}
	if len(req.Content) > protocol.MaxFSRead {
		writeError(w, http.StatusRequestEntityTooLarge, msgFSTooBig)
		return
	}
	// The agent reads at most 4 MB per message: text full of characters JSON escapes could
	// pass that even under 1 MB.
	if enc, err := json.Marshal(req); err != nil || len(enc) > maxFSEnvelope {
		writeError(w, http.StatusRequestEntityTooLarge, msgFSTooBig)
		return
	}
	var out protocol.FSWriteResp
	if s.fsCall(w, r, b, req, &out) {
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *server) mkdirFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	var body struct {
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if s.fsCall(w, r, b, protocol.FSReq{Op: protocol.FSOpMkdir, Path: body.Path}, nil) {
		writeOK(w)
	}
}

func (s *server) renameFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	var body struct {
		Path    string `json:"path"`
		NewPath string `json:"newPath"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if s.fsCall(w, r, b, protocol.FSReq{Op: protocol.FSOpRename, Path: body.Path, NewPath: body.NewPath}, nil) {
		writeOK(w)
	}
}

func (s *server) deleteFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	if s.fsCall(w, r, b, protocol.FSReq{Op: protocol.FSOpDelete, Path: r.URL.Query().Get("path")}, nil) {
		writeOK(w)
	}
}

// tunnelError answers a file tunnel that failed before anything was sent to the browser.
func tunnelError(w http.ResponseWriter, r *http.Request, err error) {
	var re *tunnel.RemoteError
	if errors.As(err, &re) {
		writeError(w, http.StatusBadRequest, re.Reason)
		return
	}
	fsError(w, r, err)
}

// attachment is a Content-Disposition for a download named after the file's base name, with
// control characters, quotes and backslashes replaced (RFC 2231 encoding for non-ASCII).
func attachment(p string) string {
	name := strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c == '"' || c == '\\' || c == '/' || c == utf8.RuneError {
			return '_'
		}
		return c
	}, path.Base(strings.TrimRight(p, "/")))
	if name == "" || name == "." || name == ".." || name == "_" {
		name = "arquivo"
	}
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return `attachment; filename="arquivo"`
}

// downloadFile streams one of the bot's files: the agent sends its size first, so the
// browser gets a Content-Length and a cut transfer can't pass for a whole file.
// With probe=1 it only checks that the download would start (bot, lock, agent, the file
// itself) and answers {} or the JSON error, so the UI can show why before handing the
// browser a plain link.
func (s *server) downloadFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	p := r.URL.Query().Get("path")
	args, _ := json.Marshal(protocol.FileArgs{Path: p})
	c, err := s.hub.OpenTunnel(r.Context(), b.NodeID, protocol.TunnelOpenReq{Kind: protocol.TunnelFileGet, BotID: b.ID, Args: args})
	unlock() // the move/restore guard only covers starting; the stream may outlive it
	if err != nil {
		fsError(w, r, err)
		return
	}
	defer c.CloseNow()
	src := tunnel.NewReader(r.Context(), c)
	var hdr [8]byte
	if _, err := io.ReadFull(src, hdr[:]); err != nil {
		tunnelError(w, r, err)
		return
	}
	size := binary.BigEndian.Uint64(hdr[:])
	if r.URL.Query().Get("probe") != "" {
		writeJSON(w, http.StatusOK, struct{}{}) // the deferred CloseNow stops the agent
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", attachment(p))
	h.Set("Content-Length", strconv.FormatUint(size, 10))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", downloadCSP)
	w.WriteHeader(http.StatusOK)
	buf := make([]byte, fsCopyBuffer)
	n, err := io.CopyBuffer(w, io.LimitReader(src, int64(size)), buf)
	if err == nil && uint64(n) == size {
		_, err = src.Read(buf[:1]) // the agent ends with a normal close
		if errors.Is(err, io.EOF) {
			return
		}
	}
	_ = tunnel.CloseErr(c, "o download foi interrompido")
	panic(http.ErrAbortHandler) // half sent: drop the connection so it can't pass for a whole file
}

func fileTooLargeMsg(max int64) string {
	if max >= 1<<20 {
		return fmt.Sprintf("O arquivo passa de %d MB.", max>>20)
	}
	return fmt.Sprintf("O arquivo passa de %d KB.", (max+1023)>>10)
}

// validUploadName checks the base name the browser gave the file.
func validUploadName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "/\\\x00")
}

// uploadFile is POST /api/bots/{id}/files/upload?path=<dir>: the multipart "file" field is
// streamed to the agent (file-put), which writes it next to its target and renames it into
// place; the response comes only after the agent confirms.
func (s *server) uploadFile(w http.ResponseWriter, r *http.Request) {
	b, unlock, ok := s.fsBot(w, r)
	if !ok {
		return
	}
	defer unlock()
	max := min(s.cfg.MaxUploadBytes, int64(protocol.MaxFilePut))
	tooLarge := fileTooLargeMsg(max)
	limit := max + multipartSlack
	if r.ContentLength > limit {
		writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, msgFSNoFile)
		return
	}
	var mbe *http.MaxBytesError
	for {
		part, err := mr.NextPart()
		switch {
		case err == io.EOF:
			writeError(w, http.StatusBadRequest, msgFSNoFile)
			return
		case errors.As(err, &mbe):
			writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
			return
		case err != nil:
			writeError(w, http.StatusBadRequest, msgBadRequest)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		name := part.FileName()
		if !validUploadName(name) {
			part.Close()
			writeError(w, http.StatusBadRequest, msgFSBadName)
			return
		}
		target := name
		if dir := strings.Trim(r.URL.Query().Get("path"), "/"); dir != "" && dir != "." {
			target = dir + "/" + name
		}
		s.putFile(w, r, b, target, part, max, tooLarge)
		part.Close()
		return
	}
}

// putFile relays src into a file-put tunnel as chunks, then waits for the agent's verdict.
func (s *server) putFile(w http.ResponseWriter, r *http.Request, b store.Bot, target string, src io.Reader, max int64, tooLarge string) {
	ctx := r.Context()
	args, _ := json.Marshal(protocol.FileArgs{Path: target})
	c, err := s.hub.OpenTunnel(ctx, b.NodeID, protocol.TunnelOpenReq{Kind: protocol.TunnelFilePut, BotID: b.ID, Args: args})
	if err != nil {
		fsError(w, r, err)
		return
	}
	defer c.CloseNow()
	// The agent never sends data: its close is the result (or why it stopped reading).
	result := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, tunnel.NewReader(context.WithoutCancel(ctx), c))
		result <- err
	}()
	cw := tunnel.NewChunkWriter(tunnel.NewWriter(ctx, c))
	buf := make([]byte, fsCopyBuffer)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			if total += int64(n); total > max {
				_ = tunnel.CloseErr(c, "o arquivo passou do limite de envio")
				writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
				return
			}
			if _, werr := cw.Write(buf[:n]); werr != nil {
				break // the agent stopped: its reason arrives on result
			}
		}
		if rerr == io.EOF {
			_ = cw.Close() // a failure here also shows on result
			break
		}
		if rerr != nil { // the browser's side
			_ = tunnel.CloseErr(c, "o envio foi interrompido")
			var mbe *http.MaxBytesError
			if errors.As(rerr, &mbe) {
				writeError(w, http.StatusRequestEntityTooLarge, tooLarge)
			} else {
				writeError(w, http.StatusBadRequest, msgFSInterrupt)
			}
			return
		}
	}
	select {
	case err = <-result:
	case <-time.After(filePutResultIn):
		_ = tunnel.CloseErr(c, "tempo esgotado")
		writeError(w, http.StatusServiceUnavailable, hub.ErrTimeout.Error())
		return
	}
	if err != nil {
		tunnelError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": target})
}
