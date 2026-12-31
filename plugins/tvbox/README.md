# TVBox 聚合（tvbox）

把 [tvbox.clbug.com/user.php](https://tvbox.clbug.com/user.php) 维护的点播仓库地址、直播/IPTV 地址，以及
[iptv.clbug.com](https://iptv.clbug.com/) 的全部分类直播源，统一收敛成 **一个 TVBox 入口地址**：

```
http://<路由器lan1地址>:19093/tvbox/config.json
```

在 TVBox / FongMi 的「配置地址」里只填这一条即可。插件**不会**把几百条地址一次性塞进 TVBox，
而是由插件后台维护完整目录，你在插件页里**随时切换当前生效的点播源 / 直播源**，TVBox 读到的永远是当前选中的那一条。

## 工作方式

| 路径 | 说明 |
|---|---|
| `GET /tvbox/config.json` | TVBox 入口：以当前生效点播源的配置为骨架（`sites`/`spider`/`rules`...），`spider`、`wallpaper`、`logo` 等相对引用自动补全为绝对地址；`lives` 替换为指向本机 `/tvbox/live.m3u` 的代理入口 |
| `GET /tvbox/live.m3u` | 直播代理：始终输出当前生效直播源的原始 M3U/TXT（缓存 3 分钟，上游抖动时回退旧缓存） |
| `GET /api/*` | 管理接口，只监听 `127.0.0.1:19093`，由固件 OpenResty 经 `/plugin_proxy/tvbox/*` 同源转发给插件页 |

### 源目录（自动收录 + 检测 + 刷新）

- **点播仓库**：`user.php` 整表（105 行，去掉公告/非法行）。抓回来逐个请求判定：JSON 里含 `sites` → 点播源（记录站点数）；
  含 `urls` → 多仓，自动展开子源（每个多仓最多 60 个、总计最多 400 个）并逐个检测。
- **直播源**：`iptv.clbug.com` 97 个分类 M3U（IPv4 / IPv6 / FM 广播 / 国际频道·语言 / 国际频道·分类）+ `user.php` 里判定为直播列表的条目。
- **宽容解析**：TVBox 配置里常见 `//` 注释、整行注释、BOM，统一由 `cleanJSONText` 清理后再走标准 JSON 解析；
  中文域名（如 `http://影视仓.com/`）在请求前用内置 RFC 3492 punycode 编码为 `xn--...`。
- **定时刷新**：默认每 12 小时（可在页面「同步设置」改 1~168 小时、可关闭自动刷新），启动时若从未刷新也会立即刷一轮。
  刷新在后台 goroutine 进行，16 并发，实测全量 370+ 条约 35 秒；页面 3 秒轮询进度。
- **自动兜底**：当前生效源失效/被移除时，自动切换到第一个可用点播源（优先非子源的直连配置）与第一个可用直播源（优先 IPv4 央视频道），并在刷新结果里写明切换了哪个。

### 切换语义

- 点播源切换后：TVBox 需要**重新加载配置 / 重启应用**（`sites` 来自配置）。
- 直播源切换后：TVBox **重新进入直播页**即可（`lives` 固定指向本机代理，代理每次按当前选中源输出）。
- 失效源 / 多仓父入口（无 `sites`）不允许「设为当前」，接口直接 400 并给出原因。

## 数据与运行

- 安装目录：`$EXT_PLUGIN_INSTALL_DIR/tvbox/`（`bin/tvboxd` + `html/` + `script/`）
- 数据目录：`$EXT_PLUGIN_CONFIG_DIR/tvbox/` → `sources.json`（源目录）、`state.json`（当前生效源/刷新设置）
- 日志：`$EXT_PLUGIN_LOG_DIR/tvbox.log`（页面「同步设置 → 运行日志」可取最近 100 行）
- 监听：`127.0.0.1:19093`（管理 API + 固件代理）+ `<lan1 地址>:19093`（TVBox 客户端）；公网/WAN 侧不可达。
  LAN 地址取不到时回退 `127.0.0.1`（页面会显示出来）。
- 端口文件：`/tmp/iktmp/plugin_web/tvbox`（供固件 `/plugin_proxy/tvbox/*` 反代）
- 纯 Go 静态编译（`CGO_ENABLED=0`，无 PT_INTERP），无第三方依赖，约 7MB。

## 构建

```bash
cd plugins/tvbox/go
make build        # 产出 ../bins/tvbox-x86_64，内嵌 -X main.Version=<metadata.version>
make test vet static-gate
```

重新生成内嵌种子目录（`go/seed/catalog.json`，首次启动或页面抓取失败时的兜底）：

```bash
./bins/tvbox-x86_64 -refresh-once -data-dir /tmp/tvboxseed
cp /tmp/tvboxseed/sources.json go/seed/catalog.json && make build
```

打包（在仓库根目录，参考 AGENTS.md §3.1）：

```bash
rm -rf /tmp/oneplug && mkdir -p /tmp/oneplug && cp -a plugins/tvbox /tmp/oneplug/
python3 build.py /tmp/oneplug /tmp/tvbox-out
```

## 排障

| 现象 | 处理 |
|---|---|
| 页面显示「引擎离线」 | `show` 看 `startup_log`，或看 `$EXT_PLUGIN_LOG_DIR/tvbox.log`；多为 19093 被占或二进制不可执行 |
| 点播源失效后列表里消失 | 属正常：每次刷新重新判定，失效的进「失效/未识别」标签，恢复后自动回来 |
| 某源在别的 TVBox 能用、这里判失效 | 该源需要客户端特定 UA/Cookie 或只对特定网络可达；当前统一用 `okhttp/3.15` 直连，不绕代理 |
| TVBox 填入地址后没反应 | 确认手机/电视与路由器同 LAN（入口只绑 lan1），确认插件服务运行中，`curl http://<lan1>:19093/tvbox/health` 应返回 ok |
