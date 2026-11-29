package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Version 由 Makefile 用 -X main.Version=<metadata.version> 注入,
// build.py 的 version-gate 与 /api/health 都读它。
var Version = "dev"

//go:embed all:webui
var webuiFS embed.FS

const proxyPrefix = "/plugin_proxy/openclash"

var _ fs.FS = webuiFS

type App struct {
	DataDir    string
	InstallDir string
	APIAddr    string
	CorePort   int
	PortFile   string
	Core       *Core
	Store      *Store
	Log        *log.Logger
	Started    time.Time
	coreProxy  http.Handler
	apiMux     http.Handler
	mxdFS      fs.FS
	yacdFS     fs.FS
}

func main() {
	showVersion := flag.Bool("version", false, "print engine version and exit")
	dataDir := flag.String("data-dir", "", "data directory (config.yaml / subscriptions / logs)")
	installDir := flag.String("install-dir", "", "plugin install directory (bin/mihomo)")
	apiAddr := flag.String("api", "127.0.0.1:19091", "management API listen address")
	corePort := flag.Int("core-port", 9090, "mihomo external-controller port")
	coreBin := flag.String("core-bin", "", "mihomo binary (default: <install-dir>/bin/mihomo)")
	portFile := flag.String("port-file", "/tmp/iktmp/plugin_web/openclash", "plugin_proxy port file")
	noCore := flag.Bool("no-core", false, "do not start mihomo (debug/testing only)")
	flag.Parse()

	if *showVersion {
		fmt.Println(Version)
		return
	}

	dd := *dataDir
	if dd == "" {
		dd = "./data"
	}
	if err := os.MkdirAll(filepath.Join(dd, "logs"), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir data dir:", err)
		os.Exit(1)
	}
	cb := *coreBin
	if cb == "" {
		cb = filepath.Join(*installDir, "bin", "mihomo")
	}

	lf, err := os.OpenFile(filepath.Join(dd, "logs", "engine.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open engine log:", err)
		os.Exit(1)
	}
	defer lf.Close()
	logger := log.New(io.MultiWriter(os.Stdout, lf), "[openclash] ", log.LstdFlags)

	store := NewStore(filepath.Join(dd, "subscriptions.json"), filepath.Join(dd, "settings.json"))
	if err := store.Load(); err != nil {
		logger.Printf("store load: %v (using defaults)", err)
	}
	core := NewCore(cb, dd, *corePort, logger)
	if err := core.EnsureConfig(); err != nil {
		logger.Printf("ensure config: %v", err)
	}

	app := &App{
		DataDir:    dd,
		InstallDir: *installDir,
		APIAddr:    *apiAddr,
		CorePort:   *corePort,
		PortFile:   *portFile,
		Core:       core,
		Store:      store,
		Log:        logger,
		Started:    time.Now(),
	}
	app.mxdFS, _ = fs.Sub(webuiFS, "webui/mxd")
	app.yacdFS, _ = fs.Sub(webuiFS, "webui/yacd")
	app.initHandlers()

	if !*noCore {
		if err := core.Start(); err != nil {
			logger.Printf("mihomo start failed (management API still up): %v", err)
		} else {
			logger.Printf("mihomo started: %s", core.CtrlAddr)
		}
	} else {
		logger.Printf("no-core mode: mihomo not started")
	}

	if err := app.writePortFile(); err != nil {
		logger.Printf("write port file: %v", err)
	}

	srv := &http.Server{Addr: *apiAddr, Handler: app, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		logger.Printf("management API listening on %s (dashboards at %s/ui/ and %s/yacd/)", *apiAddr, proxyPrefix, proxyPrefix)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Printf("http server: %v", err)
		}
	}()

	// 定时订阅更新
	go app.autoUpdateLoop()

	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for s := range sig {
		if s == syscall.SIGHUP {
			logger.Printf("SIGHUP: reload mihomo config")
			if err := app.Core.Reload(); err != nil {
				logger.Printf("reload: %v", err)
			}
			continue
		}
		logger.Printf("signal %v: shutting down", s)
		break
	}
	signal.Stop(sig)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	app.Core.Stop()
	app.removePortFile()
	logger.Printf("stopped")
}

func (a *App) writePortFile() error {
	_, port, err := net.SplitHostPort(a.APIAddr)
	if err != nil {
		return err
	}
	if a.PortFile == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a.PortFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(a.PortFile, []byte(strings.TrimSpace(port)+"\n"), 0o644)
}

func (a *App) removePortFile() {
	if a.PortFile != "" {
		_ = os.Remove(a.PortFile)
	}
}
