# FIX-REPORT — openclash 开机自启动关闭后仍自动启动（全量插件生命周期核查）

- **日期**：2026-12-02
- **指令**：admin「还有些插件的比如 openclash 的开机自启动关闭后还是一样会自动服务启动，其他插件可能也有类似问题」
- **执行**：运维开发
- **交付版本**：openclash **v1.0.12**（与本仓此前已验证未发布的 v1.0.12 工作线合并发布）

## 1. 结论先行

全量 31 个插件核查完毕：**只有 openclash 一个「关了自启仍启动」**，已修。
其余分两类：16 个 boot 行为正确（无标志不启动 / 有标志启动）；14 个根本没有开机自启开关，
其开机行为由别的标志控制或压根不自启，不属于本次症状。

## 2. 根因

固件 `usr/ikuai/script/init_plugins.sh` 的 `boot()` 对已装插件只做一件事：

```sh
for script in "$EXT_PLUGIN_INSTALL_DIR"/*/install.sh; do
    chmod +x $script
    $script boot
done
```

即**开机的唯一拉起入口是 `install.sh boot`**；固件 `monitor_process.sh` / rc 无插件 watchdog 自动拉起。

openclash `service.sh` 本身没问题：`set_auto_start()` 写 `$DATA_DIR/autostart`、
`__show_data()` 读同一个文件（`DATA_DIR=$EXT_PLUGIN_CONFIG_DIR/openclash`），读写路径一致，
`show()` 也不拉起引擎。缺的是 **install.sh 里没有这个标志的消费者**：

```sh
# 旧版 install()：不区分类型，无条件 start
/usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
/usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1   # boot 也走这里
```

所以关掉开关只删了 `autostart` 文件，开机时 `install.sh boot` 照样 `start` → 服务自动起来。
这正是 fakesip v1.0.2 修过的同一类缺陷，openclash 当时漏了。

## 3. 修法（`plugins/openclash/install.sh`）

- `install()` 增加 `local type="${1-boot}"`；`boot` 分支只按
  `[ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]` 拉起，未开启保持停止态。
- `new/upgrade/reinstall` 保持 BUG-2 纪律**无条件 start**，否则 autostart=0 时升级完引擎是停的，
  `/plugin_proxy` 回 502、页面首个操作抛 SyntaxError。
- 结尾分发 `install` → **`install "${1-boot}"`**：旧写法不传参，install() 里 `$1` 为空会被
  默认成 `boot`，升级被误判成开机，等于把 BUG-2 又引回来。

## 4. 验证（构建机离线实跑）

- `bash -n install.sh` / `bash -n script/service.sh`。
- Go：`go test ./... -count=1` / `go vet ./...` / `go test -race ./... -count=1` 全绿；
  引擎 `-version` = `1.0.12`、二进制内嵌 `-X main.Version=1.0.12`、`PT_INTERP=0`；
  `releasenotes` 无发布门禁禁用字符。
- **真框架 chroot 生命周期矩阵**（可写固件 rootfs 副本 + 桩 service.sh 记录 start 调用，
  复刻 `init_plugins.sh boot()` 的 `install.sh boot` 入口）：

  | 安装类型 | 无 autostart 标志 | 有 autostart 标志 |
  |---|---|---|
  | `boot` | **0 次** | 1 次 |
  | `new` | 1 次 | 1 次 |
  | `upgrade` | 1 次 | 1 次 |
  | `reinstall` | 1 次 | 1 次 |

  修复前 `boot` 是 1/1（关不掉）；修复后 0/1，且升级链不回归。
- **全量 31 插件 boot 矩阵**（同一 harness，boot 无标志 / 有标志的 start 次数）：

  | 类别 | 数量 | 插件 | 判定 |
  |---|---|---|---|
  | boot 按标志（0/1） | 16 | adguard, clash, ddnsgo, fakesip, gecoos, lucky, netfence, openp2p, reqable, runhooks, socks5, uu, vidblock, vnt, vnts, vremote | 正确 |
  | boot 无条件 start（1/1 → 修复后 0/1） | 1 | **openclash** | 本次修复 |
  | install.sh 无 start 调用、无 autostart 读写、页面无自启开关（0/0） | 14 | frpc, frps, linkease, mds, npc, nps, pppoe-scan, smartdns, socat, socks5-extapi, syslog, tailscale, vlmcsd, zerotier | 非本症状 |

  修复后异常列表只剩那 14 个 0/0，无任何「关不掉」。
- **相邻缺陷（本轮未改，如实标注）**：那 16 个「正确」插件的 `install()` 多数不区分
  `boot` 与其它类型，即 `new/upgrade/reinstall` 也按 autostart 标志 → autostart=0 时升级完
  引擎不启动（技能里记录的 BUG-2 反例）。方向与本次症状相反，且统一修需 16 个插件
  bump 版本，超出本轮范围，是否统一收敛由 admin 定。
- **手机适配收口**：上一题的补验完成——fakesip v1.0.2（0756 出包后改的页面）在真 375px
  视口下 `innerWidth=375`、viewport/共享 CSS 命中、actions 行 `flex-wrap:wrap`、
  开机自启复选框可见且不撑屏、切换后仍 0 溢出、状态表 `right=332`；全量 32 页
  `375px` 命中 32/32、横向溢出 0/32。「3 列 vs 2 列」此前已裁定为适配器按轨道数
  收拢的设计行为，非缺陷、无需改码。

## 5. 发布链

见文末「发布复核」补录。

## 6. 边界（如实标注）

- **真机未验**：本轮未连设备、未刷机、未重启、未动设备上的 openclash 安装。
  构建机 PASS ≠ 真机签收；「关掉自启 → 重启 → 引擎保持停止」的唯一端到端 oracle 是
  真机重启 A/B，按既有口径挂账交测试。
- 本版 openclash v1.0.12 同时包含此前已验证但未发布的 v1.0.12 工作线
  （BUG-OC1011-1：`service.sh` self-locate 在 ikcommon source 场景下把 INSTALL_DIR 推成
  根目录，导致 transparent.sh 500），本轮只新增 install.sh 生命周期修复与 releasenotes 说明，
  未改那条工作线的 go/main.go / bins / service.sh。
- 14 个插件没有「开机自启」选项：若要求与其它插件完全一致地补上开关，是独立任务，
  需逐个补 service.sh 动作 + 页面控件 + install.sh 消费者并 bump 版本，本轮未做。
- 不擅自改动或提交其它并行工作线的文件；本轮提交清单见 git log。
