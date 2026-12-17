// Package assets holds the files the panel ships to the VPS: the provisioning script, the
// agent install script template and the agent binary.
package assets

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/template"
)

//go:embed provision.sh agent.sh.tmpl agentbin
var files embed.FS

// ErrNoAgentBinary is returned when this build did not embed the agent binary.
var ErrNoAgentBinary = errors.New("Binário do agente não incluído nesta build.")

// ProvisionScript returns the standalone provisioning script.
func ProvisionScript() string {
	b, err := files.ReadFile("provision.sh")
	if err != nil {
		panic(err)
	}
	return string(b)
}

// AgentBinary returns the embedded linux/amd64 agent, or ErrNoAgentBinary.
func AgentBinary() ([]byte, error) {
	b, err := files.ReadFile("agentbin/litehost-agent")
	if err != nil || len(b) == 0 {
		return nil, ErrNoAgentBinary
	}
	return b, nil
}

// OpenAgentBinary opens the embedded agent for streaming without copying it into the heap.
// The caller must Close it. Returns ErrNoAgentBinary when absent or empty.
func OpenAgentBinary() (io.ReadSeekCloser, int64, error) {
	f, err := files.Open("agentbin/litehost-agent")
	if err != nil {
		return nil, 0, ErrNoAgentBinary
	}
	fi, err := f.Stat()
	rs, ok := f.(io.ReadSeekCloser)
	if err != nil || !ok || fi.Size() == 0 {
		f.Close()
		return nil, 0, ErrNoAgentBinary
	}
	return rs, fi.Size(), nil
}

var originRe = regexp.MustCompile(`^https?://[A-Za-z0-9.:\-\[\]]+$`)

func shQuote(s string) (string, error) {
	if strings.ContainsRune(s, '\'') {
		return "", errors.New("origem contém aspas simples")
	}
	return "'" + s + "'", nil
}

var agentTmpl = template.Must(template.New("agent.sh.tmpl").ParseFS(files, "agent.sh.tmpl"))

// AgentScript renders the install script for the panel at panelOrigin. The script never
// contains a token: it takes it as $1.
func AgentScript(panelOrigin string) (string, error) {
	if !originRe.MatchString(panelOrigin) {
		return "", fmt.Errorf("origem do painel inválida: %q", panelOrigin)
	}
	qo, err := shQuote(panelOrigin)
	if err != nil {
		return "", err
	}
	qc, err := shQuote(`{"panelUrl":"` + panelOrigin + `","token":"@TOKEN@"}`)
	if err != nil {
		return "", err
	}
	prov := strings.TrimPrefix(ProvisionScript(), "#!/usr/bin/env bash\n")
	var buf bytes.Buffer
	err = agentTmpl.Execute(&buf, map[string]string{
		"Origin": panelOrigin, "QuotedOrigin": qo, "QuotedConfig": qc, "Provision": prov,
	})
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}
