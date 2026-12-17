package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"litehost/internal/panel/panelbackup"
)

// cmdRestoreBackup is `restore-backup [--data DIR] [--force] <zip>`: it puts a panel backup
// (database, secret.key, certificates) in the data dir of a panel that is not running. The
// restored domain is printed alone on stdout (the installer reads it); the rest goes to stderr.
// With --check it only validates the zip (every entry read, its CRC checked) and prints the
// domain, touching no data dir: the installer runs it before its slow steps.
func cmdRestoreBackup(args []string, stdout, stderr io.Writer) error {
	fs, data := newFlags("restore-backup", stderr)
	force := fs.Bool("force", false, "substituir um painel existente (os arquivos atuais ficam guardados)")
	check := fs.Bool("check", false, "só conferir o zip, sem restaurar")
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
		return errors.New("uso: litehost-panel restore-backup [--data DIR] [--force | --check] <backup.zip>")
	}
	zipPath := pos[0]
	if fi, err := os.Stat(zipPath); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("não consegui ler o backup %s", zipPath)
	}
	if *check {
		m, err := panelbackup.Check(zipPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "O backup do painel de %s está íntegro (domínio %s).\n", backupWhen(m), m.Domain)
		fmt.Fprintln(stdout, strings.TrimSpace(m.Domain))
		return nil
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
	rec, err := panelbackup.Recover(*data)
	if err != nil {
		return err
	}
	for _, d := range rec.Leftovers {
		fmt.Fprintf(stderr, "Aviso: não consegui apagar a pasta temporária %s.\n", filepath.Join(*data, d))
	}
	if rec.Repaired {
		fmt.Fprintln(stderr, "Uma restauração anterior tinha sido interrompida no meio; ela foi desfeita e os arquivos de antes voltaram ao lugar.")
	}
	m, err := panelbackup.Restore(zipPath, *data, *force)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "Backup do painel de %s restaurado em %s (domínio %s).\n", backupWhen(m), *data, m.Domain)
	if n := len(m.DroppedTombstones); n > 0 {
		fmt.Fprintf(stderr, "%d remoção(ões) pendente(s) de cópias antigas de bots foram descartadas (%s): o painel restaurado não apaga nada que possa estar em uso; apague à mão o que sobrar.\n",
			n, strings.Join(m.DroppedTombstones, ", "))
	}
	if *force {
		fmt.Fprintln(stderr, "Os arquivos anteriores ficaram guardados com o sufixo .antes-restauracao-<data>.")
	}
	fmt.Fprintln(stdout, strings.TrimSpace(m.Domain))
	return nil
}

func backupWhen(m panelbackup.Manifest) string {
	if m.CreatedAt.IsZero() {
		return "data desconhecida"
	}
	return m.CreatedAt.Local().Format("02/01/2006 15:04")
}
