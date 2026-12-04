package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Version 由 -ldflags "-X main.Version=x.y.z" 注入，与 metadata.json 对齐。
var Version = "dev"

func main() {
	api := flag.String("api", "127.0.0.1:19092", "管理 API 监听地址")
	cfgPath := flag.String("config", "", "配置文件路径 (JSON)")
	portFile := flag.String("port-file", "", "写回端口号供固件 /plugin_proxy 使用")
	dataDir := flag.String("data-dir", "", "数据目录 (默认取 -config 所在目录)")
	ver := flag.Bool("version", false, "打印版本后退出")
	flag.Parse()

	if *ver {
		fmt.Println("fakesip " + Version)
		return
	}

	dir := *dataDir
	if dir == "" {
		if *cfgPath != "" {
			dir = filepath.Dir(*cfgPath)
		} else {
			dir = "."
		}
	}
	if *cfgPath == "" {
		*cfgPath = filepath.Join(dir, "config.json")
	}
	_ = os.MkdirAll(dir, 0o755)

	cfg, err := LoadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fakesip: 配置加载失败: %v\n", err)
		os.Exit(1)
	}
	if err := SaveConfig(*cfgPath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "fakesip: 默认配置写入失败: %v\n", err)
		os.Exit(1)
	}

	log := NewRingLog(500)
	log.SetLevel(cfg.LogLevel)
	log.Infof("fakesip %s 启动, config=%s api=%s", Version, *cfgPath, *api)
	engine := NewEngine(cfg, log)

	// 先同步监听管理口，再初始化 AF_PACKET；监听失败时不能留下端口文件。
	ln, err := net.Listen("tcp", *api)
	if err != nil {
		log.Warnf("HTTP 监听失败: %v", err)
		fmt.Fprintf(os.Stderr, "fakesip: HTTP 监听失败: %v\n", err)
		os.Exit(1)
	}
	a := &API{engine: engine, cfgPath: *cfgPath, log: log, portFile: *portFile}
	srv := newHTTPServer(*api, a.Handler())
	if err := writePortFile(*portFile, ln.Addr().String()); err != nil {
		_ = ln.Close()
		_ = os.Remove(*portFile)
		log.Warnf("端口文件写入失败: %v", err)
		fmt.Fprintf(os.Stderr, "fakesip: 端口文件写入失败: %v\n", err)
		os.Exit(1)
	}

	if cfg.Enabled {
		if err := engine.Start(); err != nil {
			// 环境不支持 AF_PACKET 时不要退出：管理页仍可访问并看到错误。
			log.Warnf("引擎自动启动失败: %v (可在管理页手动启动/改配置)", err)
		}
	}

	httpErrCh := make(chan error, 1)
	go func() {
		httpErrCh <- srv.Serve(ln)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	var serveErr error
	stopping := false
	for !stopping {
		select {
		case err := <-httpErrCh:
			stopping = true
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				serveErr = err
				log.Warnf("HTTP 服务退出: %v", err)
			}
		case s := <-sigCh:
			if s != syscall.SIGHUP {
				stopping = true
				continue
			}
			c, err := LoadConfig(*cfgPath)
			if err != nil {
				log.Warnf("SIGHUP 重载失败: %v", err)
				continue
			}
			if err := engine.Reload(c); err != nil {
				log.Warnf("SIGHUP 重载失败: %v", err)
			} else {
				log.Infof("SIGHUP 配置重载完成")
			}
		}
	}
	signal.Stop(sigCh)

	// 先撤销代理入口并停止接收/完成 HTTP 请求，再关闭数据面，避免请求与引擎关停交错。
	if *portFile != "" {
		_ = os.Remove(*portFile)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	if err := srv.Shutdown(ctx); err != nil {
		log.Warnf("HTTP 优雅关闭失败: %v", err)
		_ = srv.Close()
	}
	cancel()
	engine.Stop()
	if serveErr != nil {
		os.Exit(1)
	}
	log.Infof("fakesip 退出")
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func writePortFile(path, addr string) error {
	if path == "" {
		return nil
	}
	port := portFromAddr(addr)
	if port <= 0 {
		return fmt.Errorf("监听地址中没有有效端口: %q", addr)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(port)+"\n"), 0o644)
}

func portFromAddr(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return 0
	}
	return n
}
