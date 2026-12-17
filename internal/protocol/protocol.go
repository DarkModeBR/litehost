package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"regexp"
)

// Envelope is the single frame exchanged over the WebSocket.
type Envelope struct {
	ID      string          `json:"id,omitempty"` // set on requests; echoed on reply
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"` // only on TypeReply
}

// NewEnvelope builds an envelope, marshalling payload (nil payload is omitted).
func NewEnvelope(id, typ string, payload any) (Envelope, error) {
	e := Envelope{ID: id, Type: typ}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return Envelope{}, err
		}
		e.Payload = raw
	}
	return e, nil
}

// Decode unmarshals the payload into v.
func (e Envelope) Decode(v any) error {
	if len(e.Payload) == 0 {
		return json.Unmarshal([]byte("{}"), v)
	}
	return json.Unmarshal(e.Payload, v)
}

// panel → agent requests
const (
	TypeDeploy         = "bot.deploy"
	TypePreviewUpdate  = "bot.previewUpdate"
	TypeStart          = "bot.start"
	TypeStop           = "bot.stop"
	TypeRestart        = "bot.restart"
	TypeDelete         = "bot.delete"
	TypeRestore        = "bot.restore"
	TypeSetEnv         = "bot.setEnv"
	TypeSetConfig      = "bot.setConfig"
	TypeLogsSub        = "logs.subscribe"
	TypeLogsUnsub      = "logs.unsubscribe"
	TypeMetricsSub     = "metrics.subscribe"
	TypeMetricsUnsub   = "metrics.unsubscribe"
	TypeTunnelOpen     = "tunnel.open"
	TypeBackupDelete   = "backup.delete"
	TypeBackupConfirm  = "backup.confirm"
	TypeRestoreConfirm = "restore.confirm"
	TypeFS             = "bot.fs"
	// TypePanelBackupConfirm is the commit point of a panel-put tunnel (PanelBackupConfirmReq).
	TypePanelBackupConfirm = "panel.backup.confirm"
)

// agent → panel
const (
	TypeHello     = "hello"
	TypeReply     = "reply"
	TypeBotStatus = "bot.status"
	TypeLog       = "log"
	TypeMetrics   = "metrics"
)

// IsAgentCommand reports whether typ is in the closed panel→agent command set.
func IsAgentCommand(typ string) bool {
	switch typ {
	case TypeDeploy, TypePreviewUpdate, TypeStart, TypeStop, TypeRestart, TypeDelete,
		TypeRestore, TypeSetEnv, TypeSetConfig, TypeLogsSub, TypeLogsUnsub,
		TypeMetricsSub, TypeMetricsUnsub, TypeTunnelOpen, TypeBackupDelete, TypeBackupConfirm, TypeRestoreConfirm, TypeFS,
		TypePanelBackupConfirm:
		return true
	}
	return false
}

type Language string

const (
	LangNode   Language = "node"
	LangPython Language = "python"
)

type BotStatus string

const (
	StatusRunning       BotStatus = "running"
	StatusRestarting    BotStatus = "restarting"
	StatusStopped       BotStatus = "stopped"
	StatusFailed        BotStatus = "failed"
	StatusInstalling    BotStatus = "installing"
	StatusInstallFailed BotStatus = "install_failed"
	StatusMissing       BotStatus = "missing"
	StatusOffline       BotStatus = "offline" // panel-only, never stored
)

type BotSpec struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Language Language `json:"language"`
	Entry    string   `json:"entry"`
	MemoryMB int      `json:"memoryMb"`
	Enabled  bool     `json:"enabled"`
}

type BotState struct {
	ID     string    `json:"id"`
	Status BotStatus `json:"status"`
}

type Hello struct {
	AgentVersion string     `json:"agentVersion"`
	Hostname     string     `json:"hostname"`
	TotalMB      int        `json:"totalMb"`
	SwapMB       int        `json:"swapMb"`
	CPUs         int        `json:"cpus"`
	Bots         []BotState `json:"bots"`
	// Caps are the features the agent supports (Cap*). An agent from before v0.3 sends none.
	Caps []string `json:"caps,omitempty"`
}

