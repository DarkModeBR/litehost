package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"litehost/internal/panel/api"
	"litehost/internal/panel/auth"
	"litehost/internal/panel/backups"
	"litehost/internal/panel/hub"
	"litehost/internal/panel/jobs"
	"litehost/internal/panel/store"
	"litehost/internal/panel/uploads"
	"litehost/internal/panel/webdist"
)

// newApp sends /api/ and /install/ to the API and everything else to the SPA.
func newApp(apiH, spa http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", apiH)
	mux.Handle("/install/", apiH)
	mux.Handle("/", spa)
	return mux
}

func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// No Read/WriteTimeout: uploads, WebSockets and log streams are long-lived.
	}
}

func cmdServe(args []string, stderr io.Writer) error {
	fs, data := newFlags("serve", stderr)
	dev := fs.Bool("dev", false, "HTTP simples, sem TLS (somente desenvolvimento)")
	addr := fs.String("addr", "127.0.0.1:8080", "endereço de escuta no modo --dev")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			st.Close()
		}
	}()
	if _, err := st.GetSetting("admin_hash"); err != nil {
		return notConfigured(err)
	}
	var domain, origin string
	if *dev {
		origin = "http://" + *addr
	} else {
		if domain, err = st.GetSetting("domain"); err != nil {
			return notConfigured(err)
		}
		origin = "https://" + domain
	}

	h := hub.New(st, origin)
	up := &uploads.Uploads{Dir: filepath.Join(*data, "files"), Store: st}
	if err := up.MigrateLegacy(); err != nil {
		return fmt.Errorf("migrar zips antigos: %w", err)
	}
	if n, err := st.FailRunningBackups(); err != nil {
		return fmt.Errorf("backups interrompidos: %w", err)
	} else if n > 0 {
		slog.Warn("backups interrompidos pelo reinício do painel", "count", n)
	}
	jb := jobs.New() // one per-bot job lock shared by the API and the backups
	bk := &backups.Service{St: st, Hub: h, Jobs: jb}
	apiH := api.NewServer(api.Config{Origin: origin, Dev: *dev, Version: version, Jobs: jb, Backups: bk},
		st, h, up, auth.NewLimiter(5, 15*time.Minute))
	app := newApp(apiH, webdist.Handler(*dev))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go background(ctx, st, up)
	go (&backups.Scheduler{Svc: bk, Hour: 4}).Loop(ctx)

	var servers []*http.Server
	errc := make(chan error, 2)
	listen := func(s *http.Server, tls bool) {
		servers = append(servers, s)
		go func() {
			var err error
			if tls {
				err = s.ListenAndServeTLS("", "")
			} else {
				err = s.ListenAndServe()
			}
			errc <- fmt.Errorf("servidor %s: %w", s.Addr, err)
		}()
	}
	if *dev {
		slog.Info("painel (dev) iniciado", "addr", *addr, "origin", origin, "version", version)
		listen(newHTTPServer(*addr, app), false)
	} else {
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(domain),
			Cache:      autocert.DirCache(filepath.Join(*data, "acme")),
		}
		if err := os.MkdirAll(filepath.Join(*data, "acme"), 0o700); err != nil {
			return err
		}
		s443 := newHTTPServer(":443", app)
		s443.TLSConfig = m.TLSConfig()
		slog.Info("painel iniciado", "origin", origin, "version", version)
		listen(newHTTPServer(":80", m.HTTPHandler(nil)), false)
		listen(s443, true)
	}

	var runErr error
	select {
	case <-ctx.Done():
		slog.Info("encerrando")
	case runErr = <-errc:
		if errors.Is(runErr, http.ErrServerClosed) {
			runErr = nil
		}
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		if err := s.Shutdown(sctx); err != nil {
			slog.Error("falha ao encerrar servidor", "addr", s.Addr, "error", err.Error())
			s.Close()
		}
	}
	closed = true
	if err := st.Close(); err != nil && runErr == nil {
		runErr = err
	}
	return runErr
}

func notConfigured(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("Rode `litehost-panel setup` primeiro.")
	}
	return err
}

// background purges expired sessions (at start, then hourly) and stale pending uploads
// (every 10 minutes) until ctx ends.
func background(ctx context.Context, st *store.Store, up *uploads.Uploads) {
	purge := func() {
		if _, err := st.DeleteExpiredSessions(now()); err != nil {
			slog.Error("falha ao limpar sessões expiradas", "error", err.Error())
		}
	}
	purge()
	up.Cleanup(time.Hour, now())
	hourly := time.NewTicker(time.Hour)
	tenMin := time.NewTicker(10 * time.Minute)
	defer hourly.Stop()
	defer tenMin.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-hourly.C:
			purge()
		case <-tenMin.C:
			up.Cleanup(time.Hour, now())
		}
	}
}
