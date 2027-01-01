package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/GitterBois/runhooks/internal/api"
	"github.com/GitterBois/runhooks/internal/apikey"
	"github.com/GitterBois/runhooks/internal/bookmark"
	"github.com/GitterBois/runhooks/internal/breakpoint"
	"github.com/GitterBois/runhooks/internal/ca"
	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/config"
	"github.com/GitterBois/runhooks/internal/gitsync"
	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/mcp"
	"github.com/GitterBois/runhooks/internal/netcond"
	"github.com/GitterBois/runhooks/internal/protocol"
	"github.com/GitterBois/runhooks/internal/proxy"
	"github.com/GitterBois/runhooks/internal/report"
	"github.com/GitterBois/runhooks/internal/rest"
	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/script"
	"github.com/GitterBois/runhooks/internal/session"
	"github.com/GitterBois/runhooks/internal/store"
	"github.com/GitterBois/runhooks/internal/subscription"
)

type App struct {
	cfg       config.Config
	log       *slog.Logger
	auth      *ca.Authority
	sink      *store.Store
	history   *store.History
	eng       *proxy.Engine
	rules     *rules.Chain
	script    *script.Runner
	gallery   *script.Gallery
	bp        *breakpoint.Manager
	rest      *rest.Service
	sessions  *session.Store
	bookmarks *bookmark.Store
	report    *report.Server
	netcond   *netcond.Cond
	mcp       *mcp.Server
	rev       *proxy.ReverseManager
	apiSrv    *http.Server
	lanSrv    *http.Server
	pxSrv     *http.Server
	mediaSrv  *http.Server
	scope     *proxy.ScopeStore
	subs      *subscription.Manager
	metrics   *api.Metrics
	keys      *apikey.Store
	wg        sync.WaitGroup
	errCh     chan error
}