// Agent capabilities announced in the hello.
const (
	// CapVersions: bot.deploy and bot.previewUpdate honour VersionID (the agent fetches
	// /api/agent/download/{botId}?version=…). An agent without it silently uses the current zip.
	CapVersions = "versions"
	// CapBackups: the v0.3 tunnels and commands (archive, restore, store-put, store-get,
	// backup.*, restore.confirm, bot.fs, file tunnels, panel-put, tcp).
	CapBackups = "backups"
)

// AgentCaps is what this build of the agent supports.
func AgentCaps() []string { return []string{CapVersions, CapBackups} }

// MsgOldAgent answers a request a machine's agent is too old to carry out.
const MsgOldAgent = "Atualize o agente desta máquina para usar esta função."

// IsUnknownCommand reports whether msg is how an older agent answers a command or tunnel kind
// it does not know.
func IsUnknownCommand(msg string) bool {
	return msg == "comando desconhecido" || msg == "tipo de túnel desconhecido"
}

type DeployReq struct {
	Spec       BotSpec           `json:"spec"`
	Env        map[string]string `json:"env,omitempty"`
	Mode       string            `json:"mode"` // "create" | "update"
	Overwrite  []string          `json:"overwrite,omitempty"`
	ReplaceAll bool              `json:"replaceAll,omitempty"`
	VersionID  string            `json:"versionId,omitempty"` // zip version to fetch; empty = the current one
}

// Tunnel kinds: what the agent does with a tunnel the panel opens.
const (
	TunnelTCP      = "tcp"       // proxy to 127.0.0.1:<bot port>
	TunnelArchive  = "archive"   // send the bot's backup zip
	TunnelRestore  = "restore"   // receive a backup zip and restore it
	TunnelStorePut = "store-put" // store a backup file
	TunnelStoreGet = "store-get" // send a stored backup file
	TunnelFileGet  = "file-get"  // send one of the bot's files
	TunnelFilePut  = "file-put"  // receive one of the bot's files
	TunnelPanelPut = "panel-put" // store a backup of the panel
)

