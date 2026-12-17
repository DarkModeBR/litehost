package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a helper process: LITEHOST_TEST_HELPER selects a behaviour.
func TestMain(m *testing.M) {
	switch os.Getenv("LITEHOST_TEST_HELPER") {
	case "":
		os.Exit(m.Run())
	case "lines":
		fmt.Println("um")
		fmt.Fprintln(os.Stderr, "dois")
		fmt.Println("tres")
		os.Exit(0)
	case "orphan":
		// Leave a grandchild that inherits stdout and outlives us (like a daemon spawned by
		// an npm lifecycle script), then exit.
		c := exec.Command(os.Args[0], "-test.run=^$")
		c.Env = append(os.Environ(), "LITEHOST_TEST_HELPER=sleep")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			os.Exit(3)
		}
		fmt.Println("pai saiu")
		os.Exit(0)
	case "sleep":
		time.Sleep(4 * time.Second)
		os.Exit(0)
	}
	os.Exit(2)
}

func helperArgs() (string, []string) { return os.Args[0], []string{"-test.run=^$"} }

func TestExecRunnerStreamLines(t *testing.T) {
	t.Setenv("LITEHOST_TEST_HELPER", "lines")
	var got []string
	name, args := helperArgs()
	if err := (ExecRunner{}).Stream(context.Background(), func(l string) { got = append(got, l) }, name, args...); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "um,dois,tres" && strings.Join(got, ",") != "um,tres,dois" && strings.Join(got, ",") != "dois,um,tres" {
		t.Fatalf("lines %v", got)
	}
}

func TestExecRunnerStreamDoesNotWaitForOrphans(t *testing.T) {
	old := waitDelay
	waitDelay = 200 * time.Millisecond
	defer func() { waitDelay = old }()
	t.Setenv("LITEHOST_TEST_HELPER", "orphan")
	name, args := helperArgs()
	start := time.Now()
	var got []string
	err := (ExecRunner{}).Stream(context.Background(), func(l string) { got = append(got, l) }, name, args...)
	if el := time.Since(start); el > 2500*time.Millisecond {
		t.Fatalf("Stream waited %v for a grandchild holding the pipe", el)
	}
	if len(got) == 0 || got[0] != "pai saiu" {
		t.Fatalf("lines %v (err %v)", got, err)
	}
}
