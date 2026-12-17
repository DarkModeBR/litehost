package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"litehost/internal/panel/assets"
	"litehost/internal/panel/auth"
	"litehost/internal/panel/store"
)

func cmdSetup(args []string, stdin io.Reader, stderr io.Writer) error {
	fs, data := newFlags("setup", stderr)
	domain := fs.String("domain", "", "domínio do painel (ex.: meubot.duckdns.org)")
	force := fs.Bool("force", false, "sobrescrever configuração existente")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !validDomain(*domain) {
		return errors.New("informe um domínio válido em minúsculas com --domain (ex.: meupainel.duckdns.org)")
	}
	pw, err := readPassword(stdin)
	if err != nil {
		return err
	}
	if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	if _, err := st.GetSetting("admin_hash"); err == nil && !*force {
		return errors.New("Já configurado; use reset-password.")
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetSetting("admin_hash", hash); err != nil {
		return err
	}
	if err := st.SetSetting("domain", *domain); err != nil {
		return err
	}
	if err := st.DeleteAllSessions(); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "Configuração salva.")
	return nil
}

func cmdResetPassword(args []string, stdin io.Reader, stderr io.Writer) error {
	fs, data := newFlags("reset-password", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	pw, err := readPassword(stdin)
	if err != nil {
		return err
	}
	if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.SetSetting("admin_hash", hash); err != nil {
		return err
	}
	if err := st.DeleteAllSessions(); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "Senha trocada; todas as sessões foram encerradas.")
	return nil
}

func cmdAddNode(args []string, stdout, stderr io.Writer) error {
	fs, data := newFlags("add-node", stderr)
	name := fs.String("name", "", "nome da máquina")
	local := fs.Bool("local", false, "a máquina é a mesma onde o painel roda")
	reuse := fs.Bool("reuse-local", false, "com --local: se a máquina do painel já existe (painel restaurado), troca o token dela em vez de criar outra")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *reuse && !*local {
		return errors.New("--reuse-local só vale junto com --local")
	}
	n := strings.TrimSpace(*name)
	if c := utf8.RuneCountInString(n); c == 0 || c > 40 || strings.IndexFunc(n, unicode.IsControl) >= 0 {
		return errors.New("informe --name com 1 a 40 caracteres, sem caracteres de controle")
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	token, hash := auth.NewToken()
	if *reuse {
		nodes, err := st.ListNodes()
		if err != nil {
			return err
		}
		for _, node := range nodes {
			if node.IsLocal { // keeps its id, name, account and bots; the old agent is locked out
				if err := st.SetNodeToken(node.ID, hash); err != nil {
					return err
				}
				// The machine's disk is new: the backups it held (and the old copies it was to
				// delete) are gone with the old one. Their records would only fail at restore.
				n, err := st.ForgetNodeCopies(node.ID)
				if err != nil {
					return err
				}
				if n > 0 {
					fmt.Fprintf(stderr, "%d backup(s) guardado(s) nesta máquina sumiram com o disco antigo e saíram da lista.\n", n)
				}
				fmt.Fprintln(stdout, token)
				return nil
			}
		}
	}
	if _, err := st.CreateNode(n, hash, *local); err != nil {
		return err
	}
	fmt.Fprintln(stdout, token)
	return nil
}

func cmdProvisionScript(stdout io.Writer) error {
	_, err := io.WriteString(stdout, assets.ProvisionScript())
	return err
}

func cmdExtractAgent(args []string) error {
	if len(args) != 1 {
		return errors.New("uso: litehost-panel extract-agent <caminho>")
	}
	bin, err := assets.AgentBinary()
	if err != nil {
		return err
	}
	if err := os.WriteFile(args[0], bin, 0o755); err != nil {
		return err
	}
	return os.Chmod(args[0], 0o755)
}

func now() time.Time { return time.Now() }