// TunnelOpenReq asks the agent to dial GET /api/agent/tunnel/{TunnelID} and serve Kind on it.
type TunnelOpenReq struct {
	TunnelID string          `json:"tunnelId"`
	Kind     string          `json:"kind"`
	BotID    string          `json:"botId,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
}

// RestoreArgs are the args of a TunnelRestore tunnel. Create restores a bot this machine
// does not have yet (move / recover elsewhere): Spec and Env are then required, as in a
// deploy "create". Without Create the bot must exist; a non-nil Spec or Env replaces the
// bot's unit config or env file.
type RestoreArgs struct {
	Create bool              `json:"create"`
	Spec   *BotSpec          `json:"spec,omitempty"`
	Env    map[string]string `json:"env,omitempty"`
}

// StoreArgs are the args of TunnelStorePut / TunnelStoreGet: which stored backup of
// TunnelOpenReq.BotID to write or read.
type StoreArgs struct {
	BackupID string `json:"backupId"`
}

// BackupDeleteReq removes stored backups of a bot from the machine that holds them:
// the listed ids, or every backup of the bot when All is set.
type BackupDeleteReq struct {
	BotID     string   `json:"botId"`
	BackupIDs []string `json:"backupIds,omitempty"`
	All       bool     `json:"all,omitempty"`
}

// BackupConfirmReq is the commit point of a store-put: the agent waits (up to 60 s) for
// the put of BackupID to finish and replies {} only if the stored file has exactly Size
// bytes; otherwise it replies with the put's failure reason.
type BackupConfirmReq struct {
	BotID    string `json:"botId"`
	BackupID string `json:"backupId"`
	Size     int64  `json:"size"`
}

// PanelPutArgs are the args of a TunnelPanelPut tunnel: the name (AAAAMMDD-HHMMSS, see
// ValidPanelBackupName) under which the holder keeps this backup of the panel, as
// /var/lib/litehost/panel-backups/<Name>.zip.
type PanelPutArgs struct {
	Name string `json:"name"`
}

// PanelBackupConfirmReq is the commit point of a panel-put: the agent waits (up to 60 s) for
// the put of Name to finish and, only if it holds exactly Size bytes, makes it a final copy
// (keeping the newest 7) and replies {}; otherwise it drops the partial file and replies
// with the reason.
type PanelBackupConfirmReq struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// RestoreSwappedPrefix starts a restore's error once the backup's files were already swapped
// in: the bot now holds the backup's files but could not be set up (a failed install), so
// nothing was "kept as it was".
const RestoreSwappedPrefix = "Arquivos restaurados, mas "

// RestoreConfirmReq asks for the outcome of the restore tunnel TunnelID of BotID (a piped
// tunnel cannot carry it back). The agent waits (up to 10 min) until that restore has
// swapped the bot's files in and handed off to install/start, replying {}; or replies with
// the restore's failure reason.
type RestoreConfirmReq struct {
	BotID    string `json:"botId"`
	TunnelID string `json:"tunnelId"`
}

// File manager (bot.fs and the file-get / file-put tunnels). Every path is relative to the
// bot's app/ dir, with "/" separators; "" and "." name app/ itself.
const (
	FSOpList   = "list"
	FSOpRead   = "read"
	FSOpWrite  = "write"
	FSOpMkdir  = "mkdir"
	FSOpRename = "rename"
	FSOpDelete = "delete"

	// FSConflict is the whole error text of a write whose ExpectMtime is not the file's
	// current mtime (the file changed, or vanished, since the editor opened it).
	FSConflict = "conflict"

	MaxFSList  = 5000      // entries a list returns at most (Truncated past that)
	MaxFSRead  = 1 << 20   // bytes a read returns / a write accepts (the editor's limit)
	MaxFilePut = 100 << 20 // bytes a file-put accepts
)

// FSReq is a bot.fs command. Op is one of the FSOp* values; NewPath is rename's target;
// Content and ExpectMtime are write's: ExpectMtime is the mtime (unix ms) the file had when
// it was read, or 0 to create a file that must not exist yet.
type FSReq struct {
	BotID       string `json:"botId"`
	Op          string `json:"op"`
	Path        string `json:"path"`
	NewPath     string `json:"newPath,omitempty"`
	Content     string `json:"content,omitempty"`
	ExpectMtime int64  `json:"expectMtime,omitempty"`
}

// FSEntry is one item of a directory listing. Mtime is unix ms. Other marks anything that
// is neither a dir nor a regular file. Link marks a symlink: Dir
// and Size then describe its target when it resolves inside app/, else they are zero.
type FSEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	Link  bool   `json:"link"`
	Other bool   `json:"other,omitempty"` // a FIFO, socket or device: never opened
}

// FSListResp is the reply to list: dirs first, then by name.
type FSListResp struct {
	Entries   []FSEntry `json:"entries"`
	Truncated bool      `json:"truncated"`
}

// FSReadResp is the reply to read (text files up to MaxFSRead, valid UTF-8).
type FSReadResp struct {
	Content string `json:"content"`
	Mtime   int64  `json:"mtime"`
	Size    int64  `json:"size"`
}

// FSWriteResp is the reply to write: the file's new mtime (unix ms).
type FSWriteResp struct {
	Mtime int64 `json:"mtime"`
}

// FileArgs are the args of TunnelFileGet / TunnelFilePut: the file, relative to app/.
// file-get sends an 8-byte big-endian size, then exactly that many bytes. file-put
// receives the file as tunnel chunks (tunnel.NewChunkWriter) and closes normally only once
// the file is in place.
type FileArgs struct {
	Path string `json:"path"`
}

// TCPArgs are the args of TunnelTCP: the port (MinSitePort–MaxSitePort) the bot's own web
// server listens on at 127.0.0.1. The tunnel is a plain byte stream (websocket.NetConn on
// both ends): the panel's HTTP proxy speaks HTTP/1.1 (and upgraded WebSockets) through it.
type TCPArgs struct {
	Port int `json:"port"`
}

// The ports a bot site may use.
const (
	MinSitePort = 1024
	MaxSitePort = 65535
)

// ValidSitePort reports whether p is a port a bot site may use.
func ValidSitePort(p int) bool { return p >= MinSitePort && p <= MaxSitePort }

type BotRef struct {
	BotID string `json:"botId"`
}

type PreviewUpdateReq struct {
	BotID    string   `json:"botId"`
	ZipFiles []string `json:"zipFiles"`
	// VersionID names the stored version the file list came from (informational).
	VersionID string `json:"versionId,omitempty"`
}

// PreviewUpdateResp lists the bot's data files and the zip files that would overwrite one.
// The lists are capped (the counts are not), so a bot with many cache files cannot make the
// reply exceed the panel's read limit.
type PreviewUpdateResp struct {
	DataFiles     []string `json:"dataFiles"`
	Conflicts     []string `json:"conflicts"`
	DataFileCount int      `json:"dataFileCount"`
	ConflictCount int      `json:"conflictCount"`
}

type SetEnvReq struct {
	BotID string            `json:"botId"`
	Env   map[string]string `json:"env"`
	// NoRestart: only rewrite the env file (the panel then offers a restart); without it a
	// running bot is restarted. Older agents ignore it and restart.
	NoRestart bool `json:"noRestart,omitempty"`
}

type SetConfigReq struct {
	Spec BotSpec `json:"spec"`
}

type LogLine struct {
	BotID  string `json:"botId"`
	Source string `json:"source"` // "bot" | "install"
	Line   string `json:"line"`
	Time   int64  `json:"time"` // unix ms
}

type NodeMetrics struct {
	MemTotalMB  int     `json:"memTotalMb"`
	MemUsedMB   int     `json:"memUsedMb"`
	SwapTotalMB int     `json:"swapTotalMb"`
	SwapUsedMB  int     `json:"swapUsedMb"`
	CPUPercent  float64 `json:"cpuPercent"`
	DiskTotalGB float64 `json:"diskTotalGb"`
	DiskUsedGB  float64 `json:"diskUsedGb"`
}

type BotMetrics struct {
	BotID      string  `json:"botId"`
	MemBytes   uint64  `json:"memBytes"`
	CPUPercent float64 `json:"cpuPercent"`
}

type Metrics struct {
	Node NodeMetrics  `json:"node"`
	Bots []BotMetrics `json:"bots"`
}

var (
	tunnelIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	backupIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
	panelBkRe  = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)
	botIDRe    = regexp.MustCompile(`^[a-z0-9]{8}$`)
	envKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// ValidBotID reports whether id is 8 chars of [a-z0-9].
func ValidBotID(id string) bool { return botIDRe.MatchString(id) }

// ValidEnvKey reports whether k is a valid environment variable name.
func ValidEnvKey(k string) bool { return envKeyRe.MatchString(k) }

// NewTunnelID returns 128 random bits as 32 lowercase hex chars.
func NewTunnelID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// ValidTunnelID reports whether id is 32 lowercase hex chars.
func ValidTunnelID(id string) bool { return tunnelIDRe.MatchString(id) }

// NewBackupID returns 64 random bits as 16 lowercase hex chars.
func NewBackupID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// ValidBackupID reports whether id is 16 lowercase hex chars.
func ValidBackupID(id string) bool { return backupIDRe.MatchString(id) }

// MsgBotNotFound is the agent's answer for a bot it does not have (an archive, restore or
// command naming an unknown bot). The panel recognizes it: a restore onto a machine that lost
// the bot (one reinstalled from a panel backup) creates the bot there instead.
const MsgBotNotFound = "Bot não encontrado."

// ValidPanelBackupName reports whether name is a panel backup name: AAAAMMDD-HHMMSS.
func ValidPanelBackupName(name string) bool { return panelBkRe.MatchString(name) }

const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// NewBotID returns a random 8-char [a-z0-9] id (unbiased, crypto/rand).
func NewBotID() string {
	out := make([]byte, 0, 8)
	buf := make([]byte, 16)
	for len(out) < 8 {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		for _, b := range buf {
			if b < 252 && len(out) < 8 { // 252 = 7*36, avoids modulo bias
				out = append(out, idAlphabet[int(b)%36])
			}
		}
	}
	return string(out)
}
