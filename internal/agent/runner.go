package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Runner executes external commands. Production uses ExecRunner; tests use a fake.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	// Stream runs the command and calls onLine for each stdout/stderr line.
	Stream(ctx context.Context, onLine func(string), name string, args ...string) error
}

// ExecRunner runs real processes (no shell).
type ExecRunner struct{}

const maxErrOutput = 2048

// wrapErr attaches the last 2 KB of trimmed output to err.
func wrapErr(err error, out []byte) error {
	if err == nil {
		return nil
	}
	s := strings.TrimSpace(string(out))
	if len(s) > maxErrOutput {
		s = s[len(s)-maxErrOutput:]
	}
	if s == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, s)
}

// Run returns combined stdout+stderr. On failure the error includes the output tail.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return out, wrapErr(err, out)
}

// Stream delivers stdout and stderr line by line (lines up to 1 MB).
func (ExecRunner) Stream(ctx context.Context, onLine func(string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	var tail bytes.Buffer
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		onLine(line)
		tail.WriteString(line + "\n")
		if tail.Len() > 2*maxErrOutput {
			b := tail.Bytes()
			tail = *bytes.NewBuffer(append([]byte(nil), b[len(b)-maxErrOutput:]...))
		}
	}
	scanErr := sc.Err()
	if scanErr != nil {
		// Keep draining so the child never blocks on a full pipe.
		buf := make([]byte, 32*1024)
		for {
			if _, e := stdout.Read(buf); e != nil {
				break
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return wrapErr(err, tail.Bytes())
	}
	return scanErr
}
