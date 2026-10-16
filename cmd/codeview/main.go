// Command codeview serves a read-only web view of the git repositories below
// the root directories in its config file.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"codeview/internal/config"
	"codeview/internal/roots"
	"codeview/internal/web"
)

// rescanInterval is the time between two background scans of the roots.
const rescanInterval = 10 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "codeview:", err)
		os.Exit(1)
	}
}

func run() error {
	defPath, err := config.DefaultPath()
	if err != nil {
		defPath = ""
	}
	path := flag.String("config", defPath, "path of the config file")
	look := flag.String("look", "", "version of the place of the README name in the header of a directory page, a or b, for the owner's sign-off (D048)")
	flag.Parse()
	if *path == "" {
		return errors.New("the config path is not known: give it with -config")
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()

	index := roots.NewIndex(cfg.Roots)
	start := time.Now()
	if err := index.Rescan(); err != nil {
		log.Printf("scan: %v", err)
	}
	log.Printf("found %d repositories below %d roots in %s", len(index.Repos()), len(cfg.Roots), time.Since(start).Round(time.Millisecond))
	stop := make(chan struct{})
	go index.Run(rescanInterval, stop)

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	handler := web.New(index, home)
	if err := handler.SetLook(*look); err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		<-ctx.Done()
		close(stop)
		shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("listening on http://%s/", ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