func New(cfg config.Config, log *slog.Logger, version string) (*App, error) {
	if log == nil {
		log = slog.Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	auth, err := ca.Load(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: ca: %w", err)
	}
	sink := store.New(cfg.MaxFlows)
	// 「只代理 / 记录」持久化：缺省只代理，转发与规则/脚本改写继续，
	// 只有用户为流量分析显式开启记录时才保留新增会话。
	pauseStore, err := capture.NewPauseStore(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: capture mode: %w", err)
	}
	sink.SetCapturePausedPersistence(pauseStore.Set)
	sink.SetCapturePaused(pauseStore.Paused())
	// [perf-opt P0-a] 稳态内存封顶，覆盖默认 5000×2MiB 的 OOM 风险。
	sink.SetByteBudget(cfg.MaxStoreBytes)
	hist, err := store.NewHistory(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: history: %w", err)
	}
	sink.SetHistory(hist)

	chain, err := rules.NewChain(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: rules: %w", err)
	}
	// 规则默认全部停用；后续 groupsSources.Apply 仅启用被启用需求组选中的 ID。
	if err := chain.SetActiveRules(nil); err != nil {
		return nil, fmt.Errorf("app: rules activation: %w", err)
	}
	scr, err := script.NewRunner(cfg.DataDir, cfg.ScriptTimeout)
	if err != nil {
		return nil, fmt.Errorf("app: script: %w", err)
	}
	gallery := script.NewGallery(scr.Dir())
	bp := breakpoint.NewManager(cfg.BPMax, cfg.BPTimeout)
	restSvc, err := rest.NewService(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: rest: %w", err)
	}
	sess, err := session.NewStore(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: session: %w", err)
	}
	bmarks, err := bookmark.NewStore(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: bookmark: %w", err)
	}
	rep := report.New(sink, cfg.ReportToken)
	nc := netcond.New()
	capturePolicy, err := capture.NewPolicy(cfg.DataDir, cfg.DevicesFile, chain)
	if err != nil {
		return nil, fmt.Errorf("app: capture policy: %w", err)
	}
	// [devices-source] 设备清单的唯一权威来源是 capture policy；任何策略变更
	// (需求组下发 / 直接 PUT / 启动重放) 都广播一次，前端据此重拉 /api/devices。
	capturePolicy.SetOnConfigChange(func() {
		sink.Publish(store.Event{Type: store.EventDevicesChanged})
	})

	// [protocol-platform] 原生协议注册表 + 通用 crypto + 会话密钥仓库 + 流处理层
	pkeys := protocol.NewKeyStore(cfg.DataDir)
	preg := protocol.NewRegistry()
	preg.Register(protocol.NewUPMHandler())
	pstreams := protocol.NewStreamRegistry()
	pquic := protocol.NewQUICRegistry()
	ptext := protocol.NewExtensionRegistry()
	pdp := protocol.NewDataPlane(cfg.DataDir, pstreams, pquic)
	if err := pdp.Start(); err != nil {
		log.Warn("protocol dataplane start", "err", err)
	}
	specDir := filepath.Join(cfg.DataDir, "protocol", "specs")
	if _, err := protocol.LoadSpecs(specDir, preg, pkeys, ptext); err != nil {
		log.Warn("protocol: load specs", "err", err)
	}
	pman := protocol.NewManager(cfg.DataDir, preg, pkeys, pstreams, pquic, ptext, pdp)

	scope := proxy.NewScopeStore(cfg.ScopeFile, filepath.Join(cfg.DataDir, "geoip.csv"))
	eng, err := proxy.NewEngine(proxy.EngineConfig{
		Scope:     scope,
		Authority: auth,
		Sink:      sink,
		MaxBody:   cfg.MaxBody,
		Hooks: proxy.HookSlots{
			Native:     protocol.NewProxyHooks(preg),
			Rules:      chain,
			Script:     scr,
			Breakpoint: bp,
		},
		Policy:     chain,
		Attributor: capturePolicy,
		// [bypass-upstream] 透明 bypass 出境交给本机 OpenClash socks5(若在跑),
		// 由它分流(国内直连/国外代理), 解决引擎本机直连境外超时。OpenClash 不在
		// 或端口不可达时返回 nil, bypass 回退引擎直连(历史行为)。
		BypassDial: proxy.DiscoverBypassUpstream(func(f string, a ...any) {
			log.Info(fmt.Sprintf(f, a...))
		}),
	})
	if err != nil {
		return nil, fmt.Errorf("app: proxy: %w", err)
	}
	rev := proxy.NewReverseManager(log)
	reloadReverse := func() {
		var specs []proxy.ReverseSpec
		for _, r := range chain.ReverseProxies() {
			if r.ReverseProxy != nil {
				specs = append(specs, proxy.ReverseSpec{
					Listen: r.ReverseProxy.Listen,
					Target: r.ReverseProxy.Target,
				})
			}
		}
		if err := rev.Apply(specs); err != nil {
			log.Warn("reverse_proxy", "err", err)
		}
	}
	reloadReverse()

	// [subscription] 规则订阅: QuanX/Surge/纯列表 → scope.sub.json + rules.sub.json + scripts/sub-*.js
	subs, err := subscription.NewManager(cfg.DataDir, scope, chain, gallery, log)
	if err != nil {
		return nil, fmt.Errorf("app: subscription: %w", err)
	}
	// 订阅产物默认不进入流量路径；groups.NewStore 启动重放后再激活被启用组引用的订阅。
	if err := subs.SetActiveSubscriptions(nil); err != nil {
		return nil, fmt.Errorf("app: subscription activation: %w", err)
	}
	capturePolicy.SetSubscriptionMatcher(subs)
	// 前置声明: reloadScripts 定义在 mcp 构造之后, 闭包经变量解环。
	var reloadScriptsFn func()
	subs.OnRulesChanged = func() {
		eng.SetRulesSlot(chain)
		eng.SetPolicy(chain)
		reloadReverse()
	}
	subs.OnScopeChanged = func() {
		scope.Reload()
	}
	reloadScripts := func() {
		if err := scr.Reload(); err != nil {
			log.Error("reload scripts", "err", err)
			return
		}
		eng.SetScriptSlot(scr)
	}
	subs.OnScriptsChanged = reloadScripts
	reloadScriptsFn = reloadScripts
	// NewManager 在回调注册前已重建订阅产物；启动时主动重载内存态，
	// 否则重启后页面能看到订阅，但 scope/scripts 仍可能是启动前的旧内容。
	subs.OnScopeChanged()
	reloadScripts()

	// [v1.7.2.31] 需求组 store 必须在 mcp.New 之前创建: MCP 的需求组工具
	// (list/get/create/update/delete + 域名增删 + 启停) 需要持有 *groups.Store。
	// [groups v1.6] 启动时把已勾选的组重新合并成抓包条件下发,
	// 避免引擎重启后条件停留在内存旧值。
	groupsStore, err := groups.NewStore(cfg.DataDir, &groupsSources{
		chain: chain, gallery: gallery, runner: scr, subs: subs, capture: capturePolicy,
		scope: scope,
		// [v1.7.2.2] 需求组设备同步到引流层: -devices-file 就是外壳 devices.json;
		// rules_on 标记与它同目录, 删除后由外壳 watchdog 幂等重建 iptables。
		devicesPath: cfg.DevicesFile,
		rulesFlagPath: func() string {
			if cfg.DevicesFile == "" {
				return ""
			}
			return filepath.Join(filepath.Dir(cfg.DevicesFile), "rules_on")
		}(),
	})
	if err != nil {
		return nil, fmt.Errorf("app: groups: %w", err)
	}

	// [v1.7.2.34] 需求组自定义脚本与公共脚本库分离: 把各组 custom_scripts
	// (含旧版 grp- 前缀脚本)从公共 scripts/ 顶层迁入 scripts/.groups/<groupID>/，
	// 规则库/公共列表/其它需求组不再可见, 运行时仍由 Runner 一并加载执行。
	migratedScripts := 0
	for _, g := range groupsStore.List() {
		names := append([]string{}, g.CustomScripts...)
		for _, n := range g.Scripts {
			if strings.HasPrefix(n, "grp-") {
				names = append(names, n)
			}
		}
		if moved := gallery.MigrateOwnedToPrivate(g.ID, names); len(moved) > 0 {
			migratedScripts += len(moved)
			log.Info("group scripts migrated to private dir", "group", g.Name, "count", len(moved))
		}
	}
	if migratedScripts > 0 {
		reloadScripts()
	}

	// [v1.7.2.32] 需求组从 Git 仓库同步: 配置 + 账本落在 <dataDir>/git-sync/,
	// 同步写入脚本后经 reloadScripts 热重载(引擎 slot 同步), 组变更经
	// groups.Store.Update/Create/Delete 内部 applyLocked 立即生效。
	// [v1.7.2.38] 双向同步: 组 rules.json 的自定义规则定义导入规则库(chain),
	// 变更后经 onRulesChange 热更新引擎规则 slot。
	gitSyncSvc, err := gitsync.NewService(cfg.DataDir, groupsStore, gallery, chain, reloadScripts, func() {
		eng.SetRulesSlot(chain)
		eng.SetPolicy(chain)
		reloadReverse()
	}, log)
	if err != nil {
		return nil, fmt.Errorf("app: groups git sync: %w", err)
	}

	// [v1.7.2.31] mcp 构造挪到 groupsStore 之后, 以便把需求组 store 交给 MCP
	// 的需求组工具(此前 mcp.New 在前、groupsStore 在后, Deps 里根本拿不到)。
	mcpSrv := mcp.New(mcp.Deps{
		Store: sink, REST: restSvc, Rules: chain,
		Capture: capturePolicy, Subs: subs, Version: version,
		Scripts: gallery, Groups: groupsStore, GitSync: gitSyncSvc, Protocol: pman,
		OnRulesChange: func() {
			eng.SetRulesSlot(chain)
			eng.SetPolicy(chain)
			reloadReverse()
		},
		OnScriptChange: func() {
			if reloadScriptsFn != nil {
				reloadScriptsFn()
			}
		},
	})

	a := &App{
		cfg:       cfg,
		log:       log,
		auth:      auth,
		sink:      sink,
		history:   hist,
		eng:       eng,
		rules:     chain,
		script:    scr,
		gallery:   gallery,
		bp:        bp,
		rest:      restSvc,
		sessions:  sess,
		bookmarks: bmarks,
		report:    rep,
		netcond:   nc,
		mcp:       mcpSrv,
		rev:       rev,
		scope:     scope,
		subs:      subs,
		pxSrv:     eng.NewServer(cfg.ProxyAddr),
		errCh:     make(chan error, 2),
	}
	met := api.NewMetrics(version, cfg.DataDir, sink)
	met.Start()
	a.metrics = met

	// [apikey] v1.1.49.9: key store + LAN control-plane listener (strict
	// key auth) — MCP/REST reachable from LAN for AI clients.
	keysStore, err := apikey.NewStore(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("app: api keys: %w", err)
	}
	a.keys = keysStore

	apiDeps := api.Deps{
		Version:   version,
		DataDir:   cfg.DataDir,
		ProxyAddr: cfg.ProxyAddr,
		Store:     sink,
		RootPEM:   auth.RootPEM,
		Rules:     chain,
		OnRulesChange: func() {
			eng.SetRulesSlot(chain)
			eng.SetPolicy(chain)
			reloadReverse()
		},
		Breakpoints:    bp,
		ScriptRunner:   scr,
		REST:           restSvc,
		Scripts:        gallery,
		OnScriptChange: reloadScripts,
		Sessions:       sess,
		Bookmarks:      bmarks,
		Report:         rep,
		NetCond:        nc,
		MCP:            mcpSrv,
		Subs:           subs,
		Metrics:        met,
		Capture:        capturePolicy,
		Keys:           keysStore,
		Groups:         groupsStore,
		GitSync:        gitSyncSvc,
		Protocol:       pman,
	}
	a.apiSrv = api.NewServer(cfg.APIAddr, apiDeps)
	if cfg.APILanAddr != "" {
		a.lanSrv = api.NewLanServer(cfg.APILanAddr, apiDeps)
	}
	if cfg.MediaAddr != "" {
		a.mediaSrv = api.NewMediaServer(cfg.MediaAddr, cfg.DataDir)
	}
	return a, nil
}

func (a *App) Store() *store.Store      { return a.sink }
func (a *App) Authority() *ca.Authority { return a.auth }

func (a *App) MCPServer() *mcp.Server { return a.mcp }

// ReloadScope SIGHUP 热重载域名拦截范围（抓包不中断）。
func (a *App) ReloadScope() {
	if a.scope != nil {
		a.scope.Reload()
		a.log.Info("scope reloaded")
	}
}

func (a *App) Start() {
	if a.subs != nil {
		a.subs.Start() // 订阅自动更新调度(每分钟 tick, 到期才拉)
	}
	start := func(name string, srv *http.Server) {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.log.Info("listen", "server", name, "addr", srv.Addr)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				a.errCh <- fmt.Errorf("%s: %w", name, err)
			}
		}()
	}
	start("api", a.apiSrv)
	if a.lanSrv != nil {
		// [apikey] LAN 控制 API: 严格 API Key 门禁(lanKeyAuth), 供 AI
		// 客户端远程调 MCP/REST 维护规则/订阅/脚本。
		start("api-lan", a.lanSrv)
	}
	if a.mediaSrv != nil {
		start("media", a.mediaSrv)
	}
	// 显式代理监听常开: 设备手动设代理 router:18080 也能被抓(不动 iptables)
	start("proxy", a.pxSrv)
	if a.cfg.Transparent {
		// 透明监听: iptables REDIRECT 的目标(按设备 MAC 精确引流, 见插件 service.sh)
		tAddr := a.cfg.TransparentAddr
		if tAddr == "" {
			tAddr = a.cfg.ProxyAddr
		}
		host, _, err := net.SplitHostPort(tAddr)
		if err != nil {
			a.errCh <- fmt.Errorf("transparent: %w", err)
			return
		}
		if host == "127.0.0.1" || host == "localhost" {
			// 127.0.0.1:PORT → 0.0.0.0:PORT(透明监听必须对外)
			_, p, _ := net.SplitHostPort(tAddr)
			tAddr = net.JoinHostPort("0.0.0.0", p)
		}
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.log.Info("listen", "server", "proxy-transparent", "addr", tAddr)
			if err := a.eng.StartTransparent(tAddr); err != nil {
				a.errCh <- fmt.Errorf("proxy-transparent: %w", err)
			}
		}()
	}
}

func (a *App) Wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	case err := <-a.errCh:
		return err
	}
}

func (a *App) Shutdown(timeout time.Duration) {
	if a.metrics != nil {
		a.metrics.Stop()
	}
	if a.subs != nil {
		a.subs.Stop()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := a.apiSrv.Shutdown(ctx); err != nil {
		a.log.Error("api shutdown", "err", err)
	}
	if a.lanSrv != nil {
		if err := a.lanSrv.Shutdown(ctx); err != nil {
			a.log.Error("api-lan shutdown", "err", err)
		}
	}
	if a.mediaSrv != nil {
		if err := a.mediaSrv.Shutdown(ctx); err != nil {
			a.log.Error("media shutdown", "err", err)
		}
	}
	if err := a.pxSrv.Shutdown(ctx); err != nil {
		a.log.Error("proxy shutdown", "err", err)
	}
	if a.rev != nil {
		a.rev.Stop(ctx)
	}
	a.wg.Wait()
	a.log.Info("stopped")
}
