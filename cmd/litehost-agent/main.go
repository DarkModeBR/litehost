// Command litehost-agent runs on each VPS and connects out to the LiteHost panel.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"litehost/internal/agent"
	"litehost/internal/protocol"
)

var version = "dev"

func main() {
	cfgPath := flag.String("config", "/etc/litehost/agent.json", "caminho do arquivo de configuração")
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err := run(*cfgPath); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("agente encerrado com erro", "error", err.Error())
		os.Exit(1)
	}
}

func run(cfgPath string) error {
	cfg, err := agent.LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	lay := agent.DefaultLayout
	state, err := agent.LoadState(lay.StatePath())
	if err != nil {
		return err
	}
	r := agent.ExecRunner{}
	client := &agent.Client{PanelURL: cfg.PanelURL, Token: cfg.Token, Version: version}
	dep := &agent.Deployer{
		Lay:   lay,
		Sys:   &agent.System{R: r, Lay: lay},
		State: state,
		Fetch: client.Fetch,
		Emit:  client.Emit,
	}
	client.Ops = dep
	client.ServeBackups(dep, &agent.BackupStore{Dir: filepath.Join(lay.DataRoot, "backups")})
	client.ServePanelBackups(&agent.PanelStore{Dir: filepath.Join(lay.DataRoot, "panel-backups")})
	client.ServeFiles(dep)
	client.ServeSites(dep)
	client.Logs = &agent.LogManager{R: r, Lay: lay, Emit: client.Emit, Status: dep.Status}
	client.Metrics = &agent.Collector{
		ProcRoot: "/proc", CgroupRoot: "/sys/fs/cgroup", DiskPath: "/",
		Bots: func() []string {
			specs := state.All()
			ids := make([]string, 0, len(specs))
			for _, s := range specs {
				ids = append(ids, s.ID)
			}
			return ids
		},
	}
	client.HelloInfo = func() protocol.Hello {
		h := protocol.Hello{CPUs: runtime.NumCPU()}
		h.Hostname, _ = os.Hostname()
		if f, err := os.Open(filepath.Join("/proc", "meminfo")); err == nil {
			total, _, swap, _, perr := agent.ParseMeminfo(f)
			f.Close()
			if perr == nil {
				h.TotalMB, h.SwapMB = int(total/1024), int(swap/1024)
			}
		}
		h.Bots = dep.States(context.Background())
		return h
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return client.Run(ctx)
}
