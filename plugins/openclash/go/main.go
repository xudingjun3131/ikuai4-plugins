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
	"sync"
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

// resolveInstallDir 返回引擎应使用的插件安装目录。
//   - flagVal 是 service.sh 传入的 -install-dir。有效判据: 非空、非根 "/",
//     且其下确实有 script/transparent.sh(插件目录标志)。
//   - 无效时(BUG-OC1011-1: ikcommon source 把 $0 语义弄错, 常传空或 "/"),
//     用自身可执行文件路径 <plugin>/bin/openclashd 上溯两级到插件根目录。
//
// exePath 由调用方传 os.Executable() 结果, 抽成参数便于单测注入。
func resolveInstallDir(flagVal, exePath string) string {
	if flagVal != "" && filepath.Clean(flagVal) != "/" {
		if _, err := os.Stat(filepath.Join(flagVal, "script", "transparent.sh")); err == nil {
			return flagVal
		}
	}
	if exePath == "" {
		return flagVal
	}
	if real, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = real
	}
	// <plugin>/bin/openclashd -> Dir=<plugin>/bin -> Dir=<plugin>
	candidate := filepath.Dir(filepath.Dir(exePath))
	if candidate == "" || filepath.Clean(candidate) == "/" {
		return flagVal
	}
	return candidate
}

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
	// [v1.0.30] 串行化所有配置写路径, 防止并发热载放大成多次全量解析。
	writeMu sync.Mutex
	// [v1.0.34] 自身代理启动恢复 / 手动下发 / 停机清理串行化。
	selfMu sync.Mutex
	// [v1.0.34.3] LAN 接管自动下发失败后的有限重试；人工 remove 会清除。
	takeoverMu    sync.Mutex
	takeoverRetry bool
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
	lf, err := os.OpenFile(filepath.Join(dd, "logs", "engine.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open engine log:", err)
		os.Exit(1)
	}
	defer lf.Close()
	logger := log.New(io.MultiWriter(os.Stdout, lf), "[openclash] ", log.LstdFlags)

	// [BUG-OC1011-1] service.sh 经 ikcommon source 时 $0 语义会把 -install-dir
	// 推成空或根 "/"(详见 service.sh self-locate 注释), 导致 transparentScript()
	// 拼出 /script/transparent.sh -> /api/transparent 全 500。引擎侧独立兜底:
	// install-dir 无效时, 用自身可执行文件路径 <plugin>/bin/openclashd 上溯
	// 两级得到插件安装目录(脚本在 <plugin>/script/transparent.sh)。
	exePath, _ := os.Executable()
	instDir := resolveInstallDir(*installDir, exePath)
	if instDir != *installDir {
		logger.Printf("install-dir %q 无效, 已从可执行文件回退到 %s", *installDir, instDir)
	}
	cb := *coreBin
	if cb == "" {
		cb = filepath.Join(instDir, "bin", "mihomo")
	}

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
		InstallDir: instDir,
		APIAddr:    *apiAddr,
		CorePort:   *corePort,
		PortFile:   *portFile,
		Core:       core,
		Store:      store,
		Log:        logger,
		Started:    time.Now(),
	}
	app.mxdFS, _ = fs.Sub(webuiFS, "webui/mxd")
	app.initHandlers()

	if !*noCore {
		if err := core.Start(); err != nil {
			logger.Printf("mihomo start failed (management API still up): %v", err)
		} else {
			logger.Printf("mihomo started: %s", core.CtrlAddr)
			// v1.0.17: 老配置补 DNS 监听/节点解析字段后重载；随后按落盘的
			// tun 开关重建引流（OpenWrt OpenClash 开机即下发防火墙规则）。
			app.ensureDNSDefaults()
			if err := app.Core.Reload(); err != nil {
				logger.Printf("dns defaults reload: %v", err)
			}
			go app.syncTrafficTakeover(tunEnabledFromConfig(dd))
			// v1.0.34.2: 自身代理默认关闭；只有用户明确授权后才自动恢复。
			// 每次启动都重下发，覆盖「state 还在但重启后 iptables 已清空」。
			go app.ensureSelfProxy()
		}
	} else {
		logger.Printf("no-core mode: mihomo not started")
	}

	if err := app.writePortFile(); err != nil {
		logger.Printf("write port file: %v", err)
	}

	srv := &http.Server{Addr: *apiAddr, Handler: app, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		logger.Printf("management API listening on %s (dashboard at %s/ui/)", *apiAddr, proxyPrefix)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Printf("http server: %v", err)
		}
	}()

	// 定时订阅更新
	go app.autoUpdateLoop()

	// v1.0.20: watchdog 周期 tick 交给引擎自身(框架监督的长驻进程)托管,
	// 取代 1.0.18/1.0.19 里被真机坐实没起来的 setsid 脱离常驻 monitor。
	app.startWatchdogTicker()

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
	// 引擎退出也要清 OUTPUT；否则 service stop 后内核已停，自身流量仍被劫到
	// 一个已消失的 redir 监听，表现为整台 iKuai 自身外联中断。
	_, _ = app.removeSelfProxyRuntime()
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
