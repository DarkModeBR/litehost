package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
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

// waitDelay bounds how long Stream and Run wait for output pipes held open by a process's
// orphaned children after it exited or was killed (a variable for tests).
var waitDelay = 5 * time.Second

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
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay
	out, err := cmd.CombinedOutput()
	return out, wrapErr(err, out)
}

// Stream delivers stdout and stderr line by line (lines up to 1 MB). Output goes through an
// io.Pipe rather than StdoutPipe so that WaitDelay applies: once the process exits (or ctx
// kills it), Stream returns within waitDelay even if an orphaned child still holds the pipe.
func (ExecRunner) Stream(ctx context.Context, onLine func(string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		return err
	}
	type result struct {
		tail []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var tail bytes.Buffer
		sc := bufio.NewScanner(pr)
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
		err := sc.Err()
		if err != nil {
			_, _ = io.Copy(io.Discard, pr) // keep draining so the child never blocks on a full pipe
		}
		done <- result{tail.Bytes(), err}
	}()
	werr := cmd.Wait()
	pw.Close() // exec's copier is done (or abandoned after WaitDelay): EOF for the scanner
	res := <-done
	if werr != nil {
		return wrapErr(werr, res.tail)
	}
	return res.err
}
