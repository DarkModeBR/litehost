// Package agent holds the agent-side logic that runs as root on each VPS.
package agent

import "path/filepath"

// Layout describes where the agent keeps its files on disk.
type Layout struct{ DataRoot, EtcRoot, UnitDir string }

// DefaultLayout is the production layout.
var DefaultLayout = Layout{"/var/lib/litehost", "/etc/litehost", "/etc/systemd/system"}

func (l Layout) BotDir(id string) string       { return filepath.Join(l.DataRoot, "bots", id) }
func (l Layout) AppDir(id string) string       { return filepath.Join(l.BotDir(id), "app") }
func (l Layout) HomeDir(id string) string      { return filepath.Join(l.BotDir(id), "home") }
func (l Layout) PrevDir(id string) string      { return filepath.Join(l.BotDir(id), "prev") }
func (l Layout) ManifestPath(id string) string { return filepath.Join(l.BotDir(id), "manifest.json") }
func (l Layout) PrevManifestPath(id string) string {
	return filepath.Join(l.BotDir(id), "prev-manifest.json")
}
func (l Layout) InstallLogPath(id string) string { return filepath.Join(l.BotDir(id), "install.log") }
func (l Layout) EnvPath(id string) string        { return filepath.Join(l.EtcRoot, "env", id+".env") }
func (l Layout) UnitName(id string) string       { return "litehost-bot-" + id + ".service" }
func (l Layout) UnitPath(id string) string       { return filepath.Join(l.UnitDir, l.UnitName(id)) }
func (l Layout) StatePath() string               { return filepath.Join(l.DataRoot, "agent", "state.json") }

// UserName is the unprivileged system user that runs bot id.
func UserName(id string) string { return "lh-" + id }
