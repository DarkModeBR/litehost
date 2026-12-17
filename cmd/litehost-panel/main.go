// Command litehost-panel is the LiteHost control panel: HTTPS server, embedded web UI and
// the admin subcommands (setup, reset-password, add-node, ...).
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"litehost/internal/panel/secret"
	"litehost/internal/panel/store"
)

// version is set with -ldflags "-X main.version=...".
var version = "dev"

const defaultData = "/var/lib/litehost/panel"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "Erro:", err)
		os.Exit(1)
	}
}

const usage = `Uso: litehost-panel <comando> [opções]

Comandos:
  serve              inicia o painel (--data, --dev, --addr)
  setup              configura domínio e senha (--domain, --data, --force); senha via stdin
  reset-password     troca a senha e encerra as sessões (--data); senha via stdin
  add-node           cria uma máquina e imprime o token (--name, --local, --reuse-local, --data)
  restore-backup <z> repõe um backup do painel com o painel parado (--data, --force; --check só confere o zip)
  provision-script   imprime o script de preparação da máquina
  extract-agent <p>  grava o binário do agente em <p>
  version            mostra a versão`

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "serve":
		return cmdServe(rest, stderr)
	case "setup":
		return cmdSetup(rest, stdin, stderr)
	case "reset-password":
		return cmdResetPassword(rest, stdin, stderr)
	case "add-node":
		return cmdAddNode(rest, stdout, stderr)
	case "restore-backup":
		return cmdRestoreBackup(rest, stdout, stderr)
	case "provision-script":
		return cmdProvisionScript(stdout)
	case "extract-agent":
		return cmdExtractAgent(rest)
	case "version", "--version", "-version", "-v":
		fmt.Fprintln(stdout, version)
		return nil
	case "help", "--help", "-h":
		fmt.Fprintln(stdout, usage)
		return nil
	}
	return fmt.Errorf("comando desconhecido: %q\n%s", cmd, usage)
}

func newFlags(name string, stderr io.Writer) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs, fs.String("data", defaultData, "diretório de dados")
}

// ensureDataDir creates the data dir (0700, also when it existed looser).
func ensureDataDir(dataDir string) error {
	// Parents stay world-traversable: /var/lib/litehost is shared with the agent, whose bot
	// users must reach their directories. Only the data dir itself is private.
	if err := os.MkdirAll(filepath.Dir(dataDir), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(dataDir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return os.Chmod(dataDir, 0o700)
}

// openStore creates the data dir (0700) and opens the database with the secret key.
func openStore(dataDir string) (*store.Store, error) {
	if err := ensureDataDir(dataDir); err != nil {
		return nil, err
	}
	box, err := secret.LoadOrCreateKey(filepath.Join(dataDir, "secret.key"))
	if err != nil {
		return nil, err
	}
	return store.Open(filepath.Join(dataDir, "panel.db"), box)
}

// readPassword reads one line and strips the trailing \r\n.
func readPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", errors.New("não consegui ler a senha da entrada padrão")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

var domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

func validDomain(d string) bool { return d == "localhost" || domainRe.MatchString(d) }
