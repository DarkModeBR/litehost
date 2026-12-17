package backups

import (
	"context"
	"errors"
	"fmt"

	"litehost/internal/protocol"
)

var (
	// ErrSourceOffline: a move needs the bot's machine online (its files are the source).
	ErrSourceOffline = errors.New("A máquina atual do bot está offline. Use Restaurar em outra máquina a partir de um backup.")
	// ErrSameNode: the bot already lives on the chosen machine.
	ErrSameNode = errors.New("O bot já está nesta máquina.")
)

// Move takes the bot, with its data, to targetNodeID: it stops the bot on its machine,
// streams its archive (archive) into the target (restore, creating the bot with its spec and
// env), makes the target the bot's machine and deletes it from the old one. The target must
// have the RAM free (same rule as creating a bot). Any failure before the switch deletes what
// was begun on the target and starts the bot again where it was. It holds the bot's job lock
// and reports through bot.job events (job "move"). The bot's backups stay valid.
func (s *Service) Move(ctx context.Context, botID, targetNodeID string) error {
	j, err := s.planMove(botID, targetNodeID)
	if err != nil {
		return err
	}
	return s.runJob(ctx, j, "Preparando a mudança de máquina…", s.move)
}

// StartMove is Move in the background: the checks fail here; the rest reports through
// bot.job events.
func (s *Service) StartMove(botID, targetNodeID string) error {
	j, err := s.planMove(botID, targetNodeID)
	if err != nil {
		return err
	}
	go func() { _ = s.runJob(context.Background(), j, "Preparando a mudança de máquina…", s.move) }()
	return nil
}

func (s *Service) planMove(botID, targetID string) (*job, error) {
	bot, unlock, err := s.lockBot(botID, "move")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*job, error) {
		unlock()
		return nil, err
	}
	if targetID == bot.NodeID {
		return fail(ErrSameNode)
	}
	target, err := s.node(targetID)
	if err != nil {
		return fail(err)
	}
	if !s.isOnline(bot.NodeID) {
		return fail(ErrSourceOffline)
	}
	if !s.isOnline(target.ID) {
		return fail(ErrTargetOffline)
	}
	if err := s.checkRAM(bot, target.ID); err != nil {
		return fail(err)
	}
	if err := s.checkSitePort(bot, target.ID); err != nil {
		return fail(err)
	}
	return &job{name: "move", bot: bot, target: target, unlock: unlock}, nil
}

func (s *Service) move(ctx context.Context, j *job) (string, error) {
	src := protocol.TunnelOpenReq{Kind: protocol.TunnelArchive, BotID: j.bot.ID}
	if err := s.relocate(ctx, j, j.bot.NodeID, src, sourceErr, true); err != nil {
		return "", err
	}
	return fmt.Sprintf("Bot movido para %s. Ele está reinstalando as dependências e liga em seguida.", j.target.Name), nil
}
