package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Version 由构建脚本通过 -ldflags "-X main.Version=<metadata.version>" 注入。
var Version = "dev"

func logf(format string, args ...any) {
	log.Printf(format, args...)
}

func main() {
	log.SetFlags(log.LstdFlags)
	var (
		apiAddr     = flag.String("listen-api", "127.0.0.1:19093", "管理 API 监听地址(仅回环，页面经固件同源代理访问)")
		pubAddr     = flag.String("listen-public", "", "TVBox 客户端访问监听地址(如 192.168.9.1:19093)")
		dataDir     = flag.String("data-dir", "/tmp/tvboxd", "数据目录(来源目录/状态/缓存)")
		portFile    = flag.String("port-file", "", "固件插件代理端口文件")
		pidFile     = flag.String("pid-file", "", "PID 文件")
		logFile     = flag.String("log-file", "", "日志文件(供 /api/logs 读取)")
		refreshOnce = flag.Bool("refresh-once", false, "立即同步刷新一次来源目录后退出(生成种子目录)")
		showVersion = flag.Bool("version", false, "打印版本号")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println(Version)
		return
	}

	if *refreshOnce {
		cat, err := NewCatalog(*dataDir, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "初始化目录失败:", err)
			os.Exit(1)
		}
		cat.RefreshBlocking()
		sn := cat.Snapshot()
		b, _ := json.MarshalIndent(map[string]any{
			"updatedAt": sn.LastUpdated, "lastError": sn.LastErr,
			"lastRefreshResult": sn.State.LastRefreshResult,
			"activeVod":         sn.State.ActiveVod, "activeLive": sn.State.ActiveLive,
			"sources": len(sn.Sources),
		}, "", " ")
		fmt.Println(string(b))
		return
	}

	_, apiPortStr, err := net.SplitHostPort(*apiAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "-listen-api 地址非法:", err)
		os.Exit(1)
	}
	apiPort, err := strconv.Atoi(apiPortStr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "-listen-api 端口非法")
		os.Exit(1)
	}

	publicHost := "127.0.0.1"
	if *pubAddr != "" {
		h, p, err := net.SplitHostPort(*pubAddr)
		if err == nil && p != "" {
			if h != "" {
				publicHost = h
			}
		}
	}

	engine := &Engine{
		version:    Version,
		dataDir:    *dataDir,
		logFile:    *logFile,
		cache:      newLiveVodCache(),
		bindAddr:   publicHost,
		port:       apiPort,
		publicBase: "http://" + net.JoinHostPort(publicHost, strconv.Itoa(apiPort)),
		startedAt:  time.Now(),
	}
	cat, err := NewCatalog(*dataDir, engine.cache.Clear)
	if err != nil {
		fmt.Fprintln(os.Stderr, "初始化目录失败:", err)
		os.Exit(1)
	}
	engine.cat = cat

	logf("tvboxd %s 启动: api=%s public=%s data=%s", Version, *apiAddr, *pubAddr, *dataDir)

	lnAPI, err := net.Listen("tcp", *apiAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "管理端口监听失败:", err)
		os.Exit(1)
	}
	var lnPub net.Listener
	if *pubAddr != "" && *pubAddr != *apiAddr {
		lnPub, err = net.Listen("tcp", *pubAddr)
		if err != nil {
			_ = lnAPI.Close()
			fmt.Fprintln(os.Stderr, "TVBox 访问端口监听失败:", err)
			os.Exit(1)
		}
	}

	if *pidFile != "" {
		_ = os.MkdirAll(filepath.Dir(*pidFile), 0o755)
		_ = os.WriteFile(*pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
	}
	if *portFile != "" {
		_ = os.MkdirAll(filepath.Dir(*portFile), 0o755)
		_ = os.WriteFile(*portFile, []byte(strconv.Itoa(apiPort)+"\n"), 0o644)
	}

	srvAPI := &http.Server{Handler: engine.apiMux(lnPub == nil)}
	srvPub := &http.Server{Handler: engine.publicMux()}
	go func() {
		if err := srvAPI.Serve(lnAPI); err != nil && err != http.ErrServerClosed {
			logf("api server 退出: %v", err)
		}
	}()
	if lnPub != nil {
		go func() {
			if err := srvPub.Serve(lnPub); err != nil && err != http.ErrServerClosed {
				logf("public server 退出: %v", err)
			}
		}()
	}

	// 后台定时检查是否需要刷新目录
	go func() {
		time.Sleep(1500 * time.Millisecond)
		for {
			if cat.RefreshDue(time.Now()) {
				if cat.StartRefresh() {
					logf("到达自动刷新周期，开始刷新来源目录")
				}
			}
			time.Sleep(20 * time.Second)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	for sig := range sigCh {
		if sig == syscall.SIGHUP {
			logf("收到 SIGHUP，触发来源目录刷新")
			if !cat.StartRefresh() {
				logf("刷新已在进行中，忽略 SIGHUP")
			}
			continue
		}
		logf("收到信号 %v，退出", sig)
		break
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srvAPI.Shutdown(ctx)
	_ = srvPub.Shutdown(ctx)
	if *pidFile != "" {
		_ = os.Remove(*pidFile)
	}
	if *portFile != "" {
		_ = os.Remove(*portFile)
	}
}
