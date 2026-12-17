package agent

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"litehost/internal/protocol"
)

// System performs privileged host operations (users, systemctl) through a Runner.
// Every method validates the bot id before building any command.
type System struct {
	R   Runner
	Lay Layout
}

func checkID(id string) error {
	if !protocol.ValidBotID(id) {
		return fmt.Errorf("id de bot inválido: %q", id)
	}
	return nil
}

// cmdTimeout bounds every command System runs, so a hung systemctl cannot hold a bot's lock
// (or the hello snapshot) forever (M6).
const cmdTimeout = 2 * time.Minute

func (s *System) output(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	return s.R.Run(ctx, name, args...)
}

func (s *System) run(name string, args ...string) error {
	_, err := s.output(name, args...)
	return err
}

// EnsureUser creates the bot's system user unless it already exists.
func (s *System) EnsureUser(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	u := UserName(id)
	if err := s.run("id", "-u", u); err == nil {
		return nil
	}
	return s.run("useradd", "--system", "--no-create-home",
		"--home-dir", filepath.ToSlash(s.Lay.HomeDir(id)),
		"--shell", "/usr/sbin/nologin", u)
}

// DeleteUser removes the bot's system user; a user that does not exist counts as removed
// (userdel exit status 6).
func (s *System) DeleteUser(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	err := s.run("userdel", UserName(id))
	if err != nil && (strings.Contains(err.Error(), "exit status 6") || strings.Contains(strings.ToLower(err.Error()), "does not exist")) {
		return nil
	}
	return err
}

// Chown recursively gives dir to the bot's user without following symlinks.
func (s *System) Chown(id, dir string) error {
	if err := checkID(id); err != nil {
		return err
	}
	u := UserName(id)
	return s.run("chown", "-R", "-h", "-P", u+":"+u, filepath.ToSlash(dir))
}

func (s *System) DaemonReload() error { return s.run("systemctl", "daemon-reload") }

// StartUnit clears any failed/start-limit state, enables and starts the unit.
func (s *System) StartUnit(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	unit := s.Lay.UnitName(id)
	if err := s.resetFailed(unit); err != nil {
		return err
	}
	for _, a := range []string{"enable", "start"} {
		if err := s.run("systemctl", a, unit); err != nil {
			return err
		}
	}
	return nil
}

// resetFailed clears a unit's failed/start-limit state. A unit systemd has not loaded yet
// (a bot's first start) has no such state, and systemctl reports it as an error: ignore that.
func (s *System) resetFailed(unit string) error {
	if err := s.run("systemctl", "reset-failed", unit); err != nil && !isUnitMissing(err) {
		return err
	}
	return nil
}

// StopUnit disables and stops the unit. It always attempts the stop, even if
// disable fails; a disable or stop failure caused by a unit that is not
// loaded/does not exist is ignored (a missing unit is stopped). The first real
// error is returned.
func (s *System) StopUnit(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	unit := s.Lay.UnitName(id)
	disableErr := s.run("systemctl", "disable", unit)
	if disableErr != nil && isUnitMissing(disableErr) {
		disableErr = nil
	}
	stopErr := s.run("systemctl", "stop", unit)
	if stopErr != nil && isUnitMissing(stopErr) {
		stopErr = nil
	}
	if disableErr != nil {
		return disableErr
	}
	return stopErr
}

func isUnitMissing(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "not loaded") || strings.Contains(m, "does not exist") ||
		strings.Contains(m, "no such file") || strings.Contains(m, "not-found")
}

// RestartUnit clears failed state and restarts the unit.
func (s *System) RestartUnit(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	unit := s.Lay.UnitName(id)
	if err := s.resetFailed(unit); err != nil {
		return err
	}
	return s.run("systemctl", "restart", unit)
}

// UnitStatus reads ActiveState and SubState (two lines, in that order).
func (s *System) UnitStatus(id string) (protocol.BotStatus, error) {
	if err := checkID(id); err != nil {
		return "", err
	}
	out, err := s.output("systemctl", "show",
		"-p", "ActiveState", "-p", "SubState", "--value", s.Lay.UnitName(id))
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")), "\n")
	if len(lines) != 2 {
		return "", fmt.Errorf("saída inesperada do systemctl show: %q", string(out))
	}
	return MapStatus(strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])), nil
}

// UnitStatuses reads the status of several bots' units with one systemctl call. Output is
// parsed as Key=Value blocks (one per unit, blank-line separated), so it does not depend on
// the order systemd prints properties in. Units absent from the output are left out.
func (s *System) UnitStatuses(ids []string) (map[string]protocol.BotStatus, error) {
	out := map[string]protocol.BotStatus{}
	if len(ids) == 0 {
		return out, nil
	}
	byUnit := make(map[string]string, len(ids))
	args := []string{"show", "-p", "Id", "-p", "ActiveState", "-p", "SubState"}
	for _, id := range ids {
		if err := checkID(id); err != nil {
			return nil, err
		}
		u := s.Lay.UnitName(id)
		byUnit[u] = id
		args = append(args, u)
	}
	raw, err := s.output("systemctl", args...)
	if err != nil {
		return nil, err
	}
	var unit, active, sub string
	flush := func() {
		if id, ok := byUnit[unit]; ok && active != "" {
			out[id] = MapStatus(active, sub)
		}
		unit, active, sub = "", "", ""
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "Id":
			unit = v
		case "ActiveState":
			active = v
		case "SubState":
			sub = v
		}
	}
	flush()
	return out, nil
}

// MapStatus converts systemd ActiveState/SubState to a BotStatus.
func MapStatus(active, sub string) protocol.BotStatus {
	switch active {
	case "active":
		return protocol.StatusRunning
	case "activating":
		if sub == "auto-restart" {
			return protocol.StatusRestarting
		}
		return protocol.StatusRunning
	case "failed":
		return protocol.StatusFailed
	default: // inactive, deactivating, anything else
		return protocol.StatusStopped
	}
}
