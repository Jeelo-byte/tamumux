package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/version"
)

func main() {
	var (
		profile     string
		port        int
		showVersion bool
	)
	flag.StringVar(&profile, "profile", "", "isolated TamuMux profile name")
	flag.IntVar(&port, "port", 0, "override local 127.0.0.1 inference port")
	flag.BoolVar(&showVersion, "version", false, "print tamumuxd version and exit")
	flag.Parse()

	if showVersion {
		info := version.Get()
		fmt.Printf("tamumuxd %s (%s, %s/%s)\n", info.Version, info.Commit, info.OS, info.Arch)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	d, err := StartDaemon(ctx, DaemonOptions{
		Profile:           profile,
		PortOverride:      port,
		UpdateManifestURL: os.Getenv("TAMUMUX_UPDATE_MANIFEST_URL"),
	})
	if err != nil {
		if errors.Is(err, ipc.ErrAlreadyRunning) {
			fmt.Fprintln(os.Stderr, "tamumuxd is already running for this profile")
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "tamumuxd failed to start: %v\n", err)
		os.Exit(1)
	}
	d.Wait()
}
