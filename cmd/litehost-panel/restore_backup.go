package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"litehost/internal/panel/panelbackup"
)

// cmdRestoreBackup is `restore-backup [--data DIR] [--force] <zip>`: it puts a panel backup
// (database, secret.key, certificates) in the data dir of a panel that is not running. The
// restored domain is printed alone on stdout (the installer reads it); the rest goes to stderr.
func cmdRestoreBackup(args []string, stdout, stderr io.Writer) error {
	fs, data := newFlags("restore-backup", stderr)
	force := fs.Bool("force", false, "substituir um painel existente (os arquivos atuais ficam guardados)")
	// Flags may come before or after the zip.
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != 1 {
		return errors.New("uso: litehost-panel restore-backup [--data DIR] [--force] <backup.zip>")
	}
	zipPath := pos[0]
	if fi, err := os.Stat(zipPath); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("não consegui ler o backup %s", zipPath)
	}
	if panelActive() {
		return errors.New("O painel está rodando. Pare-o antes de restaurar: sudo systemctl stop litehost-panel")
	}
	if err := ensureDataDir(*data); err != nil {
		return err
	}
	release, err := lockData(*data)
	if err != nil {
		return err
	}
	defer release()
	m, err := panelbackup.Restore(zipPath, *data, *force)
	if err != nil {
		return err
	}
	when := "data desconhecida"
	if !m.CreatedAt.IsZero() {
		when = m.CreatedAt.Local().Format("02/01/2006 15:04")
	}
	fmt.Fprintf(stderr, "Backup do painel de %s restaurado em %s (domínio %s).\n", when, *data, m.Domain)
	if *force {
		fmt.Fprintln(stderr, "Os arquivos anteriores ficaram guardados com o sufixo .antes-restauracao-<data>.")
	}
	fmt.Fprintln(stdout, strings.TrimSpace(m.Domain))
	return nil
}
