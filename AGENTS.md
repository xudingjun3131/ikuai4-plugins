# AGENTS.md — iKuai4 插件仓库适配与打包要点

本仓库（`/opt/ikuai4-plugins`）是 iKuai OS V4 企业版加固固件的插件源，设备侧软件源
`https://xudingjun3131.github.io/ikuai4-plugins`（gh-pages 承载 plugins.json / ipk / img.tar.gz）。
配套固件仓库 `/opt/ikuai4-enterprise`（插件框架 `iKuaiPatch`、构建/核验脚本、`AGENTS.md` 主文档），
完整坑位清单在 Hermes skill `ikuai-firmware-build`（`skill_view name=ikuai-firmware-build`）——
本文件只记**插件开发/适配/打包**最常踩的部分，改插件前必读。

---

## 0. 硬约束：所有插件的监听端口只能绑 LAN 口（lan1 真实内网 IP）

> admin 2026-12-09/12-10 已定，2026-12-31 再次重申：「所有插件的端口只能在 lan 口」「不要通过这些规则去操作，只绑定 lan1 网卡 IP 即可，公网由 admin 自行 NAT/端口转发」。改任何插件前先对号入座。

- **插件自己监听的每一个端口（管理页 / API / DNS / 代理 / 内嵌内核端口，如 openclash 7890/7891/7892/7893/7874、runhooks 18080/18081/18082、adguard、mds、tvbox、netfence、fakesip、ttyd、upsnap…）只能绑定 lan1 真实内网 IP**。
  - Shell 启动的服务：用 `script/plugin_lan_bind.sh` 的 `lan_bind_addr()`（先取 lan1 逻辑口 IPv4 → bridge 成员网卡内网 IPv4 → 兜底 `127.0.0.1`）。
  - Go / 配置驱动的服务（如 openclash 的 mihomo `config.yaml`）：在 Go 侧按同一口径解析 lan1 IP（参照 `plugins/openclash/go/lanbind.go`），默认模板 + 启动迁移 + 每次配置保存 / PATCH / 订阅合并等**全部写路径**都要强制收敛。
  - **禁止 `0.0.0.0` / `[::]` / `*` / 空 host 通配**；取不到 lan1 IP 时回退 `127.0.0.1`，绝不回退 `0.0.0.0`。管理口经固件同源代理的绑 `127.0.0.1` 即可。
  - 例外：透明代理的 iptables REDIRECT/TPROXY 规则本身；但被 REDIRECT 的本地监听端口仍要按上面只绑 lan1 IP / 回环。注意 nat OUTPUT 的 REDIRECT 会把目的改成 `127.0.0.1`，nat PREROUTING 的 REDIRECT 按入接口主地址改写（桥成员口/WAN 口无匹配地址时回退 `127.0.0.1`），都不会落到只绑 lan1 IP 的监听端口；服务只绑 lan1 IP 时透明引流必须显式 `DNAT --to-destination <lan1 IP>:<port>`（见 `openclash/script/transparent.sh` 与 `openclash/script/self_proxy.sh`），TPROXY 用 `--on-ip <lan1 IP>`。
- **禁止用 iptables WAN guard（`OPENCLASH_WAN_GUARD` / `PLUGIN_LAN_GUARD` 等）当隔离手段**：admin 2026-12-10 已撤除；`plugin_lan_bind.sh` 的 `lan_guard_all()` 现在只清理旧链不再重建。旧链只要被任意一次插件安装 / 升级清掉，没绑 lan1 IP 的服务立刻裸奔到 WAN（2026-12-31 openclash 7890 暴露在 WAN 就是 TVBox 安装触发 `lan_guard_del` 清掉旧链后暴露的）。
- 新增 / 修改插件自检：`grep -rn "0\.0\.0\.0\|\[::\]\|bind-address\|ListenAndServe\|net.Listen" plugins/<name>` 确认没有面向 WAN 的通配监听；真机用 `/proc/net/tcp` / `/proc/net/tcp6` 看 LISTEN 地址是否只有 lan1 IP 或 127.0.0.1。

---

## 1. 插件结构约定

```
plugins/<name>/
├── metadata.json      # 包元数据(构建时生成 ipk 内 html/metadata.json)
├── install.sh         # 安装/开机脚本, 必须 install ${1-boot}
├── logo.png           # 128px PNG, 缺了 build.py 静默产出半包(坑: 打到 logo 才报错)
├── html/              # 页面(index.html + 静态资源), iframe 嵌入 SPA
├── script/            # service.sh 及辅助脚本(部分插件把主逻辑放 script/<name>.sh)
└── bins/ 或 bin/      # 二进制与数据文件(见 metadata 的 bin/include 字段)
```

**install.sh 契约**（框架 `__install` 装完跑 `install.sh <type>`，boot() 每次开机对每个已装插件跑 `install.sh boot`）：

```bash
#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"          # 自定位, 别信 config.sh 的路径
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json)"
chmod +x $INSTALL_DIR/script/* $INSTALL_DIR/bins/*    # 有 bins/ 的话
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
install(){
    type=$1                                            # new/upgrade/reinstall/boot
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    [ "$type" = "new" -o "$type" = "reinstall" ] && mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
    if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
        /usr/ikuai/function/plugin_$PLUGIN_NAME start || true
    fi
    return 0                                           # 不能以 [ ] && cmd 收尾(坑 89)
}
install ${1-boot}
```

- **符号链接每次 install() 都重建**（含 boot 类型）——存储路径变更后开机自愈靠这个
- **开机自启标志**：`$EXT_PLUGIN_CONFIG_DIR/<name>/autostart`，页面 set_auto_start 写、install.sh boot 读
- **install()/start() 最后一条不能是 `[ ] && cmd`**：新装时 autostart 不存在 → `[ -f ]` 返回 1 → `&&` 短路 → install() 返回 1 → 框架判"插件安装失败"（但文件已就位，重进页面又显示成功）

**service.sh 契约**（经 `/usr/ikuai/function/plugin_<name>` 符号链接被 ikcommon 调用）：

```bash
#!/bin/bash /etc/ikcommon
PLUGIN_NAME="<name>"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
```

- 动作函数名即 API action（`start`/`stop`/`show`/`set_xxx`），参数以 `key=value` 传入，函数内直接 `$key` 取值
- **start() 必须用 `start-stop-daemon -S -x <全路径/bin> -b -- <args> >/dev/null 2>&1`**：func 执行链是 `/Action/call` → `resty.shell.run()`(60s 超时) → `func_api.sh`，非 show 动作走 `Exec_Return` 的**命令替换** `$(...)`；裸 `daemon &` 会让守护进程继承管道写端 → 替换永远等不到 EOF → 60s 阻塞 → 进程下次写 stdout 吃 SIGPIPE 打死 → 端口从不监听。stdio 两个都要重定向；重定向目标必须存在（`>/dev/dell` 这类错别字直接让命令失败）
- **start() 加自检**：进程不在就 tail 日志并返回失败，不静默成功
- 页面**必须有 启动/停止 单按钮**（按状态合并：`v-if="status !== 1"` 显示启动、否则显示停止），pgstore 页面没有 start/stop，引擎只能由插件自己页面拉起

---

## 2. iKuai4 适配重要细节（踩过的坑）

### 2.1 二进制与加载器

- 固件用户态是 **uClibc**（`/lib/ld64-uClibc-1.0.40.so`），**没有 glibc loader**（`find <rootfs> -name 'ld-linux*'` 命中 0）。musl 链接的 OpenWrt 包跑不了；`go build` 默认 CGO_ENABLED=1 会链出 `PT_INTERP=/lib64/ld-linux-x86-64.so.2`——**即使纯 Go 也照样带**，必须 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-s -w"` 静态编译（-s -w 把 25MB 压到 19MB）
- **交付前门禁**：任何要进 ipk 的二进制先查 PT_INTERP，非空就静态重建。症状是 exec 报 `No such file or directory`——这个"找不到"指的是**加载器**不是二进制，重装/升级/改存储路径全部无效
- mipsle 要先 `readelf -A <bin> | grep -i float` 核对软/硬浮点（iKuai 是 soft float，下错 hardfloat 变体设备上跑不起来）
- **企业版 x64 身份所有在线下载被服务端 400 拒绝**——插件二进制必须随 ipk 发货，不能指望设备侧下载

### 2.2 文件系统与路径（storage-anchor，2026-11-17 起）

- **rootfs 是 100% 满的 RAM 盘**（`root=/dev/ram0`，仅剩 ~6MB，`/tmp` 就在 rootfs 里且没有 tmpfs）：插件的工作目录/日志/下载暂存**一律不许写 /tmp 或 rootfs**。adguard 把 11MB 二进制解压到 /tmp 必 ENOSPC → 端口从不监听；npc 日志写 /tmp/npc.log 涨爆 RAM
- **环境变量唯一来源是框架 helper `/usr/ikuai/script/plugin_env.sh`**（source 它；旧固件回退 `/etc/mnt/plugins/configs/config.sh`）。它导出的变量：
  - `EXT_PLUGIN_INSTALL_DIR` 安装目录（`<存储卷>/plugins_installed`，未设存储时 `/etc/log/plugins_installed`）
  - `EXT_PLUGIN_CONFIG_DIR` 插件配置目录（`<卷>/plugins_configs`，未设存储 `/etc/log/plugins_configs`）
  - `EXT_PLUGIN_LOG_DIR` 日志目录（`/etc/log/plugins/logs`，固定 p5）
  - `EXT_PLUGIN_IPK_DIR` ipk 目录、`EXT_PLUGIN_FW_DIR` 框架数据目录（config.sh/repos/img）
  - `EXT_PLUGIN_STORAGE_SET/PATH/DEV`、`EXT_PLUGIN_RUN_INMEM`
- **配置分区 sda3（/etc/mnt）只有 43MB，不存放任何插件安装/配置数据**（用户硬性要求）。存储卷没挂上时 `/etc/disk_user/<卷名>` 这类目录还在 sda3 上——helper 的 `__plugin_env_fs_ok` 会拒绝落在配置分区/根文件系统的路径；插件侧**不要自己判断路径，一律跟随变量**
- 大数据（GEOIP CSV、引擎 data-dir、querylog）放**安装目录同级 `.xxx`**（`upgrade_online` 会整体替换插件安装目录，放里面的缓存每次升级被冲掉；同级不受影响）；引擎只认自己 dataDir 里的文件时用 `ln -sf` 把大分区文件链进去（Go os.Open 跟随符号link）
- 迁移要做成"新位置就位后才删旧目录"；用户数据（CA 证书、设备 UUID）用 mv/cp 保留——删了重建要全部客户端重装/重新绑定
- busybox `df` 解析必须 `df -hP`/`df -kP` + `awk 'END{print $N}'`（busybox df 对长文件系统名会折行；列序 blocks used avail use% mount，$2 是 used 不是 total）

### 2.3 func 分发与 /Action/call 协议

- 链路：`/Action/call` → `webman.lua` → `ikngx.rest()`(60s 超时) → `func_api.sh` → `/etc/ikcommon` 的 `Command()`（source 脚本 + `local $@` 把 `key=value` 变局部变量 + 调动作函数）
- **只有 `show` 动作能把 stdout 带回前端**（`Show()` 包成 `{"code":0,"results":<stdout>}`）；**其余全部动作走 `Exec_Return`，成功（退出码 0）即丢弃 stdout**。所以：诊断/回显类功能必须写成 `__show_xxx()` + 前端 `action:'show', param:{TYPE:'xxx'}`（`Show()` 按 `${TYPE//,/ }` 分发 `__show_$TYPE`）；独立 action 里 echo 再多也回不来
- **动作名校验**：函数定义行必须匹配 `^[A-Za-z][A-Za-z0-9._@%]+" "\(\)`（零或多个空格），**下划线开头的函数是内部函数不可 API 直调**（`__show_*` 正因此只能经 Show 分发）
- **参数禁特殊字符**：`ikngx.lua` 的 `__rest_check_illegality_char` 禁 `' " ` $ & ; \ | 回车 空格`（TAB 在 315 静默切分、317 直接报错）。页面传 JSON 要 base64：参数名加 `_b64` 后缀，值用 `btoa(unescape(encodeURIComponent(s)))`；后端 `${!1}` base64 -d 解，无 `_b64` 时回退明文
- **响应字段映射**：4.x `/Action/call` 返回 `code/results/message`，而 3.7x 时代页面读 `Result/Data/ErrMsg`——统一在 `plugin.js` 的 AjaxPost onload 里映射（所有插件页面都加载 plugin.js，一处修全部；各插件自己的 index.html 也走这条）
- 错误提示：后端 `outputErrorLog` 产 `{code,message,errors,details}`，前端把 message+errors 用逗号连接显示

### 2.4 busybox 用户态

- **无 od/file/strings/tr/cmp**：二进制检查用 bash 变量+模式匹配（`magic=$(head -c 4 "$f")` + `case`），判 loader 用 python（构建机侧）
- `jq` 在 `/usr/sbin`；**`/etc/ikcommon` 第 5 行把 PATH 重置为 `/usr/bin:/bin:/usr/sbin:/sbin`**（不含 /usr/local/bin）——测试脚本放 /usr/local/bin 的影子替换完全不被调用
- busybox `test -nt` 不支持，"比源文件新才重解压"用标志文件或 size 判断
- `awk 'while(getline<文件)'` 在文件缺失时是 **100% CPU 死循环**（返回 -1 恒真）——全部改 `>0` 判断
- 杀测试进程用 `pgrep -f 'xxx[y]'` 括号技巧或先拿 PID 再 kill；`pkill -f '<模式>'` 会命中自己所在的命令行把自己杀掉

### 2.5 前端页面（iframe 嵌入 SPA）

- 插件页是 iframe（`/pluginStore` → `<iframe src="/plugins/<name>/index.html">`），**官方 `.setting` 的主题变量不跨 iframe**——页面必须自带背景体系（`body{background:#e9edf4}` + 白卡 8px 圆角描边阴影），引 `var(--Block_Background)` 解析为空
- **布局对齐官方 SPA 滚动语义**：`html,body{height:100%;overflow:hidden}` + `#app{height:100%;padding:16px;overflow:hidden;display:flex;flex-direction:column}` + `#app>.box{flex:1 1 0;min-height:0;overflow-y:auto;padding-left:0;padding-right:0}` + `.plugin_mgmt{min-height:0}`。16px 是官方实测值；上下留白 `#app` 8px + `.box` margin 10px = 18px（v3 灰条砍半结论，v1/v2 已废弃）
- **element.js 是部分打包，`el-tabs`/`el-tab-pane` 没注册**——多段筛选用纯 HTML+Vue 自实现 tab（flex 按钮栏 + `:class` + `v-show`），只有页面原本在用的 Element 组件才可依赖
- **02.pgstore 这个 Vue 页面对复杂响应式表达式不渲染**（`v-if` 链/`:style` 对象/`{{ method() }}` 全不渲染，加 `<tbody>` 甚至让整个 `v-else` 表格失效）——新 UI 反馈一律用原生 DOM（静态 span + AjaxPost 回调里 textContent）
- 指向"引擎未启动时必然连不上"的 iframe/链接必须门控隐藏（包进 `<template v-if="status === 1">`，含上下间距 div）
- 版面偏好：多段条件筛选一律 tab 化；已选项必须可见（tab 标签带计数 + 标签云可移除）；不要功能重复的按钮对（"添加并保存"合并）；指向"引擎未启动时必然连不上"的 iframe/链接必须门控隐藏
- 验证必须 chromium 实测（mock 服务 + 真实渲染），只看文件在不在或计算样式全对都没用

### 2.6 框架侧联动（改插件会碰到的）

- **插件管理页（02.pgstore）只列 iKuai 文件管理的卷名**（`/etc/disk_user/*`，UI 路径 `/` 即 `/etc/disk_user`）——用户要求"不能把系统存储带出来，只能是磁盘管理→文件管理里定义的名称"
- **每次改插件必须升 metadata.json 的 version**（patch +1）：pgstore 的 `compare_version` 是严格语义化比较（`v1*10000+v2*100+v3`），newversion 不大于 oldversion 就不注入升级字段、页面不渲染升级按钮。**先读当前版本再往上加**，写成比线上旧版更低的号比不升更糟
- 升级只换二进制不重启守护进程=没生效：凡改动落在二进制或二进制内嵌资源（Go 引擎内嵌 JS/HTML/证书）的插件，升级后必须 stop+start。验收顺序：upgrade_online → stop → start → 再拉一次设备端实际发出的资源逐字节核对
- `upgrade_online` 整体替换插件安装目录，但跑着的进程仍持旧代码；`stop()` 只杀 PIDFILE 里的 PID，杀不掉就直接重试 start（端口会自行释放，别判"二进制坏了"）
- 在线安装下载落 `/etc/log/plugins/import/file`（p5）；页面上传落 `/tmp/iktmp/import/file`（rootfs RAM，>6MB 必失败）——大插件引导用户走在线安装
- `__install` 用 `tar -xzf ... 2>/dev/null` 把解压错误完全静默：磁盘不足时小文件成功、末尾大文件失败，安装却显示成功。install.sh 装完自检 `bins/*` 非空，service.sh exec 前检查存在性与可执行权限，把"磁盘空间不足"和 `df` 输出直接摆给用户
- 设备 SSH 23/22 全关时，远程诊断走 Web UI（SDK `scripts/ikuai4-sdk`，登录 `pass=Base64("salt_11"+pass)`；诊断输出必须走 show(TYPE)）

---

### 2.7 插件安装通道的三条硬事实（2026-12-28 真机坐实，openclash 排障期间逐条验证）

- **「插件包解析失败(支持 .ipk/.zip)」的真实成因**：固件 `plugin_pgstore.sh` 的 `__install`
  依次探 `/etc/log/plugins/import/file`（在线下载落点）→ `/tmp/iktmp/import/file`（页面上传落点，
  rootfs RAM，>6MB 必失败），**在线安装失败后残留的坏文件会永久遮蔽后续所有安装**；
  且 `tar -xzf ... 2>/dev/null` 把解压错误全部静默。真机验证：清掉残留后，
  同一个 28MB 的 openclash 包 `upgrade_online` 直接返回 Success（此前必报解析失败）。
  设备无 shell 时怎么清 → 走下面第二条的路子。**发布前自检：报解析失败先让设备重启一次**
  （开机时 import 目录会重建），仍失败才是包本身的问题。
- **市场通道 = 设备上任意代码执行**：固件 `__install` 最后一行是
  `bash $EXT_PLUGIN_INSTALL_DIR/<name>/install.sh <type>`，且包内文件按 tar 权限位（0755）落盘。
  ⇒ 发布一个几十 KB 的「引导插件」，其 install.sh 可 wget 真正的包、整树覆盖目标插件的安装目录，
  可执行位随 tar 一起恢复。2026-12-28 就是用它把 openclash 从「文件被替换 → 丢 +x → 引擎起不来、
  plugin_proxy 全 502」救回，并把 v1.0.34.17 真正装上线的。**这是设备侧唯一可靠的抢修通道。**
- **文件管理上传会换 inode 且不带 +x**：`/Action/disk/upload`（multipart 字段名=文件名）覆盖已有
  文件后 inode 变、可执行位丢，插件的 `bin/*`、`script/*` 直接不可执行，引擎报
  「引擎二进制缺失或不可执行」，整个插件 502 且 `plugin_openclash show` 返回 code 2007。
  **不要用文件管理上传去替换插件的二进制/脚本**；要换就整包走市场通道。
  （service.sh 已加自愈 chmod 作为兜底，但兜底只在 service.sh 本身还能被执行时才有效。）
- **28MB 级大包在线安装实测可行**（openclash v1.0.34.17 全量包 28,465,014 字节）：同一份内容
  用 PAX / USTAR 两种 tar 格式、13KB~30MB 各种体积反复对照安装均成功，**体积与 tar 格式都不是瓶颈**；
  唯一复现出的失败模式就是 import 目录的残留坏文件。→ 不要因为「包大」就放弃在线安装通道。

## 3. 打包流程

### 3.1 本地构建

```bash
# 全量: 第一个参数是插件父目录(每个子目录当一个插件), 不是插件目录本身
python3 build.py plugins output
# 单插件(传 plugins/reqable 会把 html/script/bins 当成三个插件, 必错):
mkdir -p /tmp/oneplug && cp -a plugins/reqable /tmp/oneplug/ && python3 build.py /tmp/oneplug /tmp/plugbuild
```

产物在 `<output_dir>/`：`ipk/plugin-<name>[-<arch>]-v<ver>-Build<ts>.ipk`、`plugins.json`（**只含本次构建的插件**，别直接覆盖线上那份）、`img.tar.gz`。

**ipk 内清单**（缺一不可，构建后必 `tar -tzf` 核对）：`html/index.html`、`html/logo.png`、`html/metadata.json`、`script/`、`install.sh`、`bins/`（或按 metadata `bin` 映射的 `bin/`）、`include` 列表里的文件。

**metadata.json 字段**：`name`（目录名即插件名）、`alias`（页面中文名）、`manufacturer`、`version`、`type`（external/internal）、`description`、`releasenotes`、`arch`（`["x86_64"]`/`["arm64"]`/`["mipsle"]`/`["all"]`）、`bin`（arch → 文件映射）、`include`（额外打包路径）、`compatibility`、`upgradetype`。

> ⚠️ **`name` 是设备侧主键，不是产品名，禁止因「品牌改名 / 大小写规范化」改动**：必须与 `plugins/<目录名>/` 及**设备已装版本**的字面值逐字节一致（大小写敏感）。改它等于切断设备升级链（已装项匹配不到在线清单 → 无 `newversion`、无升级按钮），详见文末「插件标识大小写」章节。改中文名/品牌只动 `alias`、`description`、WebUI 标题。

**改插件的标准动作**：改 `plugins/<name>/` 源码 → metadata.json version +1（assert 新号 > 旧号）→ 本地 build.py 验证打包 → 提交推送（CI 发布）→ 设备 updateSoftwareSouce → 升级。

### 3.2 发布（CI → GitHub Pages）

`.github/workflows/build-and-deploy.yml`：push 到 `main` 且 paths 命中 `plugins/**` 或 `build.py` 时触发——`python build.py plugins build` 构建**全部**插件 → 拉 GEOIP 数据（jsdelivr 镜像，设备从同一 CDN 取必然可达）→ `peaceiris/actions-gh-pages` 把 `build/` 推到 `gh-pages` → Pages 站点提供 `plugins.json` + `ipk/` + `geoip/`。**全程不经过 GitHub Release**。

**验收链路四步**（全过才算真发布）：push → 轮询 `actions/runs` 到 `completed|success` → 轮询线上 `plugins.json` 确认 version/build 已变 → **下载线上那个 .ipk 解出改动文件 grep 关键行**。别信版本号——页面显示的版本来自 plugins.json，与包内实际内容可能不一致。

**发布成功但设备看不到新版本时的排查顺序**：① Pages 有 `cache-control: max-age=600`（10 分钟 CDN 缓存），等 10 分钟或先点一次「更新软件源」；② 设备 `updateSoftwareSouce` 是 `wget -qO-` 实时拉、不读本地 HTTP 缓存，URL 没错时点一次就该生效；③ **URL 没错才是前提**——设备 repos.json 跨固件版本残留（固件升级不刷 p3），先看「软件源管理」里那条源的 URL 是不是 `https://xudingjun3131.github.io/ikuai4-plugins`；④ 别把"设备没显示"轻易归因成 CDN 缓存——先证实发布链路四步

### 3.2.1 线上只保留最新版（硬约束，2026-12-31 起）

**GitHub Pages / `gh-pages` 上永远只保留「最新一次构建」这一份产物，不保留任何历史版本的 ipk。**

- `gh-pages` 必须是**单提交（orphan）**：CI 用 `peaceiris/actions-gh-pages` 且 **`force_orphan: true` 不可删、不可改 false**。
  每次发布整棵树覆盖，旧 ipk 不进历史。手动触发 Pages 重建也要用 orphan（或直接等 CI），**禁止对 `gh-pages` 做普通追加提交/合并**。
- 发版后核对：`git rev-list --count origin/gh-pages` 应为 1（临时触发提交只会多 1 个空提交），
  `git ls-tree -r origin/gh-pages` 里 `ipk/` 只应有当前版本那一批文件。
- 仓库体积红线：GitHub 单仓建议 <1GB、硬顶 2GB；`api.github.com/repos/<owner>/<repo>` 的 `size` 字段（KB）一旦异常上涨立刻查，
  **别等 pre-receive 报 `Repository is above its size quota`**——那时连删体积的 force-push 都会被拒，只剩删仓/工单两条路。
- `main` 同样不要屯大二进制：`plugins/*/bins/`、`output/img.tar.gz` 这类产物反复提交也会把历史撑爆（`main` 历史曾达 741MB）。
  改插件只提交源码 + 必须随包发布的引擎二进制，不要提交本地构建出的 ipk。
- **事故记录（2026-12-31）**：旧 `gh-pages` 曾用 `force_orphan: false`，108 次发布累积 **6,644 个唯一 ipk blob ≈ 100GB**，
  仓库 101.7GB 超配额 → 所有 push（含新分支）被 pre-receive 拒绝。处置：旧仓改名 `ikuai4-plugins-archive` 只读保底，
  同名新建 `ikuai4-plugins`，`main` 以单提交快照 `e071324` 推送（1,101 文件，`.git` 390MB，仅最新版），
  CI 重建 `gh-pages` 为单提交（~433MB）。新仓 `.git` 是唯一可继续 push 的 clone（`/opt/ikuai4/ikuai4-plugins-clean`）。

### 3.3 纪律

- **推送由用户执行**（仓库由其自行维护，CI 推送会触发全量重建发布）；改完先告知，本地 commit 不 push
- 本地构建会弄脏工作区：`output/img.tar.gz` 是被 git 跟踪的——提交前必须 `git checkout -- output/img.tar.gz` 并删掉 `output/ipk/`、`output/plugins.json`，只提交 `plugins/<name>/` 下的源码文件
- 本地 .ipk 只用于验内容：设备走在线安装，>6MB 的包不能走页面上传（rootfs RAM）
- **线上只留最新版**：`gh-pages` 永远单提交、`force_orphan: true`，禁止把历次 ipk 累进分支历史（见 3.2.1，已炸过一次 101.7GB）
- 用户报"我装的是最新版还是坏的"时**不要信版本号，直接下载线上那个 .ipk 验内容**：先从线上 plugins.json 读出 version/build，再 `curl -s <repo>/ipk/plugin-<name>-<arch>-v<ver>-Build<build>.ipk -o old.ipk && tar -xzOf old.ipk ./install.sh | grep -n '<关键行>'`

---

## 3.4 规则面板与脚本模板（2026-11-17 重做）

**规则面板（web/src/components/rules-panel.tsx）已从"只有 host_block"扩成完整编辑器**：12 种规则类型全部可页面增/改/停用/删——类型下拉 → 按类型动态字段表单（内容替换的查找/替换/阶段、头改写的键值对行编辑器、本地映射的状态码+文件、镜像远端 URL、上游网关、二级代理、反向代理监听+目标、访问控制 CIDR+动作、高亮颜色+标签）→ 匹配条件（域名 `*` 通配 / 路径**正则** / 方法逗号分隔）→ 保存走现有 `POST/PUT/DELETE /api/rules`（后端零改动，Save 原子写 rules.json + 热重载即时生效）。**最大坑：压缩响应**——`internal/api/display.go` 只在**显示层**解压 gzip/br/zstd，hook 层（rules/script/breakpoint）拿到的是**原始压缩字节**，明文替换匹配不上；解法是先加一条 request 阶段 header 规则把 `Accept-Encoding` 改 `identity`。

**脚本模板（internal/script/templates.go）**：goja 沙箱只注入 `flow` 对象——`flow.request.{method,url,headers,body}` / `flow.response.{status,headers,body}`，脚本定义 `function onRequest(flow){}` / `function onResponse(flow){}`，**直接改 flow 对象即生效，没有 `$done()`**；runner 对流**没有匹配过滤**，模板必须自查 URL（守卫）。QuantumultX-Rewrite（github.com/deezertidal/QuantumultX-Rewrite，277 个 rewrite conf）转换入库 10 个：Cubox/计算器HD/WallCraft/WPS/AudioMack/BedtimeFan/Emby/DayOne/Grammarly/TOKCAM。**QX→reqable 转换规则**：`$response.body`→`flow.response.body`、`$done({body})`→直接赋值、conf 里的 `^url` 匹配式→模板开头的 URL 守卫（**JS 正则字面量里的 `/` 必须转义**，否则提前终结正则）；带 `$tool`/`persistentStore`/`$prefs`/`$notify`/`require(`/sojson 混淆的脚本不可转（沙箱没有这些 API）。转换产物必须过两道验证：node 模拟沙箱跑"命中改写+未命中原样"（`/tmp/qxjs/test_templates.js` 模式）+ Go 回归测试 `Test_BundledTemplates_allValidGoja`/`Test_QXTemplates_guardBlocksNonMatching`（runner 真实执行守卫生效）。**顺修：原 3 个模板（add-header/strip-cookie/log-url）是顶层代码没包函数——runner 的 `AssertFunction(onResponse)` 取不到函数，从来就没生效过**，已全部包成函数。

### 3.5 内置规则（2026-11-17，v1.0.37）

`internal/rules/defaults.go` 的 `DefaultRules()` 返回 10 条内置规则：**请求头**禁用缓存（`Cache-Control/Pragma: no-cache` + 删 `If-None-Match`/`If-Modified-Since`，抓包不吃 304）、`Accept-Encoding: identity`、**响应头**放宽 CORS、移除 CSP/X-Frame-Options、**高亮** API（`^/api/` 蓝）/遥测（clarity、google-analytics、googletagmanager、doubleclick 红）/静态资源（灰）。**种子时机**：`NewChain` 发现 rules.json **不存在**才写入（全新 data-dir 首次启动自动有规则）；文件已存在**不覆盖**——用户删空的规则不会被开机复活；想随时找回来用规则面板「内置」按钮或 `PUT /api/rules`（整包替换）。内置规则 ID 一律 `builtin-` 前缀（面板打角标、`IsBuiltinID` 判定）。

**最大的坑：goproxy 会删 Accept-Encoding**——`RemoveProxyHeaders` 在转发前 `r.Header.Del("Accept-Encoding")`（除非 `KeepAcceptEncoding`），删完 Go `http.Transport` 发现没有该头又自动补 `gzip`，规则里设的 `identity` 被这俩联手干掉，上游永远回压缩流，「内容替换」的明文永远匹配不上。修法：`e.px.KeepAcceptEncoding = true`（没规则时客户端原始值直传，行为与之前等价；有规则时 identity 才生效）。**判据**：上游回显收到的请求头，`Accept-Encoding` 必须是 `identity` 而不是 `gzip`。

### 3.6 抓包总开关必须同时管住引擎记录层（2026-11-17，v1.0.38）

用户实踩：页面点「关闭抓包」后 proxy 还在抓、WebUI 里流量还在涨。**根因**：router 页的 `set_capture` 只撤了 iptables 透明转发规则（`iptables_del`），**引擎的记录层根本没停**——手动设了显式代理（18080）的设备流量照样进引擎照样落库，而 iptables 规则对显式代理流量毫无约束力。引擎自带的暂停能力（`PUT /api/capture {paused:true}`，store 的 `Add` 在 paused 时直接返回不存）router 页从来没调用过。**修法**：`__engine_capture()` 用 GNU wget（`/usr/bin/wget-ssl`，支持 `--method=PUT --body-data`；**不是 busybox wget**，别用 `--post-data`）调引擎 API，`set_capture` 两个分支都调；`start()` 启动后按 `$CAPTURE_FLAG` 有无对齐暂停态（引擎每次启动 paused 默认 false，不对齐的话"关了抓包再重启引擎"会静默恢复记录）。**页面三态**：`__show_data` 增加 `enginePaused`（GET /api/capture 的 `.paused`），标签显示 抓包中/已暂停(引擎)/抓包已关——总开关开着但引擎暂停时以前也显示"抓包中"，用户看着"在抓"却一条不记，和"关了还在抓"是同一类状态不透明。

### 3.7 断点全匹配失效 + 测试用例文档（2026-11-17，v1.0.39）

写测试文档时实测发现的真 bug：**断点拦截 `match.host:"*"`（全匹配）从来挂不住任何请求**——`internal/breakpoint/manager.go` 的 `hostMatch` 漏了 `*`/空 的特判，`*` 一路落到末尾 `strings.Contains(host, "*")`，host 里不可能含星号 → 恒 false → shouldHold 永假。`internal/rules/rule.go` 的同名函数一直有这条特判，breakpoint 包漏抄了。**判据**：同一种"匹配语义"在两个包里各有一份实现时，逐个对齐特判（`*`/空/`*.` 前缀）。另：断点开启后**一个流会先后挂两次**（请求阶段+响应阶段，match 不区分阶段），**每个 session 都要单独 resume**，客户端只有响应阶段放行后才收到内容——测试时只放请求阶段会看到"客户端拿到空响应"，不是 bug。

`docs/reqable-testcases.md`：18 条用例（TC-01~TC-18）覆盖引擎启停/抓包总开关真停/开关与启动对齐/三态显示/规则编辑器 12 类型/内置规则/改包再转发/压缩边界/QX 模板/原 3 模板/断点/设备选择/scope/CA/端口/数据目录 sda3/定时/暂停清空 HAR，附「已知边界（不是缺陷）」7 条与签收表。写测试文档本身就是最好的自查——本条 bug 就是写 TC-11 时实测发现的。

## 3.8 mitmproxy 插件（2026-11-17，v1.0.0）——自带 musl Python 运行时

**背景**：用户要把 mitmproxy（Python 应用）做成插件。**硬约束**：固件用户态是 uClibc，**没有 Python、没有 glibc loader、没有包管理器**（`find rootfs -name 'ld-linux*'` 命中 0，只有 `/lib/ld64-uClibc.so.0`）——PyPI wheel 直接扔上去跑不了；PyInstaller 产物链 glibc 同样起不来。

**解法（已验证）**：**自带完整 Alpine(musl) 运行时**。`apk add mitmproxy` 装进 Alpine minirootfs（Python 3.14 + mitmproxy 11 + 全部依赖），剪枝后约 100MB，整棵树进 ipk 的 `bins/runtime/`。启动用**自带的 musl 动态链接器**（`lib/ld-musl-x86_64.so.1`，static-pie、不依赖宿主任何 libc）：

```bash
exec "$B/lib/ld-musl-x86_64.so.1" --library-path "$B/lib:$B/usr/lib" \
    "$B/usr/bin/python3.14" "$B/usr/bin/mitmweb" "$@"
```

内核只认 PT_INTERP 指向的文件存在即可，显式调 loader 则完全绕开固件 libc——**与 uClibc/glibc 宿主无关**（原型在 glibc 宿主上验证：mitmweb HTTP 200 + 过代理抓到流 + 客户端收到断点改写的 body）。内存占用 RSS ~74MB。

**插件结构**（与 reqable 同构）：`script/service.sh`（start/stop/set_ports/set_auto_start/clear_flows/show&TYPE=data|ca）、`html/index.html`（状态/启停/端口/CA 同源 base64 下载/内嵌 mitmweb iframe）、`metadata.json` 用 `include:["bins/runtime"]` 打包目录树。**端口**：代理 18070 / Web 18071（页面可配，改了自动重启）。**confdir**（CA/配置/pid）落 `$EXT_PLUGIN_CONFIG_DIR/mitmproxy`——存储卷，**不落 sda3**（用户硬性要求）。

**坑**：① bundle 里的**悬空符号链接会让 build.py 崩**（`etc/mtab`→/proc/mounts、`etc/ssl1.1/cert.pem`）——打包前必须 `find . -xtype l` 清掉，否则 ipk 静默只打一半（31MB vs 102MB）；② mitmweb 有 **DNS rebind 保护**，但 LAN IP 访问放行（正则匹配 `[0-9.]+`）；③ `mitmweb` 是 console script 不是模块，入口用 `$B/usr/bin/mitmweb` 而非 `-m`；④ **ldap3/werkzeug 是硬依赖**（proxyauth addon import ldap3、werkzeug.security.safe_join），剪枝时删了会起不来；⑤ ipk 31MB >6MB，**只能在线安装**（页面上传必失败）；⑥ 启动要几秒（Python），start() 轮询 web 端口最多 15s；⑦ mitmweb API：`GET /flows`、`POST /clear`；CA 文件是 `confdir/mitmproxy-ca-cert.pem`（另有一对 `mitmproxy-ca.pem` 私钥，**严禁外发**）。

**build.py 符号链接坑（2026-11-17 真机安装时踩实，已修）**：`add_file`/`add_dir`/`get_default_permission` 都会 `open()` 源路径，**open 会跟随符号链接**。Alpine bundle 里有 330 个**绝对路径**链接（busybox applet 链接，全是 `/bin/busybox` 这种）——打包机上恰好有 `/bin/busybox` 时构建成功，换台没有的机器（GitHub CI 的 ubuntu-latest）直接 FileNotFoundError 整个构建崩。**本地绿 CI 红就是这么来的**（一度误判成 CI 超时/gh-pages 体积超限）。修法：`add_file` 把 `info.islnk()/issym()` 判断**早于** `get_default_permission`（它也要 open 读 shebang，是第二个崩点）并直接 return；`add_dir` 把目录符号链接挪进 files（os.walk 默认不跟随，链接目录原来被静默整个丢掉）；bundle 侧同步删掉全部绝对/逃逸链接（库链接全是相对的，删了不影响 .so 加载）。**教训：凡打包第三方 rootfs，先清绝对符号链接再提交。**

**真机验证（设备 192.168.9.1，2026-11-17，全部通过）**：在线安装 12s（31MB）→ start 3.3s → status=1/18070/18071/caok=1。过设备代理实测：`ifconfig.me/ip` 回显 **112.64.53.228（设备自己的公网 IP，证明流量真从设备出去）**、百度 200、**HTTPS 200（CONNECT+TLS 拦截通）**；mitmweb `/flows` 抓到 10 条；`show TYPE=ca` 返回 1564 字符 base64 PEM（字段名 **`ca_b64`**）；插件页 `GET /plugins/mitmproxy/` 200。

**真机安装的两个坑**：① `install_online` **必须传 `repo_id`**（默认仓库 id 固件种死 `5f74366d-090d-4540-a04f-d1d885f0b93f`），不传报"未找到仓库:"直接返回——SDK 裸调极易漏；② 设备侧 `www/plugins/<插件>/html/metadata.json` 若是 **0 字节**（升级 `cp -rf` 被打断的残留），`__show_data` 的 `cat` 对空文件也返回 0 → installed 数组多一个裸逗号 → **整个插件管理页 JSON.parse 失败**。现场急救：`install_online` 重装该插件（`rm -rf`+重拷即修复，reqable 实测 4.6s）；根治靠 Build202611171400 的 `[ -n "$_json" ]` 守卫。

**reqable 1.0.40/1.0.41 两个连在一起的升级链路 bug（测试 agent 验证时踩实，已修并上线）**：① **[stale-proc] 重装/升级插件不会重启引擎**——框架把新二进制拷到磁盘，但旧进程还在跑旧 inode（Linux 删运行中文件不影响已加载进程），`start()` 见到活 PID 直接 return 0 → 新功能要到重启才生效。用户/测试视角是"升级成功了但功能没变化"（实测：1.0.39 的断点全匹配修复装完后设备上仍不生效，一度被记成 FAIL）。修法：install.sh 对 new/upgrade/reinstall 三类安装先探活（`show TYPE=data | grep '"status":1'`），在跑才 stop+start，不在跑保持停止尊重用户状态；② **[stop-wait] stop() 发完 SIGTERM 立即返回**，进程退出和端口释放是异步的，紧接着 start 会 bind 失败（"引擎启动失败"，设备实踩竞态）→ 轮询等到进程真消失（≤5s）再 kill -9 兜底；③ **[ports-reread] 端口变量是脚本加载时 source 进内存的**，`set_proxy_ports` 写完 ports.conf 不重读，下面 start 用的还是旧端口（引擎重启了但还听老端口，用户视角"改端口要手动点一次启动才生效"）→ 写完立即 `. $PORTS_CONF`。**判据：凡"改启动参数"的 action，写完配置必须重读再重启；凡"升级"路径，必须处理在跑的旧进程。**

**reqable 1.0.42→1.0.43 静态链接回归（2026-11-18 设备实踩"引擎启动失败: No such file or directory"，用户反馈"这个不是修复了好几版吗"）**：v1.0.42 为修 WebUI fd 耗尽（IdleTimeout）重建引擎时用了裸 `go build`——**/opt/reqable 的 Makefile 三个构建目标全都没有 CGO_ENABLED=0**，产出 glibc 动态二进制（PT_INTERP=`/lib64/ld-linux-x86-64.so.2`）。固件只有 uClibc loader，设备 exec 时内核找不到 loader 返回 ENOENT，bash 把它报成二进制不存在——**坑 95 修过的问题被一次常规重建打回原形**（设备行号 281 与线上包 service.sh 吻合证明跑的就是最新脚本，坑 97 判据）。三道防线：① Makefile 构建目标写死 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` + `-s -w` 并附 static-gate 注释；② **build.py 加 `check_elf_interp` 硬门禁**（add_file 里查 64 位 ELF 的 PT_INTERP，含 `ld-linux` 直接中止构建并附修法；uClibc/musl 放行——mds/pppoe-scan 的 uClibc 动态链接与 mitmproxy 自带 musl runtime 不能误伤）；③ 引擎每次重建后冒烟六步（起引擎→端口监听→/api/flows 200→/ 200 且引用 assets JS→JS 响应体 grep 汉化关键词）不能省。**判据重申：设备报 No such file or directory 且行号与线上包吻合时，先解包线上 ipk 查包内二进制 PT_INTERP，不要只看仓库里的**（坑 93 同族：验发布产物不验本地）。

**mitmproxy v1.0.5→v1.0.6 启动误报连带界面变英文（2026-11-18 设备实锤）**：用户报"启动失败: mitmweb 启动异常(等了 15 秒 Web 端口没起来)，日志尾部 OpenSSL 3 legacy provider failed to load"，随后引擎实际又自己起来了，但 mitmweb 界面全是英文。根因链：mitmweb（Alpine Python 运行时）**冷启动超 15 秒** → 健康检查误报失败直接 return → 而 `__sync_web_lang` 写在成功分支里**从未执行** → 升级换 bundle 后设备上 lang.json（运行时文件）丢失 → i18n-zh.js `fetch /static/lang.json` 404 即**静默保持英文**。判据（一条 curl 定位）：index.html 有引 i18n-zh.js 且 `/static/i18n-zh.js` 返 200、仅 `/static/lang.json` 404 = 新 bundle 已装、缺的只是 lang.json（与坑 122 的"index.html 无引用=旧进程"是不同形态，注意区分）。修法三件：① **默认 `{"lang":"zh"}` 的 lang.json 随 bundle 发货**（`bins/runtime/.../web/static/lang.json` 进 ipk），升级后不依赖同步就是中文；② `__sync_web_lang` 移到启动引擎之前（只写磁盘，不需要引擎在场）；③ 健康检查 15s→60s + 失败日志 `grep -v 'legacy provider failed to load'` 过滤 Alpine 固有无害警告。**通用教训：健康检查的失败路径不能跳过任何"落盘型"收尾动作——误报+跳过=用户可见的功能缺失；等待预算按最坏冷启动估。**

## 4. 当前状态（2026-11-17）

- **28 个插件**：adguard clash ddnsgo frpc frps gecoos linkease lucky mds **mitmproxy** npc nps openp2p pppoe-scan reqable smartdns socat socks5 socks5-extapi syslog tailscale uu vidblock vlmcsd vnt vnts vremote zerotier（alist 已应用户要求下线）
- **两个自研/重型插件**：reqable（小黄鸟，Go 全静态引擎，当前 **1.0.43**，源码 `/opt/reqable`）+ **mitmproxy（1.0.6，自带 Alpine musl Python 运行时 102MB，见 3.8 节）**；设备实测双代理并行工作（reqable 18080/18081/18082，mitmproxy 18070/18071）
- **全部已完成 storage-anchor 迁移**：54 处 `source /etc/mnt/plugins/configs/config.sh` 改为框架 helper（旧固件回退），version 全 +1（adguard 2.1.7 … zerotier 1.2.2）；需搭配固件 `Build202611171200` 及以上（boot() 会自愈旧版插件的硬编码 source 行，不升级插件也能用）
- **15 个插件没有二进制**（tailscale/zerotier/openp2p/socat/linkease/vlmcsd/uu/vidblock/vremote/mds/pppoe-scan/syslog/socks5-extapi/gecoos/reqable 中部分为未完成的移植桩）——`service.sh` 引用的 `$plugin_dir/../bin/xxx` 在 ipk 里不存在，是移植桩；reqable 是自研引擎（源码 `/opt/reqable`，Go 全静态 + 汉化）
- **验证报告**：`docs/小黄鸟插件验证报告.md`（18 条用例，复验后 PASS 17 / FAIL 0 / 受限 1）；`docs/reqable-testcases.md` 为用例清单
- 固件侧插件框架的完整改动记录在 `/opt/ikuai4-enterprise/AGENTS.md`，坑位在 skill `ikuai-firmware-build`

## 插件 WebUI 零鉴权隐患修复（2026-11-18，reqable v1.0.44 / mitmproxy v1.0.7 / clash v2.2.3）

**隐患**：插件引擎 webui 原来直接绑 `0.0.0.0`，局域网内无痕窗口开 IP:端口即可看全部抓包内容/改设置——零鉴权。clash 的 ttyd（2222）更严重：**没有鉴权的 root shell 菜单**。

**修法（需固件 Build202611181800+，三插件同套）**：固件 OpenResty 加同源代理 `/plugin_proxy/<name>/`（Lua 校验 iKuai 登录会话 `sess_key` cookie 后转发到 `127.0.0.1`，无会话 GET 跳登录页/POST 返会话过期；端口文件协议 `/tmp/iktmp/plugin_web/<name>` 由插件启动写/停止删）；引擎 webui 只绑 `127.0.0.1`（直连已拒）；页面 iframe/window.open 改同源相对路径（自动带 cookie，顺带修复 HTTPS 管理页 mixed-content 拦 iframe）；service.sh 按 `BUILD_DATE` 自适应（旧固件回退直连，升级后自动收紧），show 回 `proxyReady` 标志。

**各插件适配要点**：
- reqable：Go 引擎双挂载（裸路径+前缀路径 StripPrefix）+ `X-Plugin-Proxy` 头防根路径 Location 回环；前端 Vite base + fetch/EventSource 全局包装补 `/api/` 前缀（覆盖 25 个调用点）；附带去顶部"开启抓包"按钮（与面板"继续"同功能）
- mitmproxy：app.js 17 处 fetchApi 绝对路径改相对（**WebSocket 用 `location.pathname` 构造天然兼容，不用改**）；i18n-zh.js 的 `fetch('/static/lang.json')` 必须改相对（否则经代理 404 静默变英文）；选项弹窗 89 个选项全汉化（查找加空白归一化兜底多行 help）；配置区改横线 tab
- clash：ttyd 只绑 127.0.0.1（**ttyd 客户端路径同样从 `window.location.pathname` 构造，天然兼容剥前缀，不需要 `-b`**）；页面"高级模式"改开 `/plugin_proxy/clash/`

**28 插件审计结论**：零鉴权已修=clash ttyd/reqable/mitmweb；有自带认证=adguard 3000（bcrypt，模板密码公开用户应改）、frps 面板 7001（默认 admin/admin 用户应改）、nps/lucky（各自登录体系）；其余无 webui。

## 插件 WebUI 品牌/端口串台：mitmproxy v2.0.1（2026-11-19）

**用户报告**（截图）：「这个 mitmproxy 的页面下面的 webui 变成了小黄鸟的 webui 了」——插件外壳是 Mitmproxy抓包（端口 18070/18071/18072），下面的 iframe 却显示 `Proxying / API debug - MITM / proxy RouterIP:18080 / TRAFFIC / HAR / 编写` 那套 Reqable(小黄鸟) 界面。

**根因（源码+二进制双实锤）**：v2.0.0「Python→Go 重写」实际把 `github.com/GitterBois/proxying`（Reqable/runhooks 同源的 Proxying 引擎）整个复制成 mitmproxy 的 Go 引擎（`plugins/mitmproxy/go/`，Makefile 里 `BINARY := bin/proxying`、`CMD := ./cmd/proxying`），**内嵌 Vite WebUI 没做 mitmproxy 品牌隔离**：
- `web/src/components/app-header.tsx`：`proxyHint = "RouterIP:18080"`（写死 Reqable 端口，而 mitmproxy 实际显式代理是 18070；`config.go` 的 `DefaultProxyAddr` 本来就是 18070，纯粹是前端硬编码串台）、`<h1>Proxying</h1>`、`API debug · MITM`、`proxying.har`
- `traffic-list.tsx` / `rest-panel.tsx` 残留英文 `Traffic` / `Captured traffic` / `No traffic yet` / `Load from capture` / `No collections yet`，与 metadata 承诺的「WebUI 中文原生」不符
- `internal/api/export.go` 的 HAR `Content-Disposition` 也是 `proxying.har`
- 已发布二进制 strings 实锤含 `<title>Proxying</title>` 和 `RouterIP:18080`；`web/index.html` 源码虽已改 `<title>Mitmproxy</title>`，但构建时用的 dist 是旧 proxying 的 → 必须重新 `npm run build` + 重编译 Go 引擎才会生效。
- 注意 `X-Proxying-Highlight` / `X-Proxying-Script` 等是引擎内部协议头，**不能改**（改了断功能）。

**修复（v2.0.1）**：品牌/端口/文案隔离（标题「Mitmproxy 抓包」、副标题「流量捕获 · HTTPS 解密」、代理提示 RouterIP:18070、HAR 文件名 mitmproxy.har、lang=zh-CN、英文空态中文化），`npm ci && npm run build` → 复制 dist 到 `internal/webui/dist` → `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-s -w -X main.Version=2.0.1" ./cmd/proxying` 重建内嵌 WebUI 的静态二进制替换 `bins/mitmproxy-go`。

**验证**：新二进制 PT_INTERP 段数=0（静态，uClibc 固件可执行）；字节级检查 `RouterIP:18080`/`<title>Proxying`/`proxying.har` 均为 0 次，`RouterIP:18070`/`Mitmproxy 抓包`/`mitmproxy.har` 各 1+ 次；本地起引擎实测 `GET /plugin_proxy/mitmproxy/` 返回 `<title>Mitmproxy</title>`、内嵌 JS 含全部新文案且无 Proxying/18080，`/api/capture` 返回 `{"paused":false}`；`python build.py` 全量构建通过，新 ipk 内二进制 md5 与编译产物一致。

**发布**：main 分支提交触发 `build-and-deploy.yml`（paths 含 `plugins/**`）→ peaceiris 部署 gh-pages；设备点「更新软件源」后 mitmproxy 显示 2.0.1，升级即生效。

## 「点了更新软件源 → 存储路径丢失」根因：releasenotes 双引号污染 show 响应（2026-11-19）

**现象**（设备实锤，Build202611191110）：点「更新软件源」后插件市场页显示「请先设置插件存储路径 / 未发现可用存储」，看不到 mitmproxy 更新和 runhooks，用户以为存储又丢了。

**只读诊断实锤（设备 API）**：
- `plugin_pgstore show TYPE=data` 返回的 **JSON 非法**：`"installed":[{...01.ctpanel...},,{...reqable...}]` —— `},,` 一个空元素，前端 `JSON.parse` 整体失败 → Vue 状态全空 → 页面渲染成**初始模板**（未设置存储 / 无候选卷 / 旧插件列表），与真实配置无关。
- 容错解析后真实值：`storageSet="yes"`、`storagePath=/etc/disk_user/plugins/plugins_installed`、`storageCandidates` 有 docker/other/plugins 三个卷；`disk_mgmt show` 里 sda7(plugins) 绑定行完好。**数据卷、绑定、标记、已装插件全没丢，纯显示事故**。
- 空元素来自 `plugin_pgstore.sh __show_data`：`_json=$(echo $_json | jq ".newversion = \"$newversion\" | .releasenotes = \"$releasenotes\" | ...")` 把**在线清单的 releasenotes 直接字符串插值进 jq 表达式**（未转义）。mitmproxy 2.0.1 的 releasenotes 含 `{"paused":false}` 里的裸双引号 + 换行 → jq 语法错误输出空 → `_json` 被清空 → `installed+="${installed:+,}$_json"` 拼出空项 → `},,`。
- 只在 `compare_version` 判定「有新版」时才走这条 jq 注入，所以**恰好在发布 2.0.1、用户点更新软件源拉到新清单后爆发**（旧版版本号相同不触发）。用户直觉「像是点击更新软件源导致」精准。

**修复（发布侧 + 固件侧双保险）**：
1. 发布侧：mitmproxy bump **2.0.2**，releasenotes 改纯文本（无裸双引号/反斜杠/换行）；clash/reqable/runhooks 的 releasenotes 里裸双引号一并净化；`build.py` 新增 `validate_metadata()` 门禁，`releasenotes`/`upgradetype` 含 `"` `\` 换行 反引号 `$` 直接拒绝构建（A/B 实测：正常放行、危险拦截）。
2. 固件侧（见 /opt/ikuai4-enterprise AGENTS.md）：`__show_data` 的 jq 注入改 `--arg` 传值 + `_json` 空保护；`updateSoftwareSouce` 的 wget 失败不再写空缓存。

**教训**：插件市场整页状态依赖**一个** JSON 响应，任何单个插件的脏 metadata/releasenotes 都能把整包响应打坏，伪装成「存储丢失」这类完全不同的故障。排查「页面显示成初始模板」先看**原始响应是否合法 JSON**，别去动磁盘/分区。

## 发布侧防复发清单（2026-11-19，每次发版照做）

1. **`metadata.json` 的 `releasenotes` / `upgradetype` 禁止裸双引号、反斜杠、换行、反引号、`$`**：固件 `plugin_pgstore.sh __show_data` 会把在线字段拼进 jq 表达式（新版已改 `jq --arg`，但设备可能跑旧固件、第三方源也不受控），一个双引号就让 `installed` 数组多出空元素 → 整包 `show` 响应非法 JSON → 前端误报「请先设置插件存储路径 / 未发现可用存储」。`build.py` 的 `validate_metadata()` 是硬门禁，CI 会拒绝构建；A/B 测试（正常放行 / 危险拦截）随每轮改动重跑。
2. **发布后验收三件事**：① GitHub API `commits/gh-pages` 的 message 里 head_sha 是不是本次 main SHA（确认 CI 真部署了，别只看 `git push` 成功）；② API `contents/plugins.json?ref=gh-pages` + `Accept: application/vnd.github.raw` 读线上清单，验版本与 releasenotes 无危险字符（**绕开 raw.githubusercontent.com 的缓存**，它曾 5 分钟仍返回旧清单）；③ 下载 ipk 解包，验二进制 md5 与本地编译产物一致、静态无 PT_INTERP（uClibc 固件能执行）。
3. **换底包 / 复制引擎必查品牌残留**：mitmproxy v2.0.0 把 `proxying`（小黄鸟/Reqable 同源）引擎整个复制过来，内嵌 WebUI 标题仍是 `Proxying`、代理提示写死 `RouterIP:18080`（实际 18070）、releasenotes 承诺中文却残留英文。改品牌必须**同时**改 `web/src` → `npm run build` 重建 dist → `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build` 重编译内嵌 WebUI 的引擎；只改源码不重编二进制等于没改（已发布包的 strings 实锤含 `<title>Proxying</title>`）。引擎内部协议头（`X-Proxying-*` 等）不能改，改了断功能。
4. **版本号变化才会触发设备 `compare_version` 升级链**：发布新版本前把这条链当测试用例，专门喂带特殊字符的 releasenotes；发布后确认设备 `installed[].newversion` 与在线清单一致。
5. **插件市场页面显示成初始模板 ≠ 存储丢失**：排查顺序、只读诊断命令与固件侧根治见固件仓库 `AGENTS.md §20`。本仓库只负责发布侧不产出脏数据。

## 插件下线记录：mitmproxy（2026-11-19，用户确认）

commit `13c1c26` 删除整个 `plugins/mitmproxy/`（187 文件）。理由：抓包/MITM 能力已整合进 runhooks 一体化插件。**用户已明确「mitmproxy 插件要下线掉」，不要恢复目录，也不要把历史复盘里的案例当成待办去维护。**

**下线机制**：`build.py main()` 遍历 `plugins/` 下的子目录逐个构建并生成 `plugins.json` —— **删掉目录就不再生成条目、ipk 与 logo，无需维护黑名单/开关**。CI（peaceiris 部署 gh-pages）会同步清理线上 ipk。本次已核验：线上清单 28 条无 mitmproxy、ipk 56 个无残留、最后部署 `0bfe34f`（来源 main `6102a91`）。

**每次下线后的双向核验清单**：① 本地目录不存在；② GitHub API `contents/plugins.json?ref=gh-pages` + `Accept: application/vnd.github.raw` 无该 `name`（**绕 raw CDN 缓存**）；③ `contents/ipk?ref=gh-pages` 无该插件 ipk；④ `commits/gh-pages` 最后 message 的 head_sha 是下线后的 main SHA（确认 CI 真部署了）；⑤ 固件侧 grep 无硬编码路由。

**保留但需识别的残留文字（都不是插件引用，不要误删）**：
- `build.py` 注释里的 mitmproxy 案例（uClibc 例子、jq 事故复盘）。
- `docs/mitmproxy-testcases.md`、`docs/插件验收报告-2026-11-18-mitmproxy1.0.2-reqable1.0.42.md` 等历史验证文档，保留作复盘。
- `runhooks/service.sh` / `reqable/service.sh` 里的 `mitmproxy-ca-cert.pem`、`mitmproxy-ca-cert.p12` 是 **CA 证书文件名兼容**（读取旧证书让用户不必重装 CA），属功能代码，**严禁删除**。
- `runhooks/metadata.json` 描述里「整合 mitmproxy 与小黄鸟能力」是产品措辞。

**设备侧**：已安装的 mitmproxy 继续可用，但不再有新装/更新入口；引导用户改装 runhooks 后卸载旧插件。固件侧无硬编码 `/plugin_proxy/mitmproxy/`，无需为下线改固件。

---

## 插件标识大小写：设备升级链的匹配键（2026-11-19，runhooks v1.1.2 → v1.1.4 实锤）

**现象**：本地 HEAD = origin/main = gh-pages 部署 SHA，线上 `plugins.json` 已是新版、ipk 可下载、设备软件源 URL 正确且缓存里也刷到了新清单，但插件市场里已装的 `runhooks 1.1.0` 始终不出升级按钮，新版本反而以 `Runhooks` 另起一条出现在「可安装插件」。表象像「没推送 / CDN 缓存（10 分钟）/ 软件源 URL 残留」，实际都不是。

**根因**：17:58 的改名派单把 `metadata.json` 的 `name` 由 `runhooks` 改成 `Runhooks`（产品品牌改名），并连带改了页面 `func_name: 'plugin_Runhooks'`、`service.sh` 的 `PLUGIN_NAME=Runhooks`、`build.py` 产出的 ipk / plugins.json / logo 命名；当时已留过一句「改名后旧标识的设备不会识别为同一插件的升级，留档待评估」，但没当场处理，2 小时后爆发。固件 `plugin_pgstore.sh __show_data` 用 `jq select(.name == "$name")` **区分大小写**匹配在线清单，`upgrade_online` 也按 name 查缓存 → 已装项 `runhooks` 匹配不到 `Runhooks` → 不注入 `newversion` → `compare_version` 失败 → 不渲染升级按钮；旧安装项成孤儿，手工点升级会拼出空版本 URL 404。**改名当时「刻意保留 `/plugin_proxy/runhooks/` 小写前缀」也是同类隐患**：固件/Go 引擎侧按小写硬编码，跨仓库标识符一旦不同步就是另一处断裂。

**修法（v1.1.4 / `4267578`）**：`name` 改回小写 `runhooks`，同步回 `plugin_runhooks` / `PLUGIN_NAME=runhooks`，version `1.1.3`→`1.1.4`（必须高于线上，否则 compare_version 不注入升级字段），补 `upgradetype:"upgrade"`，releasenotes 重写过 `validate_metadata()` 门禁；目录名不变 → 配置/CA 不丢。同时 `build.py` 改为「仅对声明了 upgradetype 的插件在 plugins.json 输出该字段」，避免 `null` 传给 `install.sh` 导致升级后引擎不重启（stale-proc 坑）。已按大写名**全新安装**过的设备没有旧名安装项，无平滑路径，只能卸载重装。

**注意事项（改任何插件 / 接到改名派单前照做）**

1. **`name` 是设备侧主键，不是可改的产品名**：中文名/品牌改名只动 `alias`、`description`、`releasenotes`、WebUI 标题；`name` 必须与 `plugins/<目录名>/` 及**设备已装版本的字面值**逐字节一致（含大小写）。别做「首字母大写规范化」这类顺手改动。
2. **标识符四处（+框架派生）同改，缺一即断**：`metadata.json name` ↔ `html/index.html` 的 `func_name: 'plugin_<name>'` ↔ `script/service.sh` 的 `PLUGIN_NAME=<name>` ↔ 目录名；框架据此派生 `/usr/ikuai/function/plugin_<name>` 软链、`/plugin_proxy/<name>/` 命名空间、ipk/plugins.json/logo 文件名、包内路径。改完 `grep -rn 'Runhooks\|plugin_Runhooks\|PLUGIN_NAME=Runhooks'` 全仓回扫，残留 0 才提交；固件仓库 `/opt/ikuai4-enterprise` 与 Go 引擎侧的前缀也要一起核，跨仓库不一致同样断链。
3. **凡设备侧按字符串比较的标识一律视为大小写敏感**：name / func_name / PLUGIN_NAME / 目录名 / 软链 / plugin_proxy 前缀 / 清单条目名 / ipk 文件名。Linux 文件系统同样区分大小写，目录名大小写一变 `ln -sf` 就指向不存在的路径，报 `No such file or directory`——与「磁盘不足解压失败」是同族假象（见 §2.2）。
4. **改名派单当场评估升级链，不许「留档待评估」**：先问一句「设备上已装的是哪个字面 name、改完还能不能匹配上」，答不上就别改。当时留的那句话 2 小时后就变成了线上事故。
5. **排查「推送了但设备不出升级按钮」的顺序**：先只读拉 `plugin_pgstore show TYPE=data`，把 `installed[].name` 与线上 `plugins.json` 的 `name` **逐字节比对**，并确认响应是合法 JSON（脏 releasenotes 会整包打坏，见上一节）；不一致就是标识断裂，别去等 CDN 缓存、别去动软件源 URL、别重复 push。
6. **改回 name 必须同时升 version**：`compare_version` 是严格语义化比较，新号不大于线上旧号就不注入升级字段，写成比线上更低比不升更糟（§2.6）。
7. **升级链自检**：本地 `python3 build.py plugins build` 后验 `build/plugins.json` 里该插件只有一条、`name`/`version`/`upgradetype` 正确，解包 ipk 核对包内 metadata/index.html/service.sh 三处标识符一致；发布后按「发布侧防复发清单」四步验收，确认设备 `installed[].newversion` 出现、升级后引擎 stop+start、配置/CA 保留。

## 插件外壳页布局优化纪律（runhooks / 巡流 NetLoom，2026-11-20）

本轮用户「把巡流 NetLoom 的页面也优化一下布局」承接固件插件管理页重设计。锁定实体：`plugins/runhooks/html/index.html` 外壳页（iframe 内呈现，非固件 SPA、非引擎内嵌 WebUI）。

- **只整块替换 `<style>…</style>`**：用 `re.search(r'(<style>\n)(.*?)(\n    </style>)', src, re.S)` 精确换；改前备份后断言 `style 之外完全一致`。本轮实测 `@click 35 / v-model 32 / v-if 31 / v-show 6 / v-for 8 / :class 6 / window.open 0 / target 0 / div 63/63` 全部不变，`node --check` 通过。
- **紧凑节奏对齐固件页**：卡片内距 `18px 20px → 12px 16px`、头部 `padding-bottom 14→10`、`.h20` `14→8px`、`.runhooks-row` `margin-bottom 10→8px`、tab 面板 `16/18→12/14`。硬规范不动：`body{background:#e9edf4}` + 白卡 8px 圆角/描边/阴影、16px 外契约、`#app`/`.box` 滚动语义、tab 纯 HTML+Vue、启停单按钮、引擎未启动 iframe 门控。
- **长说明文字墙用 CSS 收敛，不删文案**：观测步骤 6 步说明 `#rq-settings>.runhooks-tip` 设 `max-height:3.5em; overflow:hidden` + `:hover/:focus-within{max-height:1400px}` + `::after`「悬停展开完整步骤」渐隐标签；`.nl-actions-hint` 与服务区端口行的长提示收敛为单行省略 + hover 展开。既减少首屏占用又不丢信息（skill 硬规范「不改文案」）。订阅面板里的短提示不折叠（用 `#rq-settings>` 直接子选择器精确限定）。
- **状态组 chips 化**：`.nl-status` 加浅底 pill（`border-radius:20px`），4 个 el-tag + 计数 span 统一等高；分区头 `.nl-section-label` 字号 14px/700 + 左侧主色条，与固件 `.sec_head` 同节奏。

**真浏览器 A/B 的坑（本轮实踩）**：
1. mock 桩的固件 www 来自可写镜像挂载点（`/tmp/fix_p`），构建脚本末尾会 `umount` —— 跑渲染前**重新挂载**，否则 `vue.js` 404 → `Vue is not defined` → dump-dom 输出未编译模板，A/B 全是假数据（按钮文本里出现 `{{ }}` 就是信号）。
2. 桩必须模拟 nginx `gzip_static`（`.js`→`.js.gz`）且**显式回 `Content-Encoding: gzip`**；只映射文件不加响应头会让浏览器按明文解析 gzip 字节，同样 Vue undefined。
3. 必须断言 `errs:0`（head 最早处覆写 `console.error`/`onerror` 收集）、`iframe VISIBLE`、按钮文本集合改前改后一致、tab 数一致、计算样式关键值变化；缺一项都说明桩没跑通。
4. **高度断言不能用 `document.body.scrollHeight`**：`#app` 是固定视口高度、`.box` 自己滚的契约，body.scrollHeight 恒等于视口（本轮两版都 913）。改测 `.box_block>.margin_phone` 与 `#rq-settings` 的 `offsetHeight` —— 实测卡片 `1322→1215`、配置区 `436→335`（-23%），紧凑效果才证得出来。

**交付边界（遵守 skill「布局改动是源码层，不是发布」）**：布局改动当轮不升 `metadata.json` 版本、不 commit/push、不打包 ipk、不触发 CI；收尾 `git status --short` 只允许 `plugins/runhooks/html/index.html` 一个文件被改（工作区里 Go 侧 CORS 改动属别的成员，不动、不捎带）。后续用户明确要求发布时再走完整上线链，见下一节。

**纠正一处易错口径**：`html/` 外壳页由 `build.py add_dir` 原样打进包，**不需要重建 WebUI / npm**，但 `build.py` 的 `check_engine_version()` 会比对 `bins/runhooks-x86_64` 内嵌的 `-X main.Version=` 与 `metadata.version` —— **只要 bump 版本就必须重编 Go 引擎**，否则打包直接 `SystemExit` 拒绝。v1.1.9 实踩：先按「只改 html 不用重编」判断，门禁报错才补。


## v1.1.9 实际发布记录（2026-11-20，用户「插件提交推送」）

- **提交** `e438d21`，只 add 4 个文件：`AGENTS.md`、`plugins/runhooks/html/index.html`、`plugins/runhooks/metadata.json`、`plugins/runhooks/bins/runhooks-x86_64`。工作区里别人未提交的 `go/internal/rules/hooks.go` + 3 个 CORS 文件**留在原地未动、未捎带**，`git add` 逐个点名而不是 `-A`。
- **bump**：`1.1.8 → 1.1.9`（先读真值断言旧号，再写；必须高于线上 1.1.8，否则 `compare_version` 不出升级按钮）；`name` 保持逐字节小写 `runhooks`（设备升级链主键，大小写敏感）、`upgradetype: upgrade` 保留；`releasenotes` **只在末尾追加本轮一句**（并发纪律：不整段覆盖别人的说明），且无裸双引号/反斜杠/换行/反引号/`$`。
- **重编引擎（干净源码，避免把别人的半成品编译进去）**：`git archive HEAD plugins/runhooks/go plugins/runhooks/metadata.json | tar -x -C /tmp/rhbuild` 导出 HEAD 干净 Go 源码 → 临时目录写入 bump 后 metadata（Makefile `VERSION` 从 `../metadata.json` 单点读取）→ `export PATH=/usr/local/go/bin:$PATH` 后 `make build-go`（Makefile 直接调 `go`，不带 PATH 会 `go: not found`）→ 产物 `20508856` 字节、内嵌 `1.1.9`、`PT_INTERP=0` 静态、CORS 字符串 0 次 → 拷回 `bins/runhooks-x86_64`。
- **本地打包**：`python3 build.py /tmp/oneplug /tmp/rhverify` 单插件验证通过；`plugin-runhooks-x86_64-v1.1.9-Build202611200828.ipk` 内 html/metadata/二进制三处一致，`validate_metadata()` A/B（正常放行 / 危险拦截）复跑通过。
- **发布验收四步全过**：① CI run `44702926137` `conclusion=success`；② gh-pages 最新部署 `bec88ad6` message 含本次 main SHA `e438d219...`；③ API `contents/plugins.json?ref=gh-pages` + `Accept: application/vnd.github.raw`（绕 raw CDN 缓存）读到 `runhooks 1.1.9 / build 202611200829 / upgradetype upgrade / releasenotes 无危险字符`；④ 下载线上 ipk `7849679` 字节解包，10 项断言全 ✓（html 新 CSS 标记/单行省略/紧凑内距、metadata version/name/upgradetype/releasenotes、二进制内嵌 1.1.9/PT_INTERP=0/无 CORS 串）。
- **API 小坑**：`commits/gh-pages` 返回**单个 commit 对象**（dict），拿它当 list 遍历会 `TypeError: string indices must be integers`；查部署历史要用 `commits?sha=gh-pages&per_page=N`（返回 list）。
- **设备侧下一步**：点「更新软件源」→ 已装 1.1.8 应出现 `newversion 1.1.9` 升级按钮 → 升级走保留配置分支，配置与 CA 证书不丢。

## v1.1.10 左右分栏 tab：消除嵌套边角（2026-11-20）

**用户反馈**：`upload_krdy1mik.png` 问「出现了多久嵌套的多余的边角的情况了」；`upload_y65hpvd9.png` 红框（`x[164,3208] y[509,667]`）圈出「服务与端口」折叠条 +「观测步骤」提示条，要求「不要占据额外的空间。和下面的做成左右的 tab 切换」。澄清问题超时未答，按推荐方案（左侧竖排 tab + 右侧内容面板）落地，已在回复里说明一句话可改口径。

**溯源（`git log -S`，回答「多久」）**：`.runhooks-tip` / `.rq-tabpanel` 自带边框从 `72e3a06`（v1.0.0, 11-18）就有；`.rq-service` 卡片边框从 `de24ee5`（v1.1.3, 11-19）引入；**外层白卡的圆角+描边+阴影（`box-shadow:0 2px 12px`）只在 `e438d21`（今天 v1.1.9）出现** —— 多层「边角套娃」是 v1.1.9 把外层做成显眼白卡后才暴露，内层两块更早。

**改造**（`plugins/runhooks/html/index.html`）：
- 设置区改 `.nl-split` 左右 grid（`152px minmax(0,1fr)`）：左列 `.nl-tabs` 竖排 7 项（服务与端口 / 使用说明 / 观测设备(计数) / 网络范围 / 解密范围 / 记录范围 / 规则订阅），右列 `.nl-panel` 单一内容面板。窄屏（<820px）左列变横向可滚动。
- 框选两块**整块搬进** `activeTab==='service'` / `activeTab==='help'` 面板，DOM / 绑定 / 文案原样搬，运行态默认完全不出现在顶部。
- **只留外层白卡一层边角**：`.nl-panel .rq-tabpanel` / `.rq-service` / `.runhooks-tip` 全部 `border:0!important; border-radius:0!important; background:transparent`，`.nl-split` 只留一条顶部分隔线 + 左列底色；`.runhooks-tip` 只保留左侧 3px 主色条（装饰线，不是完整边框）。使用说明面板里步骤完整显示，不再单行省略。

**不自锁硬约束（关键）**：把「启动引擎」藏进默认不显示的 tab 会让引擎永远起不来。data 加 `tabInitDone:false`，`loadInitData()` 首次数据回来按 `status` 落一次 tab：停止态 → `service`（启动入口一步可点），运行态 → `devices`；之后用户手动切换不再被覆盖。停止态 `details :open="status !== 1"` 仍自动展开。

**功能零回归验证**：原有 `@click` / `v-model` / `v-if` / `v-for` 表达式集合**全部保留**，只新增 2 个 tab 切换 `@click` + 2 个面板 `v-show`（用户明确要求的新 tab 项）；`div` 配平 63→68；`node --check` 通过。
真 Chromium A/B（桩支持 status=1/0 两态、Referer 传状态）：改后 `splitDisplay=grid / cols=152px 1142px / leftRight=OK / tabs=7`；`paneBorder 1px→0px`、`serviceBorder 1px→0px`；`settingsH 317/436→264`（约 -40%）；三个 tab 点击切换全 `OK`；停止态 `activeTab=服务与端口` + `启动引擎 VISIBLE` + iframe 门控 `NOFRAME`；运行态 `activeTab=观测设备`（框选内容完全收起）；`console error 0`。OCR 预览实锤左列 7 个 tab 在 x≈66、右侧面板内容从 x≈211 起。

**验证脚本两个坑**：① 服务面板的可见性判据要用通用控件「保存端口」，别用「启动引擎」——运行态渲染的是「停止引擎」，会误报 WRONG；② Vue `v-show` 是 nextTick 异步，点 tab 后必须 `setTimeout(...,80)` 再读可见面板，同步读拿到的是旧面板。

**发布**：`1.1.9 → 1.1.10`，引擎按 `check_engine_version()` 从干净 HEAD 源码重编（内嵌 1.1.10 / PT_INTERP=0 / 无未提交 CORS 串），本地 `build.py` 单插件包内 8 项断言全过。提交 `5fefe5b`；验收四步全过：CI run `44705595054` success、gh-pages 部署 `1d0a87bf` 含 `5fefe5b…`、API raw 线上清单 `1.1.10 / build 202611200849 / upgradetype upgrade / releasenotes 无危险字符`、线上 ipk `7851349` 字节解包 11 项断言全 ✓（前两次下载 404 是 Pages CDN 传播延迟，第三次成功）。设备点「更新软件源」→ 升级按钮 → 升级（保留配置/CA）。

## v1.1.11 口径纠正：用户说的「左右的 tab」= 横向 tab 行（2026-11-20）

**理解错了一次，记牢**：v1.1.10 把「和下面的做成左右的 tab 切换」理解成**左右分栏**（左侧竖排 tab 列 + 右侧内容面板），用户 `upload_ci499zqh.png` 用红框 `x[90,315] y[326,757]` 圈住整条竖列，回一句「这个还是改成左右的 tab」—— 意思是 **tab 项要横向左右排开**（普通横向 tab 行），不是布局左右分栏。上一轮 clarify 超时未答，按推荐方案（选项 1）做错方向；用户连续两次用截图纠正，说明「左右 tab」在这套语境里一律先按**横向排列的 tab** 理解，别默认侧边栏。

**改动：纯 CSS，DOM 一字未动**（`plugins/runhooks/html/index.html`）：
- `.nl-split` `display:grid(152px 1fr)` → `display:block`（不再分栏）
- `.nl-tabs` `flex-direction:column` → `row` + `flex-wrap:wrap`，底部一条分隔线；`.nl-tab` 选中态从左侧 3px 色条改为底部 3px 色条 + 上方圆角
- `.nl-panel` 内距 `12px 14px` → `12px 0 0`，面板落在 tab 行下方
- **保留** v1.1.10 的两项成果：7 个 tab 项（框选两块仍在 tab 里、运行态不占顶部）、内层 `border:0!important` 只留外层白卡一层边角；`tabInitDone` 停止态自动落服务 tab 保证「启动引擎」可点，逻辑不动
- 窄屏 media query 改为只缩 tab 内距（横向行本就自动换行）

**验证**：`style` 之外与 v1.1.10 完全一致，`@click 37 / v-model 32 / v-if 31 / v-show 8 / v-for 8 / :class 8 / div 68:68` 全部相等，`node --check` 通过。
真 Chromium 两态 A/B：改前 `splitDisplay=grid / tabsDir=column / tabSameRow=DIFF_210(不在同一行)`；改后 `splitDisplay=block / tabsDir=row / tabSameRow=OK(7 项同一行) / panelBelow=OK`；`settingsH 264→201/185`；内层边框仍 `0px`；两态 tab 切换 3/3 OK、停止态 `启动引擎 VISIBLE`、运行态落在观测设备、可见按钮文本集合前后一致、`console error 0`。OCR 预览实锤 7 个 tab 全在 y≈193-214 同一行（x 从 59 到 582 横向排开），面板内容从 y≈240 起。

**A/B 脚本坑**：复制旧脚本改端口时**只改了 server 绑定端口、没改 URL 里的端口** → chromium `ERR_CONNECTION_REFUSED`、`--dump-dom` 返回空 → 四组全「无探针数据」。改端口要同时改 `url=f'http://127.0.0.1:<port>/...'`，调试先打印 `returncode` + `stderr`。

**发布**：`1.1.10 → 1.1.11`，引擎按 `check_engine_version()` 从干净 HEAD 源码重编（内嵌 1.1.11 / PT_INTERP=0 / 无未提交 CORS 串），本地 `build.py` 单插件包内 7 项断言全过。提交 `f94a9f0`；验收四步全过：CI run `44708004935` success、gh-pages `092d1992` 含 `f94a9f0…`、API raw 线上清单 `1.1.11 / build 202611200908 / upgradetype upgrade / releasenotes 无危险字符`、线上 ipk `7851394` 字节解包 11 项全 ✓（复核包内 metadata 与二进制内嵌版本均为 1.1.11）。设备点「更新软件源」→ 升级 → Ctrl+Shift+R 强刷（html 文件名未变）。

## 代理 CORS 跨域修复复核与提交（2026-11-20，用户「看看是不是其他 agent 修复了」）

- **来源**：`git status` 里 4 个遗留文件（`internal/rules/hooks.go` 改 13 行 + 新增 `cors.go` / `cors_test.go` / `internal/proxy/cors_integration_test.go`）从未提交过，是共享工作区里别的成员留下的未提交改动（符合用户猜测），不是已合入的修复。注释标注 `[cors-fix]`，复现的是 1.1.8 真机「使用代理时部分跨域请求报 CORS 错」。
- **根因链（`cors.go` 注释实锤）**：内置 `builtin-cors` 规则（`defaults.go` 里 `Access-Control-Allow-Origin: *`）对所有响应无条件 Set 三个通配头 → ① credentials 模式 ACAO 不能是 `*`；② ACAH/ACAM 的 `*` 对凭证请求同样不被接受；③ 覆盖源站本来就正确的具体 ACAO；④ 无 Origin 的同源响应被注入且无 `Vary: Origin` 污染缓存；⑤ OPTIONS 预检转发源站常被 403/405；⑥ Chrome PNA 预检需 `Access-Control-Allow-Private-Network`。
- **修法**：把 `*` 当「按请求动态展开」的标记值而非字面回写；`isWildcardCORS` 只识别响应阶段 ACAO=`*` 的规则（用户自定义具体值规则走原 `applyHeader`，语义不变；老装机 rules.json 里固化的旧规则升级即生效）；`applyWildcardCORS` 回显 Origin + `Allow-Credentials: true` + ACRM/ACRH、尊重源站具体 ACAO、加 Vary、处理 PNA；`isPreflight` + `preflightResponse` 本地 204 应答，放在 `OnRequest` 所有规则之后（不绕过 host_block/map_local）。
- **复核（不是只看能不能编译）**：`defaults.go` 确有 `*` 标记；`bytesResp` 返回非 nil Header；`go build ./...` 通过；**全量 `go test ./...` 全绿**；`internal/proxy/cors_integration_test.go` 是真端到端（起 httptest 源站 OPTIONS 回 405 + `NewChain` 挂引擎 Rules 钩子 + 真 `http.Client` 走代理），断言带凭证 GET 回显具体 Origin/ACAC、预检本地 204 且**源站收到预检 0 次**、ACAM=PUT / ACAH=x-token。规则单测另覆盖回显/保留源站/无 Origin 不注入/停用规则不短路/无 Origin 不短路。
- **已提交推送** `9227d1f`（4 个源码/测试文件，无二进制；`go/bin/` 被 .gitignore 忽略）。发布链复核：CI run `44708892520` success、gh-pages `3d71f0ce` 含 `9227d1f…`、线上清单仍 `1.1.11 / build 202611200913`、线上 ipk `7851392` 字节解包 5 项 ✓。
- **坑（务必记住）**：`build.py` 只把 `bins/` 下**已编译**的二进制打进 ipk，提交 `go/` 源码**不会**让线上包变化 —— 字节级实锤包内二进制仍是 1.1.11 且不含 `wildcardCORSEnabled`/`applyWildcardCORS`。所以**设备上的 CORS 报错目前仍未解决**：要生效必须用含本次 CORS 改动的 HEAD 源码重编引擎（`make build-go`）、按 `check_engine_version()` bump 到 1.1.12、再打包发布，设备升级后才吃到修复。别把「源码已提交」当成「问题已修好」。

## v1.1.12 代理 CORS 修复正式生效（2026-11-20，用户「继续解决」）

承接上一节：源码 `9227d1f` 已合入，但线上 ipk 内二进制仍是 1.1.11、不含修复。本轮把修复编进引擎并发布，设备升级后生效。

**链路**：
1. 主仓库 metadata `1.1.11→1.1.12`（写前重读断言旧号；releasenotes 只追加一句、过 `validate_metadata()` A/B；`name`/`upgradetype` 不动）。
2. `git archive HEAD plugins/runhooks/go | tar -x -C /tmp/rhbuild4` 导出**含 CORS 改动的 HEAD 源码**（`9227d1f` 已提交），把主仓库新 metadata 拷到 `/tmp/rhbuild4/plugins/runhooks/metadata.json`；`export PATH=/usr/local/go/bin:$PATH` 后 `make build-go`（Makefile 的 `VERSION` 从 `../metadata.json` 单点读取）。**这次绝不能再用「不含 CORS 的干净源码」** —— 那正是上一版二进制没修复的原因。
3. 二进制：内嵌 1.1.12、`PT_INTERP=0`、体积 `20508856→20517048`（+8192 字节，代码确实编入）。
4. 拷回 `bins/runhooks-x86_64`，本地 `build.py` 单插件包内 8 项断言全过。
5. 提交 `0ce8699`（只 2 个文件：metadata + 二进制；html 本轮未改），推送。

**验证判据纠正（重要）**：前几轮用 `b.count(b'wildcardCORSEnabled')==0` 判「二进制不含 CORS 修复」**不可靠** —— `go build -ldflags "-s -w"` 剥离符号表，函数名字符串无论是否编入都可能为 0，那个 0 不能当证据。改用**修复独有的字符串常量**：`Access-Control-Allow-Private-Network`、`Access-Control-Allow-Credentials`、`Access-Control-Max-Age`、`GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS`；`git grep HEAD~2` 确认修复前源码无这些串 → 二进制里出现即铁证。本轮本地与线上 ipk 均验到。

**真实引擎冒烟（最强证据）**：用刚编译的二进制起引擎（`-proxy-addr 127.0.0.1:19170 -api-addr 127.0.0.1:19171 -data-dir /tmp/rhsmoke_data`）+ 本地源站（OPTIONS 故意回 405），`curl -x --noproxy ""` 走代理发请求：OPTIONS 预检本地 **204**（不是源站 405）、ACAO 回显 `https://app.example.com`、ACAC=true、ACAM=PUT、ACAH=x-token、Max-Age=600、三个 Vary；带凭证 GET 200 且源站 body 正常、ACAO 回显具体 Origin。**7 项全过**。这才是「问题解决」的判据，不是「源码已提交」。

**发布验收**：CI `44710072551` success、gh-pages `aa0f77af` 含 `0ce8699…`、线上清单 `1.1.12 / build 202611200922 / upgradetype upgrade / releasenotes 无危险字符`、线上 ipk `7855630` 字节解包 7 项全 ✓（含 CORS 修复已编进包内二进制、横向 tab CSS 未回归）。

**API 额度坑**：匿名 GitHub API 60/h 在连续多轮验收后耗尽（`403 rate limit exceeded`）。绕法：① 清单用 `raw.githubusercontent.com/<owner>/<repo>/gh-pages/plugins.json?_=<ns>`（不消耗 API 额度，本轮先读到 1.1.12）；② 部署 SHA 用 `github.com/<owner>/<repo>/commits/gh-pages.atom`（Atom feed，实证 `Deploy plugins build 0ce8699…`）；③ Pages `github.io/plugins.json?nocache=` 有 10 分钟 CDN 缓存、加 query 也滞后，别拿它判「没发布」；④ 查 `api.github.com/rate_limit` 的 reset，等重置后重跑完整四步脚本。

**设备侧**：点「更新软件源」→ 已装 1.1.11 出 1.1.12 升级按钮 → 升级（保留配置/CA）→ 引擎重启后 CORS 报错消除。

## 插件详情浮层文案长度与「不 bump 版本」的有意例外（2026-11-20）

- **`metadata.releasenotes` 不要逐轮无限追加**：每轮 bump 追加一句、五轮后到 1114 字符，固件插件管理页 popover 里 `<p v-html="item.releasenotes">` 全量展示，把底部更新/删除按钮顶出视口（用户截图 `upload_7fpiasfl.png`）。历史说明留在 git / AGENTS.md，**releasenotes 只保留当前版本**，description 控制在 ~100 字内。本轮 `4c8eb3d`：description `198→96`、releasenotes `1114→145`。
- **有意不 bump version 的例外**：本轮改的只是**在线清单展示字段**（description / releasenotes），不是功能或包内文件。设备 `plugin_pgstore show` 的 `onlinePlugins` 在「更新软件源」时实时拉取，不需要 `compare_version` 出新版本 → 保持 `version=1.1.12` 即可生效；`check_engine_version()` 仍通过（二进制内嵌 1.1.12 == metadata），CI 重新打包生成新 build 号 ipk（包内容不变）。**这不违反「每次改插件必须升 version」纪律** —— 那条针对功能/包内文件改动需要设备升级；若改了 `html/` / `script/` / 二进制，仍必须 bump 并按 version-gate 重编。
- 验收：CI `44711936783` success、gh-pages `6b5e47c7` 含 `4c8eb3d…`、API raw 线上清单 description 96 / releasenotes 145 / version 1.1.12 / upgradetype upgrade / releasenotes 无危险字符。设备点「更新软件源」后详情浮层立刻变短，按钮可见。
- 固件侧同时加了通用兜底（浮层 `max-height` + 内部滚动 + 按钮行 sticky），见固件仓库 `AGENTS.md §24`；以后别的插件文案变长也不会挡按钮。

## v1.1.13 全屏观测台铺满整个平台 + 按钮常显（2026-11-20）

**用户反馈**：「现在这个插件没有全屏显示的按钮了」，补充「要求的是铺满整个平台的那种」。

**两个根因**：
1. 按钮 `<button v-if="status === 1" @click="setFullscreen(true)">全屏观测台</button>` —— 引擎停止时整个消失（从 v1.0.0 起就是这条件，不是本轮回归）。A/B 实测 status=0 时 `btn=NO` 精确复现。
2. 旧「全屏」只是插件页内 `.runhooks-frame.is-full{position:fixed;inset:0;width:100vw;height:100vh}` —— `position:fixed` 在嵌套 iframe 里只相对**该 iframe 视口**，跨不出 iframe；A/B 实测父 iframe 仍是 `0,92,1385,753`（平台顶栏占 92px 没盖住），`covers=NO`。skill 旧口径「铺满插件页已满足不弹新窗口的全屏」对这轮用户不适用，用户要的是整个平台。

**修法**（`plugins/runhooks/html/index.html`）：
- 模块级 `setFrameFullscreen(on)`：同源拿 `window.frameElement`（固件 SPA 嵌入插件页的那个 iframe），全屏时 `setProperty` 加 `position:fixed / inset:0 / width:100vw / height:100vh / z-index:99999 / border:0 / background:#fff`（全部 `important` 压过 SPA 内联），把**承载 iframe 本身**提升到整个视口；退出时用保存的 `__frameStyle` 原样 `setAttribute('style', ...)` 恢复。不用 Fullscreen API（跨 iframe 权限不稳），同源 DOM 操作即可。顶层直接打开时 `frameElement` 为 null，退回页内 `.is-full`，不报错。
- `setFullscreen(on)` 联动调用；`openRewrite()` 也走它，断点改包工作台自动铺满平台；ESC 与「退出全屏(返回本页)」都走恢复分支。
- 全屏按钮去掉 `v-if`，改 `:disabled="status !== 1"` + `:title` 提示「请先启动引擎」—— 常显但引擎没跑时点不动，iframe 门控仍隐藏（不会出现 Chromium 连接错误页）。
- parity：`@click 37 / v-model 32 / v-for 8 / :class 8 / div 68:68 / window.open 0 / target 0` 全相等，仅少 1 个 `v-if`、多 1 个 `:disabled`；`node --check` 通过。

**真浏览器 A/B**（写父页面模拟平台：60px 顶栏 + `<iframe id=pgframe>` 嵌插件页）：before status=1 `fsPosition=static / covers=NO_0,92,1385,753,1400,813`；before status=0 `btn=NO`（按钮消失）；after status=1 `fsPosition=fixed / fsZ=99999 / covers=OK / restored=OK`；after status=0 `btn=YES + btnDisabled=YES`；四组 `console error 0`。
坑：`--dump-dom` 对父页面只输出父文档，子 iframe 里写 `document.title` 读不到，必须写 `window.parent.document.title`；`/tmp/fix_p` 固件 www 在构建后会被 umount，跑桩前要重新挂载，否则 `vue.js` 404 → Vue 未定义 → 探针读到未编译模板的假数据。

**发布**：`1.1.12 → 1.1.13`，`releasenotes` **替换**（145→161 字，不追加，遵守「只留当前版本」纪律），引擎按 `check_engine_version()` 从含 CORS 的 HEAD 源码重编（内嵌 1.1.13 / PT_INTERP=0）。提交 `c624e31`；验收四步全过：CI `44715191885` success、gh-pages `5436a512` 含 SHA、线上清单 `1.1.13 / build 202611200958 / description 96 / releasenotes 161 / 无危险字符`、线上 ipk `7854563` 字节解包 9 项全 ✓（含 CORS 与横向 tab 未回归）。设备点「更新软件源」→ 升级 1.1.13 → 全屏按钮常显、点击铺满整个平台。

## v1.1.14 全屏消除 4 条边缘空隙：提升整条 iframe 链（2026-11-20）

**用户反馈**：`upload_wbq2d8z4.png` —— 全屏后仍露出平台顶栏与左侧菜单，「多了框选出来的 4 个边缘空隙部分」。

**根因**：插件页被嵌**两层** iframe（SPA → `02.pgstore` 插件管理页 → 插件功能页 `html/index.html`）。v1.1.13 只提升 `window.frameElement`（最内层 plugframe），只铺满 02.pgstore 那一层；SPA 顶栏(60px) 与左侧菜单(220px) 仍露在外面 = 4 条空隙。两层 iframe 的 A/B 实测 `frames=2`、顶层 iframe `position=absolute`、`covers=NO_220,60,1180,753,1400,813`、`topbarCovered=NO`，与真机截图吻合。

**修法**：
- `frameChain()` 沿 `window.parent` 链收集**每一层** `frameElement`（try/catch 兜跨域），`setFrameFullscreen(on)` 对全部层统一提升：`position:fixed` + `top/left/right/bottom:0` + `width/height:100%` + `margin:0` + `border:0` + `z-index:99999` + `background:#fff`（全 `important` 压过 SPA 内联）；退出时按保存的 `__frameStyles[]` 逐层 `setAttribute('style', ...)` 恢复。
- **坑（实测）**：iframe 是 replaced element，`width/height:auto` 会退回默认 **300×150**（第一版 A/B `covers=NO_0,0,300,150,...`），必须用 `100%`（fixed 元素的 100% 相对父文档视口）；也别只写 `inset:0` 不给尺寸。样式作用在**父文档里的 iframe 元素**上，所以 `100%`/vw 都相对父视口，不是 iframe 自身视口 —— v1.1.13 注释里那句「vw/vh 在 iframe 里相对自身视口」是错的。
- 全屏态给 `body` 加 `platform-fullscreen` class，CSS 把 body padding / `.box` padding / `.margin_phone` padding、边框、圆角、阴影全部归零，观测台 iframe 真正贴边；退出移除 class。
- parity 全等（`div 68:68`、各绑定不变），`node --check` 通过。

**真浏览器 A/B**（两层 iframe 模拟平台：顶层 topbar+sidebar → pgstore iframe → 插件页 iframe，探针写 `window.top.document.title` 才能被 `--dump-dom` 读到）：before `topPos=absolute / covers=NO_220,60,... / topbarCovered=NO`；after `topPos=fixed / topZ=99999 / covers=OK / topbarCovered=OK_pgstore / restored=OK`；四组 `console error 0`。

**发布**：`1.1.13→1.1.14`（releasenotes 替换 161→207 字，仍精简；引擎按 version-gate 从含 CORS 的 HEAD 源码重编，内嵌 1.1.14）。提交 `234fdb7`；验收四步全过：CI `44717763005` success、gh-pages `dc48780f` 含 SHA、线上清单 `1.1.14 / build 202611201016 / description 96 / releasenotes 207 / 无危险字符`、线上 ipk `7854906` 字节解包 11 项全 ✓（CORS 与横向 tab 未回归）。
- 验收脚本坑：从上一版复制脚本时**比较值替换了但标签文字和阈值没同步**（`metadata 1.1.13` 标签、`releasenotes<200` 阈值 vs 实际 207 字）→ 首轮误报 INCOMPLETE；按实际值复核后 PUBLISH VERIFIED。复制验收脚本要连标签和阈值一起改。

**设备侧**：点「更新软件源」→ 升级 1.1.14 → 全屏观测台铺满整个平台，顶栏/菜单不再露出。

## v1.1.15 去掉插件详情页四周灰色间隙（2026-11-20）

- 用户澄清「插件的详情页和上面返回插件列表中间的间隙不需要，上下左右都有灰色间隙」—— 指**普通状态**，不是全屏。两层都要改：插件页 `body` 灰底+`padding:14px 16px` 与白卡边角；固件 `02.pgstore` 的 `.plugin_frame` padding/描边/圆角/上下 20px 灰边 + 标题栏与 iframe 之间的 `<div class="h20">`。
- 插件页 CSS-only：`body{background:#fff!important;padding:0!important;margin:0!important}`、`#app .box`/`.box_block` padding/margin 归零、`.margin_phone` 去 `border/radius/box-shadow` 但**保留内容内距 12px 16px 14px**（白底不是灰边）。**口径反转**：旧「灰底 + 白卡浮起」曾因用户要求背景区分而加，现明确取消，灰色间隙一律不要；文档/skill 同步。
- 两层 A/B（父 pgstore 模拟 + 插件页 iframe）：before `gapPx=20 / plugBodyPad=14px / plugBodyBg=rgb(233,237,244)`；after `gapPx=0 / plugBodyPad=0 / plugBodyBg=rgb(255,255,255)`、iframe `rect=0,41,1400,772` 左右贴边紧贴标题栏；`console error 0`。parity 全等、`node --check` 通过。
- 发布 `1.1.14→1.1.15`（releasenotes 替换 207→171 字，仍精简；引擎按 version-gate 重编内嵌 1.1.15）。固件侧见固件仓库 `AGENTS.md §25`。设备需**同时**刷固件 `Build202611202028` 与升级插件 1.1.15 才完全无间隙。

**内置规则默认全开导致站点 400（v1.1.16，mail.163.com 实锤）**：`defaults.go` 里 `builtin-no-cache` / `builtin-accept-encoding` 是 `Match{}`（命中所有请求）且 `Enabled:true`，会把 `Cache-Control/Pragma: no-cache`、`Accept-Encoding: identity` 发给上游、删掉 `If-None-Match/If-Modified-Since`；高亮规则还把内部标记 `X-Proxying-Highlight*` 写进请求头外泄。设备走代理打开 mail.163.com 全部 400，换站点同样中招。四条防线：① 侵入性全局请求改写默认关闭（引擎 response 阶段已透明解码→替换→重编码，`identity` 规则已冗余）；② **只改 defaults.go 对老装机无效** —— `NewChain/seedDefaults` 明确「rules.json 已存在就不覆盖」，必须在 `Reload()` 加载层按 ID 强制禁用（不写回文件，不动用户其它规则与订阅规则）；③ 引擎 `onRequest` 转发前剥逐跳头（`Proxy-Connection` 等）与内部标记头，但**协议升级请求必须保留 `Connection: Upgrade` / `Upgrade`**，剥掉上游直接回 400（`Test_Engine_WS_captures_frames` 实锤）；④ `onResponse` 把 body 全量读入内存后必须清 `resp.TransferEncoding` + `Transfer-Encoding` 头，再用确定的 `Content-Length` 回写（CL 与 TE 并存是非法响应，严格客户端报 400）。回归测试：`internal/rules/compat400_test.go`（老 rules.json 里 Enabled=true 的规则加载后失效、请求头不被改写）+ `internal/proxy/compat400_test.go`（端到端剥头 / chunked 上游回写只有 CL）。发版仍走 bump→`make build-go`→拷 bins→`build.py` 版本门禁。

**改包内文件不 bump 版本 = 改动永远不下发（netfence v1.1.1 实踩）**：`fd6fa1a` 提交了别名缩短 + 详情页去灰边 HTML，但 `metadata.version` 仍是 1.1.0，设备已装 1.1.0 → 插件市场不提示更新，包内 HTML 一处也没送到设备，用户问「Netfence 怎么没有更新」。判据：`alias` / `description` / `releasenotes` 是清单展示字段，点「更新软件源」即生效、可不 bump；但 `html/` / `script/` / `bins/` 等**包内文件**必须 bump + 重编 Go 引擎（`check_engine_version` 版本门禁会拦）才会随升级下发。发版动作固定为：改 `version` → 改 `releasenotes` → `make build-go` → 拷回 `bins/<arch 二进制名>` → `build.py` 打包 → push → 验收线上清单与 ipk 包内版本。

**脚本钩子回写把 Host 塞成带端口导致站点 400（v1.1.17，真机 192.168.9.1 实锤）**：用户报 mail.163.com 走代理全部 400，v1.1.16 改内置规则无效。真机 `/api/health` 1.1.16、`/api/flows` 显示上游 `HTTP/2.0` 400 页 `The plain HTTP request was sent to HTTPS port`；判别实验：同一 URL 默认头 8/8 全 400，手动带 `X-Proxying-Script: 1` 头 5/5 全 200；设备上启用模板脚本 `add-header.js`。根因在 `internal/script/runner.go` 的 `applyRequest()`：脚本只要改动了快照（哪怕只加一个头）就无条件 `http.NewRequest(fr.URL)` 重建，并执行 `req.Host = u.URL.Host`；MITM 路径 `req.URL.String()` 是 `https://host:443/`，于是 Host 头变成 `mail.163.com:443`，网易 nginx 拒回 400。手动带那个头时脚本判定无变化 → 不回写 → Host 正常 → 200，正好解释对照组。修法：`fr.URL != req.URL.String()` 才回写 URL，且 `req.Host` 用 `net.SplitHostPort` 剥掉 443/80 默认端口。A/B 铁证：旧二进制 + add-header.js 4/4 400，修复版 4/4 200（两边 `/api/scripts` 都确认脚本已加载）。回归 `internal/script/runner_host_test.go` 两条单测。**排障口诀：代理场景下某站点固定 400 而其它站正常，先查请求头是否被钩子回写改了 Host，别只盯规则层。**

**显式代理零鉴权入口不得监听 0.0.0.0（v1.1.20）**：`service.sh` 原用 `-proxy-addr 0.0.0.0:18060`，通配地址把代理绑到本机所有 IPv4 接口，WAN 口若 PPPoE 拨号拿公网 IP，公网可直接当开放跳板用（实测 `10.10.10.6:18060` 从同网段直连即可走完整代理）。WebUI/API 早已用 `__web_bind_addr()` 收紧到 `127.0.0.1`，显式代理是漏掉的那个。修法：新增 `__proxy_bind_addr()`，默认取**排除默认路由出口(ppp/WAN)与回环**的内网接口 IPv4，取不到回退 `127.0.0.1`（安全失败，**绝不回退 0.0.0.0**）；`ports.conf` 可用 `PROXY_BIND=<ip>` 覆盖，`set_proxy_ports` 重写 ports.conf 时必须保留该行否则管理员指定会被冲掉。透明端口 18062 保持 0.0.0.0：它只接 `iptables REDIRECT` 按设备/接口/端口精确引流的包，公网直连取不到 SO_ORIGINAL_DST 会被丢弃，绑单 IP 反而会让 REDIRECT 目的地址对不上。验证判据：mock `ip` 命令断言自动检测排掉 ppp0 公网口与 lo、无内网地址回退 127.0.0.1、PROXY_BIND 覆盖生效；真实二进制 A/B 断言「绑 127.0.0.1 时从另一本机 IP 连不上、绑 0.0.0.0 时能连上」。

**插件页与内嵌 WebUI 操作入口整合（v1.1.21）**：用户指出外层「下载 CA 证书 / 清空流量 / 断点改包」与观测台 WebUI 重复、按钮太多挤窄了 WebUI。先证等价再删：外层 `show TYPE=ca` 优先读 `$DATA_DIR/ca.pem`，与引擎 `-data-dir` 下 `internal/ca` 写的 `ca.pem` 是**同一份**，WebUI 的 `/plugin_proxy/runhooks/api/ca.pem` 也指向它；`clear_flows` 与 WebUI 的清空都是 `DELETE /api/flows`。断点改包在 WebUI「运维工具箱」已有 rewrite 页，外层 `openRewrite` 只是改 hash + 全屏，可删。做法：外层工具栏只留「设置与使用说明」一个按钮，把设置/说明的整块 tab 收进自定义大弹窗(`v-if` + fixed mask, z-index 9500 > 全屏 iframe 9000)且默认 `settingsOpen:false`；iframe 高度从 `calc(100vh - 130px)` 提到 `calc(100vh - 92px)`、下限 600px。全屏/抓包总开关/刷新/设置四个入口移进 WebUI ribbon，靠 `postMessage` 白名单桥接回插件页：**外层只接受 `e.source === iframe.contentWindow` 且 `__netloom===1` 的消息，动作是固定 switch 不是任意方法名**；WebUI 侧 `parentCall()` + `useParentState()` 监听 `e.source === window.parent` 的 state 推送，并在挂载时主动 `state-request` 要一次快照。抓包总开关(`set_capture`：撤 iptables 规则 + 暂停记录)与 WebUI 的「暂停记录」(只 `PUT /api/capture`) **不等价**，不能互相替代，必须桥接。构建链：`npm run build`(tsc -b + vite build) → `rm -rf internal/webui/dist && cp -a web/dist/.` → `make build-go`(Go embed 内嵌新 dist) → 发版。验证用同源反向代理模拟真机 `/plugin_proxy/runhooks/`，CDP 断言 8 个 data-testid 全在、CA href 正确、点四个按钮父页收到对应 action。

**插件页瘦身到只剩 iframe（v1.1.22）**：状态标签、设置入口、浮动退出全屏按钮全移入 WebUI；外层删 header 与按钮行，iframe 高度提到视口减 32px、下限 640px。状态经 postState 推给 WebUI ribbon 的小字标签显示，不增加行高。全屏进出统一走 ribbon 切换按钮与 ESC，提升逻辑未改。设置弹窗里的引擎启停按钮删除，离线态改用抓包总开关（插件脚本内已有拉起兜底）。抓包按钮按开关态切换图标与颜色并带 data-state。语义：抓包开关控制 iptables 80/443 引流规则与记录层暂停，不是开关代理端口。验证：CDP 推 state 做 off/on A/B，断言文案、data-state、class、计算色、SVG 四项都变；再推全屏态点同一按钮确认退出消息。

**设置弹窗「服务与端口」去掉折叠（v1.1.23）**：该区原来是 `<details :open="status !== 1">` + `<summary>` 折叠标题，引擎运行时默认收起，用户要「这行去掉，默认开启」。改成普通常展开 div，删 summary 整行与 `:open` 绑定，同时清理 `.rq-service-summary` / `.rq-service-hint` / `.nl-panel .rq-service-summary` 三条 CSS 和 body 的 `border-top` 分隔线（没有标题行后不需要）。验证：把该块抽成静态 HTML 用 Chromium CDP 断言 `details`/`summary` 不存在、body 高度 > 0、开机自启复选框与 3 个端口输入框及保存按钮都可见。

**订阅兼容 yfamilys 客户端资源（v1.1.24 + v1.1.25）**：用户依次要求 `@url:` 前缀、`qx.conf`/`qx-lite.conf`/`/rule` 规则、以及「客户端资源这 5 类」（ShadowRocket / Loon / Quantumult X / Surge / Stash）。
- v1.1.24：`Manager.Add()` 剥离 `@url:` 前缀；`parseQuanX` 新增 `[filter_remote]`/`[rewrite_remote]` 收集 `RemoteRef`，`Manager.Update()` 用 `expandRemoteRefs` 迭代展开（最多 3 层 / 100 个 URL，seen 去重防循环，`force-policy=REJECT` 标成屏蔽 → `ssl_bypass`）；`DetectFormat` 补 QX 独有段名（只有 `[filter_remote]` 的轻量 conf 不再判 list 把 URL 误读成 IP-CIDR）；`IP-ASN` 解析记录但不适配（`Adapt` 出 warning，引擎无 ASN→IP 数据库）；`filter_local` 的 `final` 行不再误判脚本；订阅上限 8MB→16MB 且超限**明确拒绝**不再静默截断（旧版会把 9.7MB 的 AntiAD.list 切掉半行）。实测 `qx.conf` 展开 33 个远程引用得到 14385 条规则、`qx-lite.conf` 691 条、AntiAD.list 完整 289692 条。
- v1.1.25：5 类页面都是 **HTML 索引页**（不是订阅原文）。`isHTMLIndex`/`parseIndex` 识别并提取 `conf/list/sgmodule/plugin/stoverride/yaml/json` 资源链接（排除广告 JS 和导航锚点，上限 100），复用 `expandRemoteRefs` 展开；新增 `FormatStOverride` + `parseStOverride`（YAML：`script-providers` 的 JS URL → 脚本引用 + `script-response-body` 改写，`rules:` 段按规则解析，`tiles` 磁贴忽略并告警）；`parseSurge`/`parseQuanX` 补 `[URL Rewrite]`/`[Header Rewrite]` 段（Surge `.sgmodule` / Loon `.plugin`）；`parseList` 识别**无段头**的 QX/Loon rewrite 合集（`^pattern$ url 302 target` 或 `^pattern$ 302 target`）。实测 5 个页面均判 `index`（refs 14/100/100/41/100），抽样的 `sgmodule`/`plugin`/`stoverride`/`yaml`/`conf` 都解析出规则/改写/脚本/MITM。
- 关键纪律：订阅解析器保持**纯函数不联网**，所有远程拉取/展开放 `manager`；新增格式先在 `DetectFormat` 加判据再在 `Parse` 分派；改 `parseRuleLine`/`parseList` 的行识别会影响现有 `parse_test.go` 的 Rules/Skipped 断言，必须同步更新并跑全量 `go test ./...`。上线链：`metadata.json` bump → `make version && make build-go` → `cp bin/runhooks ../bins/` → `python3 build.py /tmp/pkg /tmp/out`（包内自检 metadata/内嵌版本/静态）→ commit + push → CI 更新 gh-pages 清单。

**插件管理页在线图标全 404 → 图标本地缓存语义（2026-11-24，后续结论以此为准）**
> **[已作废的初判]** 曾写成「无需改代码，点一次更新软件源即可」——错。真根因是固件脚本代码 bug，必须改固件并重出四包。

- 现象：可安装插件 26 张 logo 全破图，已安装 4 张正常（后者走包内 `/plugins/<name>/logo.png`）。
- 排查路径：`getOnlineLogoUrl(repo.id, item)` → 设备本地 `/plugins/img/<repo_id>/<item.name>.png`；
  `repo.id` 是 **UUID**（`plugin_pgstore show TYPE=onlinePlugins`），不是数字 1；
  `build.py` 产出的 `img.tar.gz`（`./<name>.png`）随 CI 部署到 gh-pages `https://xudingjun3131.github.io/ikuai4-plugins`。
- **真根因**：`usr/ikuai/script/plugin_pgstore.sh` 的 `updateSoftwareSouce()` 在 `wget img.tar.gz`
  失败后仍无条件 `rm -rf $EXT_PLUGIN_FW_DIR/img/$id` 再解压空包 → 本地图标被清空。
- **用户明确要求的语义**：首次拉到就存本地；之后更新失败**保留旧图标**；只有 logo 内容真变了才覆盖。
  不是「加载失败回退到源站 ico」——那个方案已撤销（页面恢复 1601 现役版、`build.py` 去掉 ico 产物）。
- 修复在**固件仓** `/opt/ikuai4-enterprise`（本仓只放插件）：下载 + `tar -tzf` 校验 + 解压到临时 stage
  全成功才逐文件 `cmp -s` 比对覆盖，失败只记 warning 完全不动本地目录；`wget` 超时 10s/1 次 → 15s/2 次。
  交付 `Build202611241037` 四包，真机 9.1 五步升级 1601→1037 验证图标仍 200，详见固件仓 AGENTS.md §38。
- 坑：补丁仓库的 `plugin_pgstore.sh` 是 724 行旧版、固件 rootfs 是 773 行现役版，必须从现役取基底再同步回补丁源。
- 注意：截图地址 `192.168.8.1` 从构建机不可达；那台需各自升级到 1037 固件才生效。

**订阅管理器 P2 健壮性（本仓 runhooks）**：`Manager.Add()` 首拉失败会残留 `rules=0` 坏记录且同 URL 无法重试 →
改为失败回滚（移除记录+重新落盘）。展开大索引页时并发拉源站被 TLS 限流、慢引用排队 >240s →
加 `fetchSem`（`maxConcurrentFetches=6`）有界并发闸门与 `Update` 整体 `updateTimeout=120s`（单条 client 仍 30s），
`sync.Once` 惰性初始化兼容测试直接构造。回归 `p2_regression_test.go`，全量 `go test ./...` 全绿。



**NetFence v1.1.2 引擎优化（2026-11-25）**：`Lookup` 去掉 Split/Join 改按字节索引切后缀
(零分配, 基准 0 allocs/op)；`ParseList` 逐行锁改整段一次锁 + wildcard 集合去重；
API 统一 body 上限与空列表落盘前拒绝；HTTP 补读写超时；TCP/53 Accept 临时错误退避重试。
踩坑: 优化 Lookup 时让 `d` 自身迭代会破坏后面 wildcard 循环所需的完整域名, 必须用局部 `cand`；
`WriteListFile` 被 lists(域名) 与 threat(IP/CIDR) 共用, 空条目校验只能放 lists 端点,
放通用函数会误伤 threat 写入(实测 `203.0.113.0/24` 被 ParseList 当 URL 规则跳过导致 n=0)。
发布链: 改 metadata.version → `cd go && make build-go` → 复制 `go/bin/netfenced` 到
`bins/netfence-x86_64` → `build.py` version-gate 校验内嵌版本 → 打 ipk → 传 server 工作区。

**NetFence v1.1.3 页面视觉层（2026-11-26）**：用户要求「悬浮展开去掉 + 布局太丑」。
悬浮展开 = `.nf-actions-hint` 与 `.nf-panel>.nf-tip:not([style])` 的单行省略 + `:hover`
展开 + `::after{content:悬停展开}` 角标；新 CSS 全部删除，说明直接完整呈现。
布局改 CSS Grid：KPI `repeat(5,minmax(0,1fr))`、tab `repeat(8,minmax(0,1fr))` 分段控件、
分区标题行（::before 竖条 + ::after 细线）、卡片化表格（border-collapse:separate + 圆角）、
统一 8px 间距与 1180/820 响应式。**纪律：CSS-only，不动 DOM/Vue/文案/后端**；
用 `git show HEAD:...` 对比各绑定数量逐字一致来自证。自测用 `chromium --headless
--screenshot` 真渲染 + 裁剪放大 tesseract OCR 验证说明全文没被截断（vision_analyze 超时不可靠）。
注意 `::after` 仍用于分区标题细线，别误判成悬停角标残留。

**NetLoom v1.1.27 「编写」页背景过黑修复（2026-11-26）**：用户报「运维工具箱下面的编写背景太黑看不清」。
「编写」= React 观测台 SPA 的 `tool=rest` 子页（源码 `go/web/src/components/rest-panel.tsx`），
不是插件页 `html/index.html`。根因: 该页硬编码深色底 `bg-[#0b0f17]`/`bg-[#0d1118]`/
`bg-[#121826]`/`bg-[#0a0e16]`, 而全站 `:root` 是 `color-scheme:light`、`--foreground:#16241f`
深色字 —— 黑底深字对比度约 1.2:1, 文字几乎不可见; 且 `text-emerald-100`/`text-orange-300` 等
浅色强调字只在深底成立。修法: 背景统一 `bg-white`/`bg-[#f7faf8]`, 文字回 `text-foreground`,
强调色换深色系(emerald-700/orange-600/rose-600/amber-700/sky-700), 与工具箱其它页一致。
纯 className 改动, 逻辑/API/data-testid 不变。
**构建链(容易漏)**: 改 `web/src/**` 后必须 `cd go/web && npm run build` →
`rm -rf internal/webui/dist && cp -a web/dist/. internal/webui/dist/`（Go `//go:embed all:dist`
读的是复制后的目录, 不是 web/dist）→ 改 `metadata.json` version → `cd go && make build-go`
→ `cp bin/runhooks ../bins/runhooks-x86_64` → `build.py` version-gate 打包。
只改 TSX 不重编引擎, 设备加载的仍是旧内嵌前端(D-01 同类坑)。
**自测**: `dist/index.html` 资源路径带 `/plugin_proxy/runhooks/` 前缀, 本地静态 server 必须
在 handler 里剥掉该前缀, 否则 JS 404、React 不挂载(截图全白、DOM 只有空 #root)。
用 `#tool=rest` hash 深链直达「编写」页, Chromium `--headless --virtual-time-budget=8000
--window-size=1280,900 --screenshot` 真渲染; PIL 主体灰度均值 62.1(旧) → 248.0(新),
裁剪放大 tesseract OCR 从几乎读不出到可读出 GET/URL/发送/集合/Params-Headers-Body-Auth-Env/RESPONSE。

**NetLoom v1.1.28 代理「部分网站打不开」根因（2026-11-26）**：用户报开启代理后
github.com / v2ex.com / google.com 打不开, x.com 能打开。
真机实证链: curl 走 192.168.9.1:18060 加 -k 四域名全 200/301 → 隧道没问题;
不带 -k 报 self signed certificate in certificate chain; Playwright(Chromium +
proxy) 在 CA 未信任时四域名**全部** net::ERR_CERT_AUTHORITY_INVALID, 信任 CA 后
github/google 200 → 差异不是代理代码按域名区分, 而是 **HSTS 站点证书错误不允许点
「继续前往」, 非 HSTS 站点可手动绕过**(x.com)。
再查 openssl s_client 取 MITM leaf: 当前 UTC 11-26 06:56, 证书
notBefore=11-24 20:44 GMT / notAfter=11-25 20:49 GMT → **已过期约 10 小时**。
根因在 `internal/ca/ca.go`: `leafValidFor=24h`, `mintLeaf` 每次签发 NotAfter=now+24h,
但 `Certificate()` 命中内存 `leaves` 缓存直接返回、**从不检查 NotAfter**。
引擎连续运行 >24h 后所有 MITM 证书过期 → ERR_CERT_DATE_INVALID;
HSTS 站点硬失败, 非 HSTS 可绕过 → 正好复现用户现象。
修法: 缓存命中先 `leafNeedsRefresh(cert, now)`(已过期 / 剩余<1h / Leaf 为 nil /
NotBefore 在未来 都重签), 写锁内 double-check 防并发重复重签; 未过期仍复用同指针。
新增 3 个回归测试(过期重签、临近过期提前重签、fresh 缓存不破坏), FAIL→PASS 坐实。
**通用教训**: MITM 代理的短期 leaf 证书 + 永久内存缓存 = 定时炸弹; 现场报「部分站点
打不开、部分能开」先查证书 NotAfter 与 HSTS, 别先怀疑按域名的规则/ACL。
诊断命令: `openssl s_client -proxy <router>:18060 -connect host:443 -servername host |
openssl x509 -noout -dates`; 浏览器路径用 Playwright proxy + ignoreHTTPSErrors 两组对照。
另: `Test_Engine_WS_captures_frames` 是预存时序 flaky(全量 ./... 偶发, 单独跑稳定
PASS; HEAD 版全量 3 次也 FAIL 1 次), 与 ca 改动无关, 别误判为回归。

**NetLoom v1.1.29 ribbon 按钮顺序（2026-11-26）**：admin 要求「全屏/退出全屏按钮放到最右边,
也就是 CA 的后面」。按钮在 React 观测台 `go/web/src/components/console-shell.tsx` 的
`nl-ribbon-actions` 里（不是插件页 `html/index.html`；后者 line 487 注释已说明浮动退出
按钮早已删除, 全屏切换统一由 WebUI ribbon 或 ESC 完成）。
旧顺序 parent-capture / parent-refresh / **parent-fullscreen** / parent-settings /
toggle-pause / clear-flows / export-har / download-ca；
新顺序把 parent-fullscreen 整块移到 download-ca 之后（DOM 顺序即 flex 视觉顺序）。
**纪律**: 调整 ribbon 顺序只改 TSX 按钮块位置, 不动 data-testid / aria-label / onClick；
自测用 Chromium 真渲染读 `.nl-ribbon-actions [data-testid]` 的 `getBoundingClientRect().x`
比对, 比只 grep 源码更硬（本次 x: CA=1288, 全屏=1386, 且为最后一个）。
历史注释 `[fs-exit-not-over-ca]`(html/index.html:133) 说的是旧浮动按钮压住 CA 按钮,
与 ribbon 内相邻排列无关, 不要误以为要改插件页。

**NetLoom v1.1.30 设置项迁入运维工具箱（2026-11-28）**：admin 要求「设置里面的所有选项都搬到
运维工具箱里面去, 不是简单搬移, 是要页面适配」。
「设置」原是插件页 Vue 弹窗 `#rq-settings`(7 个横排 tab: 服务与端口/使用说明/观测设备/
网络范围/解密范围/记录范围/规则订阅), 「运维工具箱」是 React iframe 内的 toolbox view。
关键约束: 固件 API(`/Action/call` + callPlugin)只存在于插件页, React iframe 里只有引擎 REST API,
所以必须桥接而不是复制 DOM。
实现:
- React 新增 `components/settings-panel.tsx`, 左分区导航 + 右卡片栅格表单(复用 nl-rw 视觉语言 +
  新增 .nl-set-* CSS), 7 分区各自独立保存; 不是把原弹窗塞进 iframe。
- `lib/parent-bridge.ts` 加 SettingsSnapshot 类型 + requestSettings/applySettings/settingsAction;
  父页面 message handler 加白名单 case: settings-request(打包配置快照)、settings-apply
  (section 白名单写回 Vue data 后调原有 save* 方法)、settings-action(name 白名单代理即时动作)。
  所有固件调用仍复用原 Vue 方法, 未新增 API 路径。
- `console-shell.tsx` ToolId/TOOLS 加 settings, `App.tsx` TOOL_HASH 加 settings 并渲染面板。
- 原弹窗 DOM(273 行)、悬停展开/弹窗死 CSS 删除; 父页面离线入口与 ribbon 的 parent-settings
  都改走 `openSettings()`: 引擎未启动时先 setCapture(true) 拉起, 再用 `#tool=settings` 深链,
  否则 iframe 未渲染会显示连接拒绝错误页。
**踩坑**: ① 工具箱设置页不能只在 iframe 里做静态表单, 必须有父页面快照回读 + 动作代理,
  且 section/name 必须白名单(原注释已强调不接任意方法名); ② 引擎未启动时 iframe 是 v-if 隐藏的,
  离线入口直接深链无效, 必须先拉起引擎; ③ 解密范围与记录范围在父页面共用 saveScope(),
  两个分区保存都要发全量 scope 字段, 只发半边会把另一半清空; ④ 自测桥接必须构造父页面 + iframe
  双层(standalone 顶层时 parentCall 会 no-op), 从父页面向 iframe 发 type=settings 快照才符合
  e.source===window.parent 校验。

**NetLoom v1.1.31 设置改横向 tab + 去重（2026-11-28）**：admin 要求删掉 ribbon 顶部设置按钮、
不要独立「设置」聚合页、把设置各组变成横向 tab 挂在运维工具箱下面, 并指出「订阅重复」。
- `console-shell.tsx`: 删 parent-settings 按钮; ToolId/TOOLS 从 7 项(含 settings 聚合)改为
  12 个横向 tab(原 6 + service/help/devices/network/decrypt/record); `.nl-deck-sub` 加
  overflow-x:auto + flex-wrap:nowrap 让 12 个 tab 横向滚动不换行。
- 去重依据: 工具箱「订阅」= SubsPanel 走 `/api/subscriptions`(引擎 REST),
  设置「规则订阅」= Vue 走固件 `sub_add` 等转同一个 subscription.Manager, 同一份数据;
  保留工具箱原有 subs tab, 删 SettingsPanel 里的订阅分区(含 subForm/SubEntry/明细 UI)。
- `settings-panel.tsx` 改为接受 `section` prop(由 App 按 tool 传入), 删左分区导航 aside,
  改单栏 `.nl-set--single`; App 的 TOOL_HASH 与渲染同步加 6 个分区。
- **④ 修复(测试侧 v1.1.30 判 FAIL 的项)**: 离线点设置 → setCapture(true) → loadInitData
  成功回调会重写 uiUrl, 旧实现把 `#tool=` 深链抹掉。并行改动已抽出 `baseUiUrl()` /
  `toolHash()`, loadInitData 用 `baseUiUrl() + toolHash()`; 本次把 openSettings 深链从
  `#tool=settings` 改成 `#tool=service`(聚合页已删), 并修掉并行改动遗留的裸 `base` 变量
  (会 ReferenceError)。`shell_deeplink_harness.cjs` 断言同步改为 service 后三场景全 PASS。
**踩坑**: ① 多 agent 并行改同一 html/index.html 时, 先 grep 核对方新增/删除的标识符再 patch,
  别按记忆里的旧文本硬替; ② 断言脚本里的旧 hash 目标会随设计变更过期, 要同步更新否则 PASS
  变 FAIL 被误判为缺陷; ③ 去重前先确认两个 UI 操作的是不是同一份后端数据(本例都是
  subscription.Manager), 别凭名字相同就删。

**NetLoom v1.1.32 tab 排序**：TOOLS 数组顺序即视觉顺序，也是 `#tool=` 深链可选值；调整顺序时只需重排该数组（TOOL_HASH 不动），并真渲染核对 12 项顺序 + hash 选中态。用户指定「服务与端口」固定最后，其余按估计频次：看数据(浏览) > 管规则/订阅 > 选设备 > 调试(断点改包/编写) > 范围配置 > 脚本 > 说明。


## OpenClash 插件 11-29/30 修复串（v1.0.1 → v1.0.6，2026-11-30 汇总）

「本次修复以及之前的 bug 修复」涉及的插件侧全部改动，按提交顺序。每版均有 `docs/` 报告，发布链四步实测数值在 v1.0.3 / v1.0.5 / v1.0.6 报告里补齐。

| commit | 版本 | 修复 |
| --- | --- | --- |
| `723f7a8` | v1.0.1 | 管理页三动作 204 空 body 误报失败 + `mode` 状态对齐；**发布链补齐**（commit → push → CI 全量重建 → 部署 gh-pages）。真机装不上 1.0.1 的根因是上一轮只出交付件、没提交没推送、CI 未触发、gh-pages 仍是 1.0.0 |
| `3ccdbc8` | v1.0.2 | ① 前端 `parseResp`：502 纯文本 `plugin web ui not available` / 204 空 body / HTML 登录页 / 非 JSON 分别处理，不再一律 `JSON.parse` 抛 SyntaxError，给中文可读提示；② `install.sh` 升级/安装后**无条件 start**，不再依赖 `autostart` 文件（升级后停机窗口）；③ `service.sh __show_data()` 在 `__alive` 时调 `__write_port_file` 自愈 `/tmp/iktmp` RAM 盘端口文件被清理导致的 `/plugin_proxy` 502 |
| `f7d8164` | v1.0.3 | 页面平铺盛满左右（`.oc-wrap`）、订阅操作列 `.ops` 不换行、启用改绿红左右滑动开关（`.sw` 52×26；绿 `rgb(34,160,107)` 滑块 `left:29px` / 红 `rgb(217,69,61)` 滑块 `left:3px`） |
| `c371c11` | v1.0.4 | 长列表滚动裁切：`#app.oc-wrap` 自带全屏滚动容器 |
| `4a993d6` | v1.0.5 | 配置页从裸 `config.yaml` 文本框改**表单化常规项**（`.cfg-grid`）+ 保留原文高级入口；运行模式 `cfgForm.mode` 规则 / 全局 / 直连三档即时切换 |
| `5cbcdfe` | v1.0.6 | 配置细化到 56 项，覆盖 fake-ip / TUN / 透明代理，默认不用 fake-ip |

- 当前 `plugins/openclash/metadata.json` `version=1.0.6`、`upgradetype=upgrade`；线上清单以 gh-pages `plugins.json` 为准。
- v1.0.1 发布链实测：push `9c57278..723f7a8 main`、CI run `46264240549` completed success、deploy `8bccfec`、线上 `plugins.json` `version=1.0.1`/`build=202611291249`、ipk 200 / `28,744,206 B`、md5 `fbbb3c44bd78181e7128789f5b73052e`。

**验证口径**：Go 用 `GO=/usr/local/go/bin/go`（`go` 不在 PATH）跑 `test ./... -count=1` / `vet ./...` / `test -race ./...` 全绿；`bash -n service.sh install.sh`；真 Chromium + 真 Vue2 本地镜像量测 1920 / 1280 / 1024 三档 viewport（同一行、绿红颜色、滑块位置）ALL PASS；`parseResp` harness 覆盖 502 / 204 / 合法 JSON / 非 JSON / HTML 登录页全分支 PASS；Node `toggleSub` harness 测成功与失败回滚。

**踩坑**：① 发布链必须走完四步，gh-pages CDN 首探 404 是传播滞后、重探 200，别判 FAIL；② 配置表单化复用 `GET/PUT /api/config` **全量 map 回写**，保留 `proxies`/`rules`/`secret`，只发半边会清空另一半；③ `metadata.json` 的 `releasenotes`/`upgradetype` 禁止 `"`、`\`、`\n`、`\r`、反引号、`$`（固件 `plugin_pgstore.sh` 用 jq 字符串插值，会注入）；④ 静态 CSS 检查不如真 Vue2 渲染量测可信，本地镜像要补齐设备上的 `vue.js` / `plugin.css` / `element.js` / `element.css`；⑤ 多 agent 并行改 `index.html` 时先 grep 核对方新增/删除的标识符再 patch，别按记忆里的旧文本硬替。

**与固件侧的边界**：OpenClash 插件与「首页应用/协议流量排行为空」无关（那是 `ik_core.ko` + 无真实 LAN 终端的事，见 `/opt/ikuai4-enterprise/AGENTS.md` §41）。别把插件诊断通道当成固件修复方案。


## FakeSIP 伪装插件（2026-12-01，v1.0.0）

管理员给 <https://github.com/MikeWang000000/FakeSIP>，要求「分析仓库 + 主要实现解锁运营商限速 + 做一个插件出来」。
先明确：**FakeSIP 不是 Clash 的 fake-ip DNS**，是伪造 SIP 协议报文；`README.md` 一句话
「Disguise your UDP traffic as SIP protocol to evade DPI detection, using NFQUEUE」。

**上游代码结论**（逐文件读完，细节在 `plugins/fakesip/README.md`）：
`nftables/iptables` 把每条 UDP 连接**前 5 个包**（`ct packets 1-5` / `connbytes 1:5`）送 NFQUEUE 513，
`src/rawsend.c fs_rawsend_handle()` 在同五元组上额外注入 N 份（默认 2）**低 TTL(默认 3) 的 SIP INVITE** 包
（入站注入反向包、出站注入同向包），真实包一律 `NF_ACCEPT` 不改写。
让运营商 DPI 把该流误分类为 VoIP 从而放开限速；低 TTL 保证伪装包到不了对端，
规则链 drop `icmp type time-exceeded` 避免暴露，`SO_MARK=0x10000` 防自造包回环。
`payload.c` 用随机 branch/tag/Call-ID 与 TEST-NET 地址防固定指纹。
读代码发现：`fs_srcinfo_put()` 全仓无调用点（`-y` 动态 TTL 对出站实际不生效）、
出站手动重发原包后又 `NF_ACCEPT`（可能双发）、IPv6 UDP len 未 `htons`、`nft6` 规则重复执行。

**移植决策**：iKuai 加固固件有 `libxt_NFQUEUE.so` / `libnetfilter_queue.so.1`，
但**没有 `libxt_connbytes.so`、没有 `nft` 命令**，内核 `nfnetlink_queue` 是否内建不可确认 →
直接编上游 C 版会卡在 `-m connbytes` 规则。故用 **Go 静态二进制 + AF_PACKET 旁路抓包** 复刻：
用户态流表替代 connbytes，不改防火墙规则、不依赖 NFQUEUE 模块，也不与 `ik_core.ko` 的 netfilter hook 冲突。
保留：只处理 UDP / 每流前 5 包 / 双向注入语义 / 私有与非 GUA 排除 / SIP INVITE 报文与随机化 /
TTL 3 × repeat 2 / 真实包不动。差异与配置映射见 README §6。

**纪律**：
- 遇到「上游依赖的固件模块缺失」，先查固件里到底有什么再决定重写路径，别硬编 C 版赌规则能装上。
- 旁路抓包看不到内核 mark，防自造包回环要改用「TTL == 配置值 且 payload 与自造任一份完全相同」。
  AF_PACKET 在接口上看到的是 SNAT 之后的真实帧，所以不需要自己处理 SNAT，也不要重发原包。
- 插件外壳照 openclash 契约：`install.sh` 装完无条件 start（autostart 只管开机）、
  `service.sh` 每次 `show` 重建 `/tmp/iktmp/plugin_web/<name>` 端口文件（RAM 盘会被清理）、
  Vue 2 静态资源用 `../../static/js/vue.js` 相对路径、管理口按 BUILD_DATE 决定绑回环。
- `build.py` 有 `check_engine_version` 门禁：`-X main.Version=` 必须与 `metadata.version` 逐字节一致，
  改版本必须重编 Go 引擎。`releasenotes` 禁裸双引号/反斜杠/换行/反引号/`$`（jq 注入）。
- 前端 `--dump-dom` 看不到 `v-model` 写进 DOM property 的值，验证配置回填要读 `#app.__vue__` 实例，
  别用 `value="3"` 这类 attribute 判据误判 FAIL。

**验证**：`go vet` / `go test` / `go test -race` 全绿；静态 `CGO_ENABLED=0` 二进制 6MB；
构建机端到端实跑 6 条 UDP 流 → `injected=12`、`errors=0`，热重载/端口文件/400 校验/停止全过；
真 Chromium + 固件 Vue 2 渲染 13 项 ALL PASS；`validate_metadata` 与 `check_engine_version` 双门禁过，
ipk 包内 6 个文件路径齐备。**未在 iKuai 真机刷入验证**（AF_PACKET 权限、接口名、实际解锁效果待真机）。
交付件已同步 `/opt/ikuai4/fakesip/`。

## FakeSIP v1.0.2 补齐开机自启（2026-12-02）

admin「fakesip 没有开机自启动选项，和其他插件保持一致」。

- **先查后端再补 UI**：`script/service.sh` 早已有 `set_auto_start()` 与 `__show_data()` 回读
  `autostart`，`func_api.sh` 也能分发这两个 action；缺的只是页面从不调 `/Action/call`
  （它只走 `/plugin_proxy/fakesip/api/*` 引擎内部接口）和 `install.sh` 的 `boot` 分支无条件 start。
  别急着新加 Go 端点或改 service.sh。对照 NetFence 的 `.el-checkbox` +
  `show TYPE=data` 回填 + `set_auto_start {enabled}` 照抄即可。
- **boot 与其它安装类型必须分开**：框架每次开机跑 `install.sh boot`，
  `new/upgrade/reinstall` 是安装/升级。`boot` 只按 `-f .../autostart` 拉起，
  其余仍按 BUG-2 纪律无条件拉回运行态；否则「关掉自启」在开机后毫无作用。
- **连带修**：`uninstall.sh` 是 `install.sh` 的软链，`case "$1" in uninstall|remove)`
  在软链调用时 `$1` 为空 → 落进 install 分支把插件重装一遍；必须按 `BASH_SOURCE`
  的文件名判定（NetFence 同款）。`__uninstall()` 还要清 `$INSTALL_DIR` 本身。
- **版本门禁**：前端/脚本改动只要 bump metadata.version，
  `check_engine_version` 就要求 Go 二进制内嵌 `-X main.Version=<ver>` 一致，
  必须重编引擎（只注入版本号，逻辑零改动）再打包；不 bump 则设备不提示更新、用户拿不到修复。
- **验证**：真 Chromium UI 两向 A/B（autostart=1/0 回填与切换）、真框架 chroot 下
  `set_auto_start`/`show` 回读与 boot 三分支（无标志 0 次 / 有标志 1 次 / upgrade 1 次）、
  Go test/vet/race、`bash -n`、包内 10 项断言、线上 ipk 六文件逐字节一致。
  CI `46779985912` success，gh-pages fakesip `1.0.2 / Build202612020035 / upgrade`；
  **真机未验**（测试侧当时在做固件 0756 只读侦察）。详见
  `docs/FIX-REPORT-2026-12-02-fakesip-v1.0.2-autostart.md`。


## openclash 开机自启动关闭后仍自动启动（2026-12-02，全量 31 插件生命周期核查）

admin「还有些插件的比如 openclash 的开机自启动关闭后还是一样会自动服务启动，其他插件可能也有类似问题」。

- **开机的唯一拉起入口是 `install.sh boot`**：固件 `init_plugins.sh boot()` 对每个已装插件只跑
  `$script boot`，`rc` / `monitor_process.sh` 没有插件 watchdog 自动拉起。所以「关了自启仍启动」
  只可能是该插件 `install()` 不读 autostart 标志就无条件 start。
- **根因**：openclash `service.sh` 的 `set_auto_start()` 写 `$DATA_DIR/autostart`、
  `__show_data()` 读同一文件，读写一致、`show()` 也不拉起；缺的是 install.sh 的消费者。
  旧 `install()` 不区分类型无条件 start，`boot` 也走它 → 开关形同虚设。这与 fakesip v1.0.1 同类，
  fakesip v1.0.2 修过时漏了 openclash。
- **修法**：`install()` 加 `local type="${1-boot}"`，`boot` 只按 autostart 标志拉起，
  `new/upgrade/reinstall` 仍按 BUG-2 纪律无条件 start；结尾分发必须改成
  **`install "${1-boot}"`**——旧写法不传参，install() 里 `$1` 为空被默认成 boot，升级会被误判成开机，
  等于把「升级后引擎停机 502」引回来。
- **全量核查分类**（真框架 chroot + 桩 service.sh 数 start 调用，boot 无标志/有标志）：
  16 个插件 0/1 正确（adguard/clash/ddnsgo/fakesip/gecoos/lucky/netfence/openp2p/reqable/runhooks/
  socks5/uu/vidblock/vnt/vnts/vremote）；**openclash 1/1 关不掉 → 修复后 0/1**；
  14 个 0/0 且无 autostart 读写与页面开关（frpc/frps/linkease/mds/npc/nps/pppoe-scan/smartdns/
  socat/socks5-extapi/syslog/tailscale/vlmcsd/zerotier），非本次症状。
- **相邻缺陷未改**：那 16 个正确插件多数不区分 boot 与其它类型，autostart=0 时 `upgrade` 也按标志
  不启动（BUG-2 反例）；统一收敛需 16 个插件 bump 版本，超本轮范围，按实标注交 admin 定。
- **版本合并**：本版 openclash **v1.0.12** 同时带上此前已验证但未发布的工作线
  （BUG-OC1011-1：`service.sh` self-locate 在 ikcommon source 场景把 INSTALL_DIR 推成根导致
  transparent.sh 500）；本轮只新增 install.sh 生命周期修复与 releasenotes 说明，未改那条工作线源码。
- **验证**：`bash -n`、Go test/vet/race、引擎 1.0.12 版本门禁、四类型×两标志矩阵
  （boot 0/1，new/upgrade/reinstall 1/1）、全量 31 插件 boot 矩阵无回归。
  **真机未验**（关自启→重启→保持停止需真机重启 A/B），按挂账口径交测试。详见
  `docs/FIX-REPORT-2026-12-02-openclash-autostart-boot-matrix.md`。

## 2026-12-04 当前交付与真实页面验收纪律

- 当前发布版本：OpenClash **1.0.16**、NetLoom/runhooks **1.1.34**、FakeSIP **1.0.7**。版本只以本仓 `metadata.json`、线上 `plugins.json` 和实际下载 ipk 三方一致为准；同版本号但包内容不同仍属于发布事故，必须升 patch 重新发布，不能让设备用旧中间包覆盖正式版。
- OpenClash 的 Mihomo 配置统一走 MetaCubeXD；插件页「规则」只保留自定义规则编辑，连接与内核规则列表已删除。MetaCubeXD 只保留新窗口入口，配置 PATCH 做嵌套合并与持久化，tun/dns/sniffer 等键触发内核热重载，`external-controller/secret` 由插件保护。
- MetaCubeXD 自动后端由 `serveDashboard` 注入。`endpointList` 用 JSON 数组，**`selectedEndpoint` 必须写纯字符串 ID，不能用 `JSON.stringify(id)`**；后者会把 ID 变成带引号字符串，导致真机仍停在后端输入页。面板更新优先软件源 CDN `dashboard/mxd.json` + `mxd.tgz` 并校验 SHA256，GitHub 仅作回退；HTML/SW/config 禁止长缓存，更新后清旧 SW。
- NetLoom 运维工具箱当前 12 个唯一 tab，末尾固定为「脚本 → 订阅 → 服务与端口 → 使用说明」；hash 使用 `#tool=<id>`。使用说明覆盖 Windows、macOS、Linux、Android 非 Root/Root 的 CA 安装，必须明确用户 CA、系统 CA、Firefox 独立证书库和证书固定边界。
- FakeSIP 是独立 Go/AF_PACKET 实现，不是直接编译上游 C/NFQUEUE。当前管理口只绑回环，新装默认 `enabled=false`；页面顶部 start/stop 走 `/Action/call plugin_fakesip`，不能调用只有活进程才提供的 `/api/engine/start`。
- FakeSIP 进程治理由引擎在管理口监听成功后自行写真实 PID，health 同步返回 PID；服务脚本用 `/proc/[0-9]*/exe` 识别当前和历史安装路径下的 `*/fakesip/bin/fakesipd`，可清理旧存储路径及 deleted inode。**不要依赖 `start-stop-daemon -b -m` 的包装 PID**。完整 stdio 重定向的后台启动必须经真机 Action 超时/PID/停止三连验证，不能只凭本机编译判断。
- 真实浏览器验收必须走完整宿主路径：登录 → `#/pluginStore` → 已安装插件 → 打开插件 → 操作详情/多层 iframe → 返回列表。只打开 `/plugin_proxy/<name>/` 独立面板不算覆盖插件详情页。检查实际 DOM、计算样式、后端前后状态、脚本错误和混屏；截图用图片显示工具直接展示，不能只给 `.work` 相对路径。
- 192.168.9.1 当前配套固件为 Build202612040857。OpenClash 三模式与显式代理、MetaCubeXD 配置页、CDN 更新、NetLoom 工具箱与 CA 下载、FakeSIP 离线启动/停止及 PID 一致性均已做真机验证；FakeSIP 的 DPI 绕过或解除限速效果仍未证明，协议排行具体名称仍需真实 LAN 终端流量复验。

## 2026-12-07 NetLoom v1.1.45 P0/P1 性能缺陷修复（commit 5298ae1）

- **P0-1 根因**：`internal/proxy/capture.go` 的 `snapshotBody` 对响应体无条件 `io.ReadAll`，128MiB 响应会把堆放大 146MiB，是「经常性卡顿/内存耗尽」的头号候选。修法：读满 maxBody 后改**流式转发**（`bodyWithLimit` 返回 `size=-1` 表示未知长度），`engine.go` 仅在 `size>=0` 时改写 Content-Length/Transfer-Encoding，size 为负时按上游原样透传；小 body 路径行为完全不变。勿重蹈：再改 forward 逻辑必须保留 CL/TE 一致性，否则客户端 hung。
- **P0-2 根因**：`internal/store/history.go` 每条 flow 同步 `json.Marshal` 全量 request/response body([]byte→base64) 追加写盘（单条 2.67MiB），且文件无上限、无轮转、`ReplayInto` 无调用点纯损耗。修法：落盘前 `historyMeta()` 剥 Body/WSFrames 只留元数据、8MiB 封顶轮转（`.1` 冷备）、复用已开 fd；热 ring buffer 内仍存完整 body，详情端点可取。`NewHistory` 默认即 `NewHistoryBounded(8MiB)`，生产无需改 app.go。
- **P1-1 契约变更（重要，前端必须同步）**：`/api/flows` 与 SSE `flow.added/updated` 改用 `flowToSummaryDTO`（**不含 body/bodyDisplay/WSFrames**，元数据/headers/size/truncated/domain 全保留）；新增 `limit/offset` 分页与 `total`（limit<=0 兼容旧客户端不截断，但仍是精简 DTO）；完整 body 只在 `/api/flows/<id>` 返回，前端 `use-flows.ts` 选中时按需 `fetchFlowDetail(id)` 拉详情并合并进 `selected`，SSE 命中当前选中项时刷新详情。勿重蹈：只改后端精简列表而不改前端，详情面板会空白；旧契约测试 `Test_ListFlows_returns_flows_wrapper_json` 已按新契约更新（列表断言不含 body、详情断言含 base64），别把「删断言」当修法。
- **P1-3**：`internal/api/display.go` 的 gzip/deflate/br/zstd 展示解压用 `readBounded` 2MiB 上限（压缩炸弹防护），超限返回错误、bodyDisplay 回退原始字节；正常小响应不误伤。
- **发布/验证纪律**：改 `web/src` 必须 `npm run build` → 整目录拷 `internal/webui/dist/` → `make build-go`（VERSION 单点读 metadata）→ `build.py` version-gate；只重建 `web/dist` 不重编 Go embed 会发旧 UI。缺陷先写会 FAIL 的回归测试坐实（P0-2 两例、P1 三例、炸弹一例均先真实 FAIL 再转 PASS），全量 `go test ./...`/`go vet`/`-race` 绿、`tsc`+`vite` 绿、**真 Chromium E2E** 列表无 body + 点行触发详情请求 + 响应 tab 渲染 sentinel PASS。真机 `plugin_pgstore updateSoftwareSouce`→`show` 读 `newversion`→`upgrade_online {name:runhooks}`，func_name **不是 `plugin_man`**（后者 1003 Access denied）。
- 交付文档 `/opt/ikuai4/NETLOOM-1.1.45-PERF-FIX-DELIVERY-2026-12-07.md`；gh-pages `1.1.45/Build202612070541`；真机回读列表无 body、详情含 body、分页生效、perfdiag 200。**代码层闭环 ≠ 卡顿主线现场验收闭环**：真机仅造 1 条 50B 流，未采高 QPS/大响应/开-关两态 RSS·CPU·history 差分，整版签收归监工/群主。

## 2026-12-07 NetLoom v1.1.46 深度性能优化（commit 7582f80）

- **承接归因**：`NETLOOM-CPU-MEM-DEEP-ANALYSIS-2026-12-07.md` 实测认定「吃 CPU」主因**不在记录层**——同流量 paused=true（不记录）转发 216MiB 仍 `totalAlloc +110MiB / numGC +24`。主因是转发/捕获缓冲的瞬时垃圾触发 GC，其次是 TLS 双握手与连接池；内存主因是环缓冲只有条数上限。勿重蹈：再拿「静置 vs 造流」当「记录开/关」对照。
- **P0-a 字节预算**：`Store.SetByteBudget` + `usedBytes`/`flowBytes` 记账，`Add` 先记账再淘汰、`Update` 重算、`Clear` 归零、`evictLocked` 淘汰时减账；`config` 加 `-max-store-bytes`（默认 128MiB，turbo 32MiB），`app.go` 接入。**service.sh 不传该 flag 也生效**（默认值）。这封住了默认 5000×2MiB=9.8GiB 在 1.8GB 设备上的 OOM。
- **P0-b 列表零拷贝**：`ListMeta()` 返回浅快照（Body/WSFrames 置 nil，Headers/Tags 只读共享），仅 `/api/flows` 用；`export.go`/`mcp` 仍需完整 body，保持 `List()` 不变。**别把 ListMeta 的返回值交给会修改 Flow 的代码**（与 store 共享 map）。实测 200 条 400MiB/457ms→0.1MiB/152µs。
- **P0-c 两段精确读**：`snapshotBodyEx` 用 64KiB 探测；流在探测段内结束→精确拷贝小 body（旧行为、CL 精确改写不变）；确认大 body 才 `make(max+1)` + `io.ReadFull` 一次读满，避免 `io.ReadAll(LimitReader)` 从 512B 倍增制造的 ~6MiB 垃圾。`cap := head[:max:max]` 与 `MultiReader` 共享前缀数组（三索引限 cap 防 append 覆写）。改这里**必须回归 CL/TE 契约**（`engine_test` + `perf_defect_test` 已有覆盖，`streamed/size=-1` 语义不能破）。
- **P1-a/P1-d**：Transport `MaxIdleConns=256`/`MaxIdleConnsPerHost=32`（默认 2 会反复 TLS 握手）；`hasSubscribers()` 为假时 Add/Update 不 clone 完整 body，history 直接传 store 内值（`historyMeta` 在副本上剥 body，安全）。
- **验证纪律**：4 项回归测试先真实 FAIL 再 PASS；全量 `go test`/`vet`/`-race` 绿；本机严格 A/B 同 216MiB 流量 `numGC 24→7`、`totalAlloc 110→22.4MiB`、`cpuJiff 82→56`、RSS 31.6→23.5MB。真机 1.1.46 契约回读全通过、现场 `paused` 还原。
- **边界**：版本链 1.1.45→1.1.46 前移会打断测试侧在跑的 1.1.45 验收，按 §24 旧版 PASS 不迁移，需以 1.1.46 重跑。未做：CA leaf LRU、规则链只读快照、WS 增量节流、真机默认 turbo、ring 索引。交付文档 `/opt/ikuai4/NETLOOM-1.1.46-PERF-OPT-DELIVERY-2026-12-07.md`，gh-pages `1.1.46/Build202612070713`。

## 2026-12-07 NetLoom v1.1.47 移除 CA 说明页示例 APK 下载（commit c4a3ec6）

- **决策依据**：核实确认非 Root 安卓**装任何插件 APK 都不能让其它 App 信任 CA**（Android 7+ targetSdk≥24 只信系统 CA；系统证书目录只读，14+ 在不可变 APEX；`DevicePolicyManager.installCaCert` 装的仍是用户 CA 且需 Device Owner）。1.1.42 挂的改包样本 APK 用 TEMP 自签 CA + debug 签名、非设备 CA，留着误导，群主指令删除。
- **改动**：删 `ANDROID_SAMPLE_APK_URL`、`<a data-testid="android-sample-apk">` 及样本句、`.nl-set-link` 专用 CSS；删 `build.py` 里 `android/` 拷进发布目录的逻辑与仓库顶层 `android/` 四个资产。保留其余平台说明与顶部唯一「CA 证书」按钮。页面补一句准确说明「非 Root 下不存在装一个插件 APK 就让其它 App 信任 CA 的方案；本页不提供任何 APK 下载」。
- **勿重蹈**：以后再有人提「装个 APK 让别的 App 认 CA」，直接按 OS 信任模型否掉，别再出样本包挂页面。本地交付件 `/opt/ikuai4/netloom-android-nonroot/deliver/` 与历史测试报告不改（历史记录不追改）。
- **验证纪律**：改前端必须 `npm run build` → 整目录拷 `internal/webui/dist/` → `make build-go`；真 Chromium E2E 反向断言全页 `.apk` 链接数 0、只剩 HAR+CA 两个 `<a>`、六平台段落仍在、`pageerror=[]`。真机回读 bundle 名 `index-DPkgNQym.js` 与本地同文件 sha256 一致，避免「本地验了设备还是旧 bundle」。
- **升级异常**：`upgrade_online` 可能返回 `code:2005 failed to wait for process: timeout` 但安装已在后台完成——先等 25s 复核 `/api/health`/`pgstore installed`/设备 metadata 三方，**别立刻盲目重试**。
- 交付文档 `/opt/ikuai4/NETLOOM-1.1.47-CA-APK-LINK-REMOVAL-2026-12-07.md`；gh-pages `1.1.47/Build202612070806`，`/android/` 直链 404。版本链前移到 1.1.47，§24 旧版 PASS 不迁移。

## 2026-12-07 53 归属可观测 + NetLoom 长期时序（commit 1ab9eae）

- **执行顺序**：群主「按你的顺序来操作」= 上一轮评估的 ① 53 归属只读可观测 → ② NetLoom 长期时序 → ③ 下发治理**暂缓**（未动）。
- **① NetFence 1.2.2**：`show` 新增 `dnsOwner`（`preroutingTop`/`dns53Chains`/`firstDns53Chain`/`listeners`/`selfChainPresent`/`selfFirst`），`__dns_owner_json()` 只读 `iptables -t nat -S PREROUTING`，不下发/撤销、不改 dnsEnable、不推断归属。**勿重蹈**：本插件自建跳链不带 `--dport 53`（链内才筛 53），只看 dns53Chains 会漏掉自己，必须单列 selfChainPresent/selfFirst。
- **工程取舍**：第①项只落 NetFence 单侧——OpenClash 1.0.23 是最终件，动它要重跑 1.0.22 DNAT guard / 1.0.23 reply 排除回归；NetFence 的 dnsConflict 检测串已能读到 OPENCLASH_DNS/DNSIKUAI8/REDIRECT，单侧即覆盖三方。「apply 前后 diff」用前后各调一次 `show`，不侵入 `__dns_rules_on()`。
- **真机首次真实顺序**：`preroutingTop=OPENCLASH_TCP,OPENCLASH_DNS,OPENCLASH_DNS,DNSIKUAI8,PRE_FULLCONE`、`firstDns53Chain=OPENCLASH_DNS`、`dns53Chains=DNSIKUAI8,OPENCLASH_DNS,REDIRECT`、`selfChainPresent=0`（引擎停机/dnsEnable=0）。**未开启 NetFence DNS，未做开启态 A/B**，生产 DNS 路径零改动；开启态 A/B 仍需单独授权窗口。
- **② NetLoom 1.1.48**：`internal/api/metrics.go` 新增 `GET /api/metrics`（Prometheus 文本 11 项）+ `GET /api/timeseries`（24h/1440 点 JSON 环形）。每分钟采 runtime 堆/GC、`/proc/self` RSS/HWM/CPU jiffies、history 大小、flow 数与 Store 字节预算；`record()` 算 CPU%（100Hz 差分/间隔）与 GC delta。`app.New()` Start、`Shutdown()` Stop；`NewMux` 未注入时建不启动 ticker 的采集器按需被动采样。纯只读、不接路径/查询参数、POST 405。承接「经常性卡顿」缺长期基线，可接 Prometheus/Grafana。
- **验证纪律**：端点回归测试先 FAIL（被 SPA fallback 接成 200 但无指标）再 PASS，`Test_Metrics_record_cpu_delta` 验差分；`go test ./...`/`-race`/`vet` 全绿（一次 WS 时序 flaky，复跑全绿）；`bash -n` + `__dns_owner_json` 输出 `json.tool` 校验；双插件出包解包四证（注意 NetFence 二进制内嵌 `-X main.Version`，改 metadata 必须重编否则 build.py version-gate 拒包）。
- 交付文档 `/opt/ikuai4/OBSERVABILITY-53OWNER-METRICS-DELIVERY-2026-12-07.md`；gh-pages `netfence 1.2.2 / runhooks 1.1.48 / Build202612070920`；真机两次 `upgrade_online` 均 code:0。③ 仍暂缓、OpenClash 保持 1.0.23；主线仍 OPEN、STALL-AB 挂账未销。

## 2026-12-07 OpenClash v1.0.24 自定义规则叠加订阅（commit fd6c562）

- **背景**：群主问「MetaCubeXD 面板不能像 Clash Verge 那样在订阅上加自定义规则吗」。核实三层缺口：① Mihomo RESTful `/configs` PATCH 不接受 `rules`，面板规则页只读（第三方面板，不要改它）；② 插件页 tabs 只有 概览/订阅/流量接管/日志/备份/高级，`customRulesText` 是遗留未用字段，前端零 `/api/rules/custom` 调用；③ `mergeConfig` 的 `carry` 含 `rules`，订阅更新 `base[k]=v` 直接覆盖本地，Go 代码零 customRules 引用。
- **实现**：`custom-rules.txt`（用户自定义块）+ `sub-rules.json`（订阅原始规则基线）落 DataDir；`mergeConfig` 去掉 `rules` 覆盖、改为 `config.rules = custom(置顶) ++ sub` 并返回 subRules 供 `UpdateSubscription` 存基线；`GET/PUT /api/rules/custom` 只读写自定义块（允许清空、返回 subCount）；插件页新增「规则」tab（textarea + 保存 + 示例 + 条数）；首次缺基线时把现有 config.yaml.rules 全量迁移为 sub、custom 为空。
- **勿重蹈**：① 第三方面板 MetaCubeXD 随在线更新会被覆盖，自定义规则入口必须落在插件页；② 改 `mergeConfig` 时 `counts["rules"]` 要用 `len(merged)`，别用 `toAnySlice`（只认 `[]any`，`[]string` 会算 0）；③ PUT 必须先 `SaveConfig` 校验成功再写 custom 文件，非法规则整条拒绝、文件不变；④ 本地 E2E 要先跑一次订阅更新建立 `PROXY` 策略组，否则 `mihomo -t` 会因规则引用不存在的组而 400（不是代码缺陷）；⑤ E2E 脚本别放插件根目录，会被 build.py 打进 ipk，放 `/opt/ikuai4/`。
- **验证**：缺陷坐实测试先 FAIL 再 PASS；`go test ./...`/`vet`/`node --check` 绿；本地真引擎 E2E 证明 PUT + **二次订阅更新后自定义规则仍在首位**；真机 `subCount=100905` 迁移、真 Chromium 页面 E2E PASS、transparent 状态（`port_forward_guard=5`/`reply_exclude_udp=1`/`rules_active=1`）与 1.0.23 基线一致。
- **边界**：真机未 PUT 生产自定义规则、未跑订阅更新（10 万条规则热重载会扰动生产），写路径由本地同二进制坐实；第③项（53 下发治理）仍暂缓；未改 `transparent.sh`/DNAT guard/reply 排除；版本链 `1.0.23→1.0.24`，§24 旧版 PASS 不迁移，主线仍 OPEN。交付文档 `/opt/ikuai4/OPENCLASH-1.0.24-CUSTOM-RULES-DELIVERY-2026-12-07.md`，gh-pages `1.0.24/Build202612071054`。

## 2026-12-07 OpenClash v1.0.25 透明代理私网源限定（commit 82754db）
产线 i.itgank.com 被公网 IP 段当开放代理/扫描中继滥用（2542 连接、上传 5.96GiB、97.6% 公网源、93% Match 兜底）。根因：transparent.sh 的 PREROUTING 跳链无源限定，guard_lines 只按 -i wan 与 -d 自身 IP 排除，公网源从 LAN 口进的转发包被 REDIRECT 到 7892。修法：gen_rules/do_apply 的 nat TCP/DNS/mangle 跳链按 LAN_SRC(10/8,172.16/12,192.168/16) 分三条 -s 下发；do_remove 兼容删旧(无 -s)与新(带 -s)形态；install.sh 记录升级前 transparent.state 并在升级后自动用新脚本 apply 重建（只读会话无需调插件写 API）。回归 tests/lan-source-guard.sh 先 FAIL=12 后 PASS，既有 port-forward-guard.sh 同步断言，go test/vet 绿，出包四证齐，CI completed success，线上清单 openclash 1.0.25/Build202612071315。**尚未上产线**：exporter 只读账号 updateSoftwareSouce/upgrade_online 均 1002 无插件管理权限；测试机升级又遇 CDN 28MB 下载超时。需有插件管理权限的会话刷新软件源并升级，升级后验证公网源连接不再增长。
勿重蹈：升级前 stop() 会 remove 并删 state，若不在 install.sh 记录升级前态，升级后透明规则会长期停留在撤除态；只读账号不能调插件写 API。

## 流程教训（2026-12-07）
插件版本链每次前移后，必须同步重出一版固件 ISO/bin（或至少带版本绑定基线的 bin），否则固件交付物永远落后现网版本：本次 12-07 插件多次发版只走 gh-pages 在线升级，最新 ISO/bin 停在 12-06 Build202612061317，被群主指出。已补出 Build202612072142 四包（rootfs 内 etc/ikuai4-plugin-baseline.json 绑定三件套版本与源仓 commit）。三件套是 type=external、装数据卷、固件 rootfs 不含 ipk，仓内无注入脚本；刷机后仍需软件源管理在线升级。

## 2026-12-07 OpenClash v1.0.26 WAN 入站端口防护（commit 8b3b4f4）
群主指出 1.0.25 没解决「端口被 WAN 口暴露」：mihomo 默认 bind-address '*' + allow-lan true → 7890/7891/7892/7874 监听 0.0.0.0，WAN 可直连当开放代理；1.0.25 的 PREROUTING 私网源限定只拦公网源被 REDIRECT。修法：filter 表建 OPENCLASH_WAN_GUARD 链，按 wan_devs 与 config.yaml 实际端口(不硬编码)逐条 tcp/udp DROP 挂 INPUT 首位；do_remove 幂等清理；status 新增 wan_guard/wan_guard_drop 回读。不改 mihomo bind-address——REDIRECT 把目的改为 LAN 口 IP，只绑回环会打断透明代理。回归 tests/wan-port-guard.sh 先 FAIL=17 后 PASS，既有两回归不破坏，go test/vet 绿，出包四证齐。**产线仍未升级**：exporter 只读账号 1002 无插件管理权限，需有权限会话刷新软件源并升级；真机 apply 未实跑。

## 2026-12-10 OpenClash 性能修复：/api/status 大配置全量解析（commit f1a1f6f）

- **背景**：admin 问「openclash 加载几万条规则导致 CPU 卡死」是否真实 bug。
- **根因**：不在 mihomo 内核，在管理面 `GET /api/status` → `Core.ConfigSummary()` 每次都 `os.ReadFile` + `yaml.Unmarshal` 整个大配置（真机 6.5MB/100905 行 rules），只为统计规则数；面板轮询 /api/status 时反复全量解析，CPU 持续高、页面卡。`/api/health` 不解析配置，所以此前「health 200 但页面卡」。实测 4.1MB/10万行全量解析单次秒级（Python safe_load 11.5s，Go yaml 快些但路由器 CPU 上仍百毫秒~秒级）。
- **修法**：`ConfigSummary()` 按 `(mtime, size)` 缓存解析结果——配置未变直接复用，仅配置变更（mtime/size 变化）才重新解析；Core 加 `summaryCache/summaryMtime/summarySize` 字段，`cfgMu` 读写锁保护。
- **验证**：Go 重编 `bins/openclash-x86_64`（版本 1.0.31.6）；专项测试（缓存命中 + 变更后重解析）PASS；线上 `1.0.31.6/Build202612100019` 的 `bin/openclashd` sha256 与修复后重编逐字节一致（`571a33e3…4176a53`）；测试同设备 100905 条规则 A/B：修复前 `/api/status` ≈0.75s 每次全量解析，修复后首次 0.73s、随后 ≈0.055s（提速 13.4x），三点验证全过。
- **勿重蹈**：openclash 引擎是**预编译** `bins/openclash-x86_64`，build.py 只打包不编译 `go/`——改 Go 源码后必须用 `plugins/openclash/go/Makefile`（`/usr/local/go/bin/go`）重编引擎并一起提交，否则发布件不含修复。性能问题先查管理面是否对大配置做全量解析/全量拷贝，别默认归因内核。

## 2026-12-09/10 服务监听绑定 lan1 真实网卡 + 启动链修复（43ea3ef / b84aaaf / 9ab1d86 / 414616e / e918029 / 039abab）

- **背景**：admin 要求「服务监听不要用 0.0.0.0，绑定 lan1 对应网卡地址，这样插件就不会有问题」——0.0.0.0 通配会绑到 WAN/公网 IP 导致暴露。
- **改动**：reqable/runhooks/vlmcsd/netfence/smartdns/vnts/adguard/msd_lite 共 8 处服务监听从 `0.0.0.0`/`[::]` 改为 `lan_bind_addr()`（helper 取 lan1 真实 IPv4，如 192.168.9.1）。透明 REDIRECT 端口（18062/18082/18110）保留 0.0.0.0（iptables REDIRECT 目的地址技术要求，非 WAN 监听）。
- **兜底逻辑（admin 定）**：先尝试绑 lan1 真实网卡 IP；仅当该 IP 不存在/获取不到时才回退 `127.0.0.1` 兜底；**绝不回退 0.0.0.0** 通配。
- **启动链修复**：`/usr/ikuai/function/plugin_*` 是软链，service.sh 用 `dirname $0` 自定位会解析到软链目录、source 不到 `plugin_lan_bind.sh`，`|| true` 又吞错导致函数未注册、启动失败（start 空输出/unknown command）。改为 `readlink -f` 自定位真实路径并去掉吞错；另加 source-CIDR RETURN 修 guard 接口名失配导致的 LAN 侧误 DROP。
- **验证**：全部改动 `bash -n`/`sh -n` 通过，31 个 helper 副本同步一致。真机 0745 回归 start 后 /api/health 200、upgrade_online 不重启。
- **勿重蹈**：service.sh 自定位一律 `readlink -f`，别用 `dirname $0`（软链下解析到软链目录）；source helper 不要 `|| true` 吞错（函数没加载会静默启动失败）。

## 2026-12-11 NetLoom v1.1.49.8 MCP + 设备/规则/订阅条件抓包

- **既有能力先复用**：引擎原已有官方 Go SDK 的 `/mcp`（Streamable HTTP）与 `-mcp-stdio`，本次不是另起 Python 服务。实现名改 `netloom`，工具总数 16；新增 `get/set_capture_policy`、`list_devices` 与订阅 list/add/set/update/remove。`list_flows` 支持 `device/rule_id/subscription_id` 并返回 `attribution`。
- **条件语义**：设备 ∩ 规则 ∩ 订阅（跨维 AND，同维 OR，空维度不限）；`enabled=false` 只关过滤、仍记录归属。`capture.Policy.Attribut` 仅在 `proxy.Engine.record` 的记录边界执行，**不阻断转发**，也不影响已有流量。配置原子写 `capture-policy.json`，非法 IP/MAC/空选择器拒绝。
- **归属实现**：设备经 `-devices-file` 关联现有 devices.json 的 IP/MAC/name；规则走 `rules.Chain.MatchRules` 只读匹配；订阅走 `Manager.MatchFlow`，复用 applyAll 的 Adapt 产物，atomic.Pointer 发布匹配快照，禁止逐流重读 parsed.json 或编译 regexp。`proxy.HostMatch` 只导出既有语义，不改捕获范围。
- **REST 同步**：`GET/PUT /api/capture/policy`；`/api/flows` 新增 device/rule_id/subscription_id 查询，DTO 始终输出 attribution，空 rule/sub 列表归一为 []。
- **验证**：全量 `go test ./...`、`go vet ./...`、关键包 `-race` 全绿；官方 MCP SDK 实测 tools/list + set/get policy；ipk 独立解包后启动真实引擎，SDK 发现 16 个工具并写入/回读持久化均 PASS。静态二进制 PT_INTERP=absent，`bins/runhooks-x86_64` 与 go/bin/runhooks SHA256 一致。真机升级与按真实终端/订阅过滤尚未验收，不能把构建机结果写成真机 PASS。
- **接入/勿重蹈**：文档 `go/docs/mcp.md`。管理口只绑 lan1，禁止 0.0.0.0；改 Go 后必须重编 bins 再过 build.py version-gate。新条件只筛记录，别把它接成访问控制或丢包逻辑。

## 2026-12-24 NetLoom v1.7.2.23 记录开关收敛到需求组 + 记录层开关失同步根因

- **背景**：用户报「需求组里面的小伴龙经常需要开启关闭一下，才能代理流量」，并要求把观测台顶部的全局「只代理 / 开启记录」按钮去掉，记录与否直接在需求组里开启（需求组三态保留不动）。
- **根因（两处，都在壳与引擎的交界，都不是 UI 问题）**：
  ① 外壳 `script/service.sh` 的 `__align_capture_pause` 旧语义是「抓包总开关开着就直接 `return 0`」，把 `capture_paused.json` 里陈旧的 `paused=true` 原样留下。引擎侧 `paused=true` 时 `onRequest`/`onResponse` 提前返回（连请求/响应体快照都不做），命中需求组的流**根本走不到 `record()`**，需求组里的「又代理又记录」形同虚设 → 线上会话数停更（真机 flows=499），必须反复开关全局按钮才恢复。
  ② `__engine_paused` 用 `jq -r '.paused // empty'` 取值，而 jq 里 `false` 是假值，`false // empty` 输出的是**空串**而不是 `"false"` → `paused=false` 时函数返回空，对齐循环的 `[ "$cur" = "$want" ]` 永远不成立、watchdog 的 `[ "$cur" = "false" ]` 永远为假，两处兜底同时失效。
- **改法**：① `__align_capture_pause` 改为**始终对齐**抓包总开关（开→强制 `paused=false`、关→强制 `paused=true`），陈旧持久化值在引擎启动/看门狗拉起时被纠正；② `__engine_paused` 改用 `if (.paused == null) then empty else (.paused|tostring) end`，`false` 正常返回 `"false"`；③ 前端删除 ribbon 的全局按钮与相关状态串，footer 改「记录开关 按需求组设置」，需求组三态 UI 原样保留；④ 引擎 Go 侧**刻意不动**——语义收敛后 `paused=true` 必须全局不落库（抓包总开关关闭时显式代理流量也得停），若让组内流免疫于 `paused` 就会回归 v1.7.2.x 修过的「关了抓包还在涨」。
- **验证**：新增 `plugins/runhooks/tests/c1-capture-pause-align-selftest.sh`（按函数名从真 service.sh 抽 `__engine_capture`/`__engine_paused`/`__align_capture_pause` + 桩引擎 API，不 source 整个脚本以免触发固件框架 helper）：修复前 FAIL（①/④/⑥）、修复后 6/6 PASS；`go test ./...` 全绿、`go vet` 干净、`npm run build` 成功、`build.py` version-gate 通过（内嵌 1.7.2.23 / PT_INTERP=0 / 包内 `toggle-pause` 计数 0）；**恢复保真度对照**：真机 1.7.2.22 实跑前端的 CSS 与本轮构建 md5 逐字节一致（`419ebddc…`），JS 归一化语义 diff 只有 6 条旧按钮文案消失 + 3 条新文案出现，其余全同。
- **勿重蹈**：① 「把页面上的开关删了」不等于「后端开关也删了」——全局 `capture.paused` 还在，语义必须**显式收敛到单一来源**，否则它会静默压过需求组三态；② jq 的 `//` 是「左值假则取右值」，取布尔字段别用 `// empty`，`false // empty` 得到空串；③ 诊断「全局开关压过组三态」时先确认那条代码路径**可达**，别照着最像的那行改（本例 `store.Add` 里的 `if paused { return }` 短路在真实链路上不可达——快照门控先短路了，按它改是死代码）；④ `metadata.releasenotes` 按 §416 只保留当前版本（真机 1.7.2.22 已累积 10710 字符，本轮降到 417）。

## 2026-12-24 NetLoom v1.7.2.24 需求组「不代理不记录」改为真·不代理

- **背景**：v1.7.2.23 把记录开关收敛到需求组三态后复查发现，`off`(不代理不记录) 组**只跳过落库**，流量仍被解密并按规则/脚本改写 —— 与「不代理」的字面语义不符。根因在三层架构的位置：`capture.Policy.AttributWithGroup` → `Engine.record` 只能在**记录层**裁决（MITM 已经发生），而「不代理」必须在**连接层**（`ScopeStore.BypassConn` 那一层）裁决。
- **改法**（`internal/capture/policy.go` + `internal/proxy/{engine,transparent,clientip}.go`）：
  ① `capture.Policy` 新增 `GroupOffBypass(clientIP, host)`：命中 off 组返回 true。判定只用**设备 × 域名**两个维度 —— 连接层判定发生在 TLS 握手之前，拿不到 path/method/UA，无法评估组内规则与订阅条件；off 组语义是「本组流量直接放行」，规则条件只影响记录层归属。`domain_mode=all` 的 off 组没有明确域名清单，连接层不生效（其「不记录」仍由记录层三态执行）。
  ② 引擎新增可选扩展接口 `FlowGroupOffBypasser`，`Engine.groupOffBypass()` 统一入口；attributor 未实现该接口时行为不变（老配置零影响）。
  ③ **透明代理**：`serveTransparent` 在 `scope.BypassConn` **之前**取 `clientConn.RemoteAddr()` 的客户端 IP（TCP 已建连，握手前就能拿到）判 off 组 → 命中即 `tunnelRaw` 整条隧道直通。**显式代理**：CONNECT 路径命中 off 组返回 `goproxy.OkConnect`（与 `scope.Bypass` 同义 = 直连不 MITM）。
  ④ **明文 HTTP**：没有 SNI，域名在请求头里。新增 `peekHostHeader(br)` —— 用 `bufio.Reader.Peek` 只看不消费地从请求头取出 Host（`Peek(n)` 在缓冲区已够 n 字节时立即返回；不够时 `Peek(n+1)` 的阻塞语义与随后的 `http.ReadRequest` 一致），命中 off 组即整条连接隧道直通，请求字节原样透传（**必须不消费**，否则隧道直通会丢掉请求头）。
  ⑤ `GroupCaptureMode` 改为**取所有命中组里最严格的三态**（off > proxy_only > proxy_record）。旧实现返回「第一个命中组」，结果取决于组在列表里的顺序 —— 同一份配置换个顺序，一条流可能从「不记录」变成「记录」。显式排除优先于隐式包含，且与顺序无关。
- **勿重蹈**：① 「不代理」只能在**连接层**做，记录层怎么写都只是「不落库」；② 连接层拿不到 path/UA/规则匹配结果，off 组必须按**域名粒度**判定，别指望组内规则条件在连接层生效（否则 off 组选中规则就退化成 proxy_only）；③ 域名维度比较前**必须剥掉端口** —— CONNECT 目标是 `host:443`，不剥就永远匹配不上域名清单（`normalizeHost`）；④ 明文 HTTP 要在**消费请求字节之前**拿到 Host，Peek 不消费，ReadRequest 会消费；⑤ 判定依赖客户端 IP 时注意 `X-Forwarded-For` 与 TCP 对端两个来源要统一（`hostOnly`）。
- **验证**：缺陷坐实测试先 FAIL 后 PASS —— 顺序依赖用例在基线上报 `got "proxy_record"`（rec 组在前时 off 组失效），修复后转 PASS；新增 `internal/capture/group_off_bypass_test.go`（off 命中/非 off 组/设备不匹配/按 MAC 反查/domain_mode=all/未启用/顺序无关）与 `internal/proxy/group_off_bypass_test.go`（CONNECT 裁决三条分支、无 attributor 不误伤、Peek 不消费字节、`hostOnly` 端口与 IPv6）。全量 `go test ./...` 24 包全绿、`go vet` 干净、`gofmt` 干净（顺手修了 `policy.go` 基线就有的对齐）；`npm run build` → 整目录拷 `internal/webui/dist/` → `make build-go`（VERSION 单点读 metadata=1.7.2.24）→ 拷 `bins/runhooks-x86_64` → `build.py` 版本门禁通过。包内实证：metadata 1.7.2.24 / releasenotes 286 字无危险字符 / 二进制内嵌 1.7.2.24（无 1.7.2.23 残留）/ `group-off` 指纹 3 处 / `toggle-pause` 仍为 0 / PT_INTERP=0 / ipk 内二进制 md5 与源二进制**逐字节一致** / 前端新 bundle `index-CvBSHr-m.js` 且含新文案「不解密、不改写、不保存」。
- **边界**：off 组按「设备 × 域名」生效，组内规则条件不参与连接层判定（前端说明文案已同步标注）；明文 HTTP 需请求头带 Host（HTTP/1.0 无 Host 时退化为正常解密，连接层无从判域名）。

## 2026-12-25 插件页面滚动：根因已定位，但修复方案引入白屏，已整体回滚（commit 0f52b29 -> 回滚）

**结论**：插件页滚动问题的**根因定位是对的**，但**落地手段引入白屏**，整版回滚，滚动问题维持未修状态。

### 根因（真机实测，结论仍有效）

- 页面链路：`SPA #/pluginStore -> iframe -> /plugins/02.pgstore/index.html`（固件自带插件管理页）`-> .plugin_frame iframe -> /plugins/<name>/index.html`（插件功能页，独立文档）。
- `/static/css/plugin.css` 里 `html,body{height:100%!important;max-height:100%!important;overflow:hidden!important}` 与 `#app{height:100%!important;overflow:hidden!important}` 是为**插件管理页**（`#app > .box` 卡片内部滚动）设计的，但插件功能页同样 `<link>` 这一份 plugin.css，**页面里没有 `.box` 承接滚动** -> 文档高度锁死=视口高，内容被整页裁切且滚不动。
- 另一层：固件升级插件时**只更新 metadata.json、不覆盖 index.html**（实测真机 tailscale metadata=1.2.3.6 而 index.html md5 仍是未注入版）-> 只往包里注入样式对"升级已有插件"不可靠。

### 0f52b29 做了什么（已全部撤销）

- A: install.sh 自愈 -> 幂等追加补丁到固件共享 `/usr/ikuai/www/static/css/plugin.css`，选择器 `html:not(:has(.box)):not(:has(.plugin_mgmt))`
- B: 32 个插件 html 注入修复块
- C: install.sh 自愈兜底补写页面文件

### 回滚做法

- html / install.sh / 引擎二进制全部 `git checkout 6e15eab --`（与 6e15eab 逐字节一致）；删除 35 个 `script/plugin_scroll_fix.sh`。
- 版本号**统一 +2**（相对 6e15eab）：设备上用户已装 0f52b29 版（tailscale 1.2.3.8 / runhooks 1.7.2.27），回滚版必须严格高于它，否则固件 `compare_version` 拒绝安装。
- 引擎等长 patch：fakesip 1.0.7.7 / netfence 1.2.2.13 / openclash 1.0.34.12 / runhooks 1.7.2.28；runhooks 与 1.7.2.24 原版仍**仅 2 字节差异**（静态资源 hash 不变）。

### 教训

1. **改固件共享样式文件（plugin.css）风险极高**：它同时被插件管理页与全部插件页加载，任何选择器误伤都会直接表现为界面级异常，且回滚代码不会自动撤销已写入设备的 CSS（设备无 SSH，只能靠插件 install.sh 以 root 写）。
2. **往固件 web 目录写东西 = 越过发布流程**，插件包应当只改自己的东西。
3. 滚动问题**维持未修**，用户已明确要求不再尝试修复；后续若要重启此事，必须先在真机上把"插件页文档为何不能滚"用可复现的最小用例钉死，再谈改法。

### 其它沉淀（仍然有效）

- 判据坑：`overflow:hidden` 的元素 scrollTop 仍可被 JS 赋值，**不能用 scrollTop 变化判断用户能否滚动**，必须用 `overflow-y ∈ {auto,scroll}` + 确有溢出 的用户语义；候选容器只取 `documentElement`/`body`/`body` 直接子元素。
- releasenotes 禁字符：`"` `\` `\n` `\r` `` ` `` `$` 会让固件 `plugin_pgstore.sh` 的 jq 插值失败 -> 整个 show 响应 JSON 非法。追加说明用 `｜` 分隔而非换行。
- runhooks 引擎必须等长 patch（两处 `-X main.Version=` 都要改，`check_engine_version` 取字符串集合）。
- 设备不接受 SSH，改固件文件只能靠插件 install.sh 以 root 写——**这本身就是应当避免的做法**。
- Python `re` 不支持 POSIX 字符类 `[[:space:]]`，一律用 `\s`。

## 2026-12-26 NetLoom(runhooks) v1.7.2.29 会话瀑布排序倒序 + 实时刷新开关

**改动 1 —— 会话瀑布时间最新的在最上面**（用户诉求）
- `go/web/src/components/sessions.tsx` 的 `groups` useMemo 原来只按客户端地址分组、组内**沿用 API 原始顺序**（引擎存储顺序 = 旧的在前）；现在组内按 `startedAt` **倒序**，组之间也按各组最新会话时间**倒序**（最近活动的设备排最前）；时间无法解析的排最后，同毫秒保持原相对顺序（sort 稳定）。
- 注意：SSE 推送(`flow.added`)本来就是插到列表**头部**的（`upsertFlow` 返回 `[next, ...list]`），所以只有**首屏/筛选后重新拉取**的那份是旧序 —— 这才是用户看到"最新不在最上面"的根因。
- `traffic-list.tsx`(另一个 tab 的"会话列表")**未改**（用户只要求瀑布）。

**改动 2 —— 实时刷新开关**
- `go/web/src/hooks/use-flows.ts`：`live` state(默认开) + `setLive` + `refresh()`(手动重拉 flows+devices)；SSE effect 加 `if (!live) return` 与 `live` 依赖 —— 关闭时不建立 EventSource，列表冻结在当前快照。
- `App.tsx` 把 `live/setLive/refresh` 透传给 `SessionsPanel`。
- `components/sessions.tsx` 加工具条：实时刷新开关(`data-testid="sessions-live-toggle"`) + 手动刷新按钮(`sessions-refresh`) + 状态提示；`index.css` 补 `.nl-toolbar/.nl-live-btn/.nl-live-dot/.nl-live-refresh` 样式。

**改动 3 —— iframe 版本戳（顺带根治 NetLoom 白屏）**
- 引擎重编会让内嵌 WebUI 静态资源 hash 变(`index-CvBSHr-m.js` → `index-BnjQypRK.js`, CSS `index-B3BG49Mz.css` → `index-CkxWUAUV.css`)，浏览器缓存的引擎 index.html 会指向旧 hash → 404 → **iframe 白屏**（2026-12-24/25 两次实踩）。
- 本版在插件外壳页 `html/index.html` 加 `<meta name="netloom-version" content="1.7.2.29">`，`baseUiUrl()` 改成返回 `...?v=<版本>`，强制浏览器重取引擎 index.html 拿到新 hash。
- ⚠️ 该 meta 的值必须与 `plugins/runhooks/metadata.json` 的 `version` 一致，bump 版本时要同步改（否则版本戳不随版本变化，白屏防护失效）。
- 外壳页共 7 处用 `baseUiUrl()`（含 `+ #tool=xxx` 与 `+ toolHash()` 深链），加 query 后 `toolHash()` 的 `split(#)[1]` 取值仍正确。

**验证**：前端 `npm run build`（tsc -b 类型检查过）→ 手工同步 `web/dist` 到 `internal/webui/dist` → `make build-go`（`build-web` 里的 `npm ci` 需要网络，CI 不跑 npm，故前端产物需随仓库提交 `internal/webui/dist`）。引擎内嵌版本 1.7.2.29、静态链接、新资源引用 2 处/旧资源 0 残留。

## 2026-12-26 NetLoom(runhooks) v1.7.2.30 需求组「③ 自定义」条目补勾选开关

**用户诉求**：「netloom 插件里面的需求组里面的自定义编写的规则前面也需要勾选开关」

**背景 —— 需求组编辑器三段结构**
- ① 公共规则 / ② 订阅：每条**都有勾选框**，语义 = 该规则是否**随本组生效**（写进 `rule_ids`/`scripts`）。
- ③ 自定义（本组私有规则/脚本）：原来**只有编辑/删除按钮，没有勾选框** —— 自定义条目一旦建好就恒随本组生效，无法单独停用。

**改动 1 —— ③ 段加勾选框（`go/web/src/components/groups.tsx`）**
- 每条自定义规则/脚本前加 `<input type="checkbox">`（`groups-custom-rule-<id>` / `groups-custom-script-<name>`），语义与①②一致：**勾选 = 随本组生效，不勾选 = 保留在本组但不生效**。
- 关键点：③ 段的**列表来源从「已选中」改成「归属」**。新增模块级 `ownCustomEntries(g)`：`custom_rule_ids`/`custom_scripts` ∪ 旧版 `grp-` 前缀兜底 ∪ 本组已选中的自定义条目。
  - 不改这一点的话，**取消勾选会让条目从列表里凭空消失，再也勾不回来**（因为原列表就是 `draft.rule_ids.filter(isCustomRule)` 过滤出来的）。
- 勾选切换 `toggleCustomRule/toggleCustomScript`：从 `rule_ids`/`scripts` 增删（决定是否生效），同时把 id 补进 `custom_rule_ids`/`custom_scripts`（**归属保留**，条目不会因一次取消勾选就掉进「公共规则」列表）。
- 未勾选的条目整行 `opacity-60` 置灰，hover title 说明「已勾选=随本组生效 / 未勾选=不随本组生效」。

**改动 2 —— 连带修正两处**
- `saveCustom()`：编辑已有条目时**保持用户当前的勾选状态**（原来无条件 `nextRuleIds = [...new Set([...draft.rule_ids, id])]`，会把已取消勾选的条目偷偷勾回来）。新增条目才默认勾选。
- 脚本改名：新增 `CustomEdit.origName` 字段区分「编辑」与「改名」；改名时旧名移出、新名**继承旧名的勾选状态**。
- 组卡片「自定义 N」计数：从「`rule_ids` 里已选中的自定义条数」改为 `ownCustomEntries(g)` 的归属条数 —— 否则取消勾选后计数掉到 0，看起来像条目被删了。

**后端零改动**（关键判断）
- 组的 `rule_ids` 就是「随本组生效」的开关：`effectiveFrom()` 收集启用组的 `RuleIDs` → `capture.Config.RuleIDs` → `chain.SetActiveRules(cfg.RuleIDs)` → 规则 `Enabled` 按集合重算（`activationManaged` 模式下需求组是**唯一启用源**）。
- `custom_rule_ids`/`custom_scripts` 只是**归属登记**（用于规则库归类与「本组私有」判定），不影响生效。
- 所以「勾选」= 在不在 `rule_ids` 里，后端原样承接，无需改 Go 代码。

**验证**：前端 `tsc -b` + `oxlint` 全过 → `npm run build` → 同步 `web/dist` 到 `internal/webui/dist` → `make build-go`（引擎内嵌 1.7.2.30、静态链接无 PT_INTERP、新资源 `index-H2IywYOr.js`/`index-CAwUl6Kp.css` 各 2 处、旧资源 0 残留）。
行为验证（本地 dist + mock API + Playwright，失败项 0）：③ 段 2 条自定义规则全部列出且各有勾选框；已选中的为勾选态、未选中的为未勾选态；点击可来回切换；**取消勾选后条目仍在列表中不消失**；脚本同样有勾选框；保存后 PUT 的 `rule_ids` 已移除取消勾选的条目、而 `custom_rule_ids` 仍保留归属。

## 2026-12-28 OpenClash v1.0.34.13 修「引擎启动后莫名退出 / 反复重启」

**用户诉求**：「看下 openclash 这个插件怎么回事，一直启动后就重启。」

**真机复盘（10.10.10.1 / 10.10.11.1，两台同症状）**
- 引擎进程起来几十秒后消失，`engine.log` 里**没有** `signal terminated / stopped`（即不走 SIGTERM 优雅退出），**没有** panic / fatal / OOM / `address already in use` —— 现场一个字都没有。
- 12/28 09:16–09:33 密集重启窗口：48s / 98s / 101s / 76s / 95s 一次，每次都是「mihomo started → API listening → traffic-takeover apply」三条，然后无声消失；设备本身**没重启**（watchdog `cBOOT` 全程不变），也**没人自动拉起**引擎（`cMONITOR` 只在我手动 start 时增长）。
- 排除项：watchdog 回滚（`cGUARD=0` `cREVERT=0`）、selfProxyGuard（窗口内无失联日志）、mihomo 自身崩溃、端口占用、固件侧 kill。
- 设备侧配置实况：`config.yaml` **6,012,708 字节 / 10 万条规则**（单条订阅）；真机 metadata=1.0.34.12 而引擎 `-version` 自报 **1.0.34.10**（仓库二进制没随 .12 重编，版本漂移）。

**根因判定（三处叠加，互相放大）**
1. **崩溃现场不可见**：引擎的 stdout/stderr 被 `service.sh` 一起重定向进**固件插件日志**，而插件自己的日志页只读 `engine.log`（仅 logger 输出）—— panic 栈、被谁杀的、当时内存水位全部落在插件页看不到的地方。SIGKILL 又天生无输出，于是「为什么消失」永远查不出来。
2. **每次启动都把 6MB/10 万条规则整份解析 + 整份回写**：`ensureConfigLocked()`（`yaml.Unmarshal` 整份 → map → `yaml.Marshal` 整份回写）与 `ensureDNSDefaults()`（同样整份解析 + 整份序列化），再加上启动后**无条件** `Core.Reload()` —— mihomo 刚用这份配置起来，2 秒后又被整体加载一遍。三处内存尖峰叠在启动后 2 秒内。
3. **启动后 60 秒必有一次全量订阅更新**：`autoUpdateLoop` 的 `lastAutoRun` 只在内存里，引擎一重启就归零 → 第一个 1 分钟 tick 必然 `due` → 重拉订阅 → 整份重序列化 6MB 配置 → 再让 mihomo 重载一遍。**被杀的时间窗正好是这两个尖峰。**

**改动 1 —— 崩溃取证（`go/crashinfo.go`、`go/dup_linux.go`）**
- `installCrashCapture()`：引擎自建 `logs/engine.err.log`，`debug.SetCrashOutput` 收 panic / runtime fatal 栈，`dup2` 把 fd 2 重定向过去（panic 之外的 runtime 报错也在内）。`/api/logs?source=err` 可读。
- `markRunStart/markRunClean`：写 `logs/engine.run` 运行标记 —— 上次标记还在 = 上次**非正常退出**（被强杀/崩溃），下次启动第一行日志就说明，不再靠猜。
- `memWatermark()`：读 `/proc/meminfo`（MemTotal/MemAvailable）+ `/proc/self/status`（VmRSS），启动、加载配置前后、重载前后都打点 —— 内核 OOM 场景可直接对证（MemAvailable 归零）。

**改动 2 —— 大配置快路径（`go/configscan.go`）**
- 新增纯文本扫描：`topLevelValue / sectionValue / sectionHasKey / configHasRequired / dnsDefaultsSatisfied`。
- `ensureConfigLocked()`：secret / 代理认证行 / routing-mark 三项齐备 → **不解析、不改写**（用户的 6MB config.yaml 一个字节都不动）。
- `ensureDNSDefaults()` 改为**返回是否真改过**，并加文本快路径：dns/tun 默认项已就位 → 不解析不重写；调用方**只有真改过才 `Reload()`**（启动后那次无条件整体重载没了）。
- 单测 `go/configscan_test.go`（顶层键/段内键/段不串/缺项判定/认证不匹配/routing-mark 缺失/tun 取值不符）。

**改动 3 —— 自动更新节流（`go/store.go`）**
- `lastAutoRun` 落盘（`last_auto_run`）+ 启动时 `initAutoRun()` 恢复 → **启动后 60 秒不再必然全量更新**（按用户设置的间隔走）。
- 订阅内容指纹（sha256）：内容没变 → 不重写配置、不重载内核；合并结果与现有配置一致 → 同样跳过。

**改动 4 —— 引擎守护（`script/oc_supervisor.sh` + `script/service.sh`）**
- 固件只在开机跑 `install.sh boot`，引擎中途被强杀**没人管** → 插件永远停在「已停止」。新增 `setsid` 脱离会话的守护进程盯引擎 PID：异常退出按退避策略（10s×N）重启，**窗口 600s 内最多 5 次**后放弃（不刷屏、不拖垮设备）；用户主动 `stop` 时 `service.sh` 写 `engine.stopped` 标记，守护看到即退出（不会偷偷拉起）。

**顺带修正**
- 引擎二进制重编（版本漂移）：metadata 1.0.34.12 时仓库二进制仍内嵌 1.0.34.10；本次重编为 **1.0.34.13**，`build.py` 的 version-gate 放行。

**验证**
- `go build` / `go vet` / `go test ./...` 全过；`gofmt` 干净。
- `build.py` 本地打包通过：`plugin-openclash-x86_64-v1.0.34.13-Build*.ipk`，包内含 `./script/oc_supervisor.sh`。
- 守护脚本冒烟：有停止标记 → 立即退出；无标记 → 检测到引擎不在 → 退避后拉起；超过上限 → 自行退出（修掉了「重启后清零计数导致上限永不触发」的 bug）。
- 真机需用户升级后复验：升级后 `engine.log` 会出现「引擎启动 version=1.0.34.13 … mem total=… avail=…」、`/api/logs?source=err` 可读崩溃现场；引擎再被杀时会留下 `engine.run` 标记与内存水位，直接给出死因。

## 2026-12-28 OpenClash v1.0.34.14 「引擎启动后莫名退出」定位与加固

### 现象与已排除项
- 真机 10.10.10.1 / 10.10.11.1：引擎起来几十秒到几分钟就没了，`engine.log` 无 `signal terminated`、无 panic、无 OOM 记录，`engine.err.log`（v1.0.34.13 新增，收 stderr / panic 栈）**完全为空**。
- 判定性实验：主动 `plugin_openclash stop` 会打出 `signal terminated: shutting down` + `stopped`；而异常死亡时这两行都没有 → **死因不是引擎自己退出，是被外部直接 SIGKILL**（SIGTERM 优雅退出路径已排除，watchdog 回滚 cGUARD/cREVERT=0、selfProxyGuard 无日志、mihomo 无崩溃、设备未重启也全部排除）。
- 内存排除：日志里 `mem total=7850MB avail=5803MB rss=35MB` → 不是内核 OOM。

### 改动
1. **service.sh：引擎改用 `setsid` 独立会话启动**
   - 之前引擎是 service.sh 的后台子进程，与调用方（固件框架 / 插件 shell）同属一个进程组；调用方收工时可能被整组连带 SIGKILL，这与「启动后随机几十秒就没了」的现象吻合。
   - 启动命令改为 `setsid /bin/bash -c 'echo $$ > "$1"; shift; exec "$@"' _ "$PIDFILE" "$BIN" ...`：引擎自成一个会话/进程组；pid 文件由引擎 exec 前自己写入，setsid 是否 fork 都不影响 PID 正确（无 setsid 时退回原写法）。
2. **死亡现场取证（守护脚本）**：`oc_supervisor.sh` 在发现引擎消失的那一刻抓 `ps` / `dmesg` / `cgroup` 内存上限 / `vmstat` 的 `oom_kill` / `/proc/pressure/memory` / 引擎残留 `/proc/<pid>/status` → `logs/death.log`。
3. **启动自检（引擎）**：新增 `go/diag.go`，每次启动把 cgroup 内存上限与用量、`/proc/vmstat` OOM 计数、`/proc/self/limits`、内存压力 PSI、当前进程表写入 `logs/diag.log`（超过 2MB 自动截断）。
4. **插件页新增两个日志源**：`/api/logs?source=diag`（启动自检）与 `source=death`（死亡现场）。
5. 守护脚本启动时记录 setsid 是否可用，便于真机确认该修复是否生效。

### 验证
- `gofmt` / `go build` / `go vet` / `go test` 全过；`bash -n` 两个脚本语法过；`setsid + bash -c + exec` 的 PID 正确性在构建机上实测通过（写入 PID == exec 后进程 PID）。
- 引擎二进制重编为 1.0.34.14（此前 metadata 已到 .13 而二进制仍内嵌旧版本号的历史漂移不再出现）。

## 2026-12-28 OpenClash v1.0.34.15 引擎自脱离会话 + 死因状态取证

### 背景
v1.0.34.13/14 都在追「引擎起来几十秒就被强杀」。已确证: 引擎不是自己退出(主动 stop
会打出 signal terminated / stopped, 异常死亡时这两行都没有)、不是 panic(engine.err.log
为空)、不是 OOM(mem avail=5.5GB, cgroup limit 无上限)、不是 watchdog 回滚(cGUARD=0/
cREVERT=0)、不是 selfProxyGuard、不是 mihomo 崩溃、不是设备重启、不是端口占用。

### 本版关键发现
真机守护日志明写: **「守护启动: setsid 不可用! 引擎无法独立会话」** —— iKuai OS V4
固件**不带 setsid 工具**, 所以 v1.0.34.14 的「用 setsid 给引擎独立会话」在这台设备上
**根本没生效**(脚本里的 `command -v setsid` 恒为空, 静默退化成普通后台子进程)。

另一个重要事实: **守护进程在引擎被杀的整个过程中一直活着**(它检测到引擎消失并拉起
新引擎)。守护与引擎由同一个 service.sh 拉起、同属一个进程组 —— 若是「整组连带回收」,
守护也该死。因此「进程组连带 SIGKILL」不成立, 需要内核给的精确信号才能定案。

### 改动
- `go/detach_linux.go`(新): 引擎启动即自己调 `syscall.Setsid()`(失败退
  `syscall.Setpgid(0,0)` 建新进程组), **不依赖固件带不带 setsid 工具**; 结果
  (pid/ppid/pgid/sid)打进引擎日志, 真机可对证是否真的脱离。
- `script/service.sh`:
  - 新增 `__status_text()`, 把 wait 的退出状态翻译成人话
    (137=SIGKILL / 143=SIGTERM / 139=SIGSEGV / 134=SIGABRT / 其余为进程退出码);
  - 引擎改由**后台子壳拉起并 wait 住** —— 子壳是引擎的父进程, 引擎被任何信号打死时
    wait 立刻返回**确切退出状态**, 写进 `engine.log` 的 `[OCREAPER]` 行。
    此前只能靠「有没有 shutdown 日志」反推死因, 现在由内核直接给答案。
  - 删掉 setsid 分支(固件没有该工具), 会话脱离统一交给引擎自己完成。

### 验证
- `go build / go vet / go test` 全过; `bash -n service.sh` 通过。
- 本机冒烟: 子壳 wait 取到 137(SIGKILL) 与 143(SIGTERM), 与预期一致。
- 本地 `build.py` 打包通过(CI 亦 success), ipk:
  `plugin-openclash-x86_64-v1.0.34.15-Build202612281044.ipk`。

### 真机升级方式(可复用)
设备不接受 SSH, 只能走 iKuai HTTP API:
- 登录: `POST /Action/login` `{username, passwd: md5(pw), pass: md5("salt_11"+pw)}`;
- 插件市场: `POST /Action/call` `{func_name:"plugin_pgstore", action:"show",
  param:{TYPE:"data"}}` 看已装列表 / `{TYPE:"onlinePlugins"}` 看在线源;
  刷新源缓存用 `action:"updateSoftwareSouce"`; 升级用
  `action:"upgrade_online"`, `param:{name:"openclash"}`。
- 插件动作: `func_name:"plugin_openclash"`, `action:"show"|"start"|"stop"|"restart"`,
  `param:{TYPE:"data"}`。
- 引擎日志: `GET /plugin_proxy/openclash/api/logs?source=engine|err|diag|death|procwatch`。

## 2026-12-31 NetLoom(runhooks) v1.7.2.31 MCP 补全需求组工具（建组 / 加域名 / 启停 / 删组）

**用户诉求**：「netloom 这个 mcp 现在不能新建需求组以及操作之类的」「规则、组规则、订阅、脚本都能加，唯独 capture_policy.domains / groups 这两个字段，MCP 工具没有写入口」

**根因**
- 需求组（`internal/groups`）才是 `capture_policy.domains` / `groups` 的唯一写入来源：`groups.Store` 合并启用组后依次下发 `ApplySubscriptions` → `ApplyScope`（解密白名单）→ `ApplyDevices`（引流设备）→ `Apply`（记录层 `capture.Config`）。直接 `set_capture_policy` 改 domains 会被组重放覆盖，加域名只能走 groups。
- 引擎已有 `internal/groups` 与 REST `/api/groups`，但 MCP 工具集（v1.7.2.30 时 26 个）**没有任何 group 工具**；`mcp.Deps` 无 `Groups` 字段；`app.go` 里 `mcp.New`（原 182 行）构造早于 `groups.NewStore`（原 221 行），MCP 构造时根本拿不到 store。

**改动**
- 新增 `go/internal/mcp/groups_tools.go`：8 个工具 `list_groups` / `get_group` / `create_group` / `update_group` / `delete_group` / `set_group_enabled` / `add_group_domains` / `remove_group_domains`。
  - `update_group` 用指针字段做**局部更新**：`nil`=保持原值，显式 `[]`/`""`=清空。
  - `create_group`：`enabled` 省略默认 `true`；填了 `domains` 且未给 `domain_mode` 自动按 `only`（仅这些域名）。`add_group_domains`：域名自动转小写、去重、省略 `domain_mode` 时切 `only`，返回 `added`/`skipped`。
  - 非法 `domain_mode` / `capture_mode` 直接报错（不再被 `normalize` 静默吞成 `all`）；`domain_mode=all` 却带 domains、或 `enabled=false` 时在响应里回显 `warnings`。
  - 每个写操作返回 `group`（含实时 `errors`）+ 合并后的 `effective`，写成功即生效（`Store.Create/Update` 内部已跑 `applyLocked`）。
- `go/internal/mcp/server.go`：`Deps` 加 `Groups *groups.Store`；`registerTools` 末尾 `registerGroupTools(ms, deps)`。
- `go/internal/app/app.go`：`groups.NewStore` 挪到 `mcp.New` 之前并注入 `Deps.Groups`；`subs` 回调/`reloadScripts` 的前后顺序保持原样（`reloadScripts` → groups → mcp）。
- `go/internal/mcp/legacy.go` 工具清单、`go/docs/mcp.md` 新增「需求组（groups）」章节。
- 新增单测 `go/internal/mcp/groups_tools_test.go`：建组（enabled/domain_mode 缺省与域名小写）→ 加域名（重复跳过）→ 局部更新不覆盖 domains → 启停 → 删域名 → 非法 domain_mode 被拒 → 删组后 get_group 报错。

**踩坑**
- `jsonschema-go` 的字段 tag 不允许以 `WORD=` 开头：`jsonschema:"domain_mode=only 时..."` 会让 `AddTool` 直接 panic（`tag must not begin with 'WORD='`）。字段描述别以 `xxx=` 起头。
- 本地 mac 无法 `go build ./...`（`internal/proxy` 的 `unix.SOL_IP` 仅 linux；`internal/webui` embed 需现成 dist），Go 验证一律在构建机 10.10.10.7 上跑。
- 市场通道在线升级：本地源目录必须同时有 `plugins.json`、`img.tar.gz` 和 `ipk/<包名>.ipk` —— 设备实际请求 `/plugins.json`、`/img.tar.gz`、`/ipk/plugin-<name>-x86_64-v<ver>-Build<build>.ipk`。缺 ipk 报「下载安装文件失败，请检查网络！」，缺 img 报「获取插件图片失败（已保留旧图标）」，补齐后 `updateSoftwareSouce` + `install_online` 均 Success。
- ssh 远程命令里 `pkill -f "http.server 8099"` 会匹配到 ssh 自身的 `bash -c` 命令行把整条命令杀掉（exit 255）；杀远端进程用 `fuser -k 8099/tcp` 或 `kill <pid>`。

**验证**
- 构建机 `go vet ./...`、`go test ./...` 全过；改动文件 `gofmt -l` 干净。
- 真机（10.10.10.1）升级到 1.7.2.31，`/api/health` 报 1.7.2.31；MCP `/mcp` `tools/list` = 34 个工具（26+8），8 个 group 工具齐全。
- 真机交互验证（临时组，验证完删除）：`list_groups` 9 组/33 域名/3 设备与升级前快照一致 → `create_group`（enabled=false，域名大小写混合自动转小写，mode 自动 only，未启用时 effective 不变并有 warning）→ `add_group_domains`（added 1 / skipped 1）→ `set_group_enabled true` 后 `effective.domains` 33→35、`effective.groups` 9→10 → `update_group` 改名并改 rule_ids（domains 保留）→ 停用 → `delete_group`。
- 清理后 `/api/groups` 与升级前快照按组逐字段相等（除实时 `errors`）、`effective` 完全相等。

**真机升级（复现用）**
- ipk：`plugin-runhooks-x86_64-v1.7.2.31-Build202612310044.ipk`（8302148 字节，sha256 `66da98a91b71aade437bcb36d6e5f2d06b7a88bd25be298ce7a64b13efe7a20f`）。
- 流程同 §真机升级方式：本地源 `http://10.10.10.7:8099` + 临时把 `repos.json` 的 url 指过去 → `updateSoftwareSouce` → `install_online {repo_id,name:"runhooks",version,build,compatibility:"x86_64"}` → 升级完**把 `repos.json` 还原为官方地址**并关掉本地 HTTP 服务。

## 2026-12-31 新插件 TVBox 聚合（plugins/tvbox，v1.0.0.1）

**需求**：把 tvbox.clbug.com/user.php 维护的全部点播仓库 + 直播/IPTV 地址、以及 iptv.clbug.com 的分类直播源，
收敛成一个 TVBox 入口 URL；不是把全量地址吐给 TVBox，而是在插件后台切换当前生效源。

**形态**：纯 Go 静态引擎（无第三方依赖，~6.9MB，`CGO_ENABLED=0`）+ 单页 html；沿用 fakesip 的 service.sh
自定位 / 端口文件 / `set_auto_start` 约定，带 `plugin_lan_bind.sh`（lan1 绑定）。**双监听**：`127.0.0.1:19093`
只出 `/api/*`（固件同源代理 `/plugin_proxy/tvbox/*` 走它），`<lan1>:19093` 只出 `/tvbox/*`（TVBox 客户端直连）；
公网/隔离端口访问 `/api/status` 实测 404。

**入口与切换**：`GET /tvbox/config.json` = 当前生效点播配置（`sites`/`spider`/`rules`/...，相对引用绝对化）+
`lives` 替换为 `http://<host>/tvbox/live.m3u`；`GET /tvbox/live.m3u` 代理当前生效直播源（M3U/TXT 原样，3 分钟缓存，
上游失败回退旧缓存）。切换点播源需 TVBox 重载配置，切换直播源重新进直播页即生效。

**目录与刷新**：`sources.json` + `state.json` 落 `$EXT_PLUGIN_CONFIG_DIR/tvbox`；`go/seed/catalog.json` 由
`-refresh-once` 抓取生成并 `go:embed`，首启/断网兜底；首启若种子带 ok 结果，立即定下默认生效源，不等首轮刷新。
刷新 16 并发，全量 374 条（点播 109，含多仓展开子源；直播 100）实测约 35s。`user.php` 判为点播配置 44 条 ok，
iptv.clbug.com 97 个分类 94 条 ok；其余进「失效/未识别」不参与切换。默认 12h 自动刷新（页面可改 1~168h 或关）；
刷新后生效源失效/消失会自动兜底切换（点播优先直连配置、直播优先 IPv4 央视频道）并写进 `lastRefreshResult`。

**踩到的数据坑（已在引擎处理，复用照抄）**：
- TVBox 配置普遍带 `//` 行注释 / 整行注释 / BOM，`spider` 常写相对路径（`./jar/fan.txt;md5;xxx`，甚至有伪装成
  `.jpg;md5;` 的）：`cleanJSONText` 必须按字符串状态机剥注释（不能伤 `http://` 和字符串内 `//`），`resolveRef`
  对 `;md5;` 后缀只补全分号前 URL。不处理的话十几个原本可用的源全被判「JSON 解析失败」。
- 中文域名（`http://影视仓.com/`、`http://宝盒接口.top`）Go `net/http` 直接发不出去：内置 RFC3492 punycode
  （`punycode.go`，零依赖）转 `xn--` 标签，未加 x/net。
- 防盗链/失效站点常返回 JPEG/PNG/WEBP 图片或 HTML 单页：`isBinaryLike` 判定后写「疑似图片/防盗链伪装」，
  不要把二进制糊进失效原因（页面显示乱码）；单路 `.m3u8` 与无 `#EXTINF` 的 `#EXTM3U` 要判「单流地址」，
  不能当直播列表。
- 多仓 `urls[]` 需展开子源（每仓 ≤60、总 ≤400）；父源 `sites=0, repoCount>0` **不允许**设为生效源（API 400），
  否则 TVBox 拿到 `urls` 会变回多仓选择页。
- `config.json` 直接输出 `json.Marshal` 的标准 JSON（注释已剥、数字用 `UseNumber` 保留），无需保留原注释。

**门禁教训**：Makefile 若加 `-trimpath`，二进制里**不含** `-X main.Version=` 构建参数串，`build.py` 的
`check_engine_version` 与 `static-gate` 都会失败（实测）。照 fakesip 不加 `-trimpath`。

**验证**：`go test`（页面解析/JSON 清理/内容分类/相对引用绝对化/`SetActive` 校验/刷新到期，附两份页面夹具）
全绿 + `go vet`；hermes 上 `-refresh-once` 35s、切换「潇洒」(111 站) 与「地方频道 · IPv4 直播」(159 台) 后
`config.json`、`/tvbox/live.m3u` 均正确变化，多仓父入口设当前被 400 拒绝；无头 Chrome 用真实 API 响应
mock 渲染四个标签页通过。本机未接真机 iKuai（仅验证引擎 + 页面 + 打包，ipk 3 个脚本/1 二进制/页面齐全）。

## 2026-12-31 TVBox 聚合 v1.0.0.2 修复开机自启开关回显（plugins/tvbox）

admin「tvbox 这个开机自启动开关勾选没有作用，下次进来还是未勾选」。

- **根因**：`tool` 无——tvbox `script/service.sh` 的 `show()` 直接算好 `__json_result__` 再 `Show __json_result__`，
  **没有定义 `__show_data()`**。固件 `/etc/ikcommon` 的 `Show()` 会先调 `__show_<TYPE>`（默认 `data`），
  函数不存在时输出 `unknown TYPE (data)` 并 return 1，导致 `show` 行动作整体失败 →
  页面 `call('show',{TYPE:'data'})` 拿不到 `autostart`，`autostart` 永远回退 0 → 复选框再次进入总是不勾选。
  `set_auto_start` 本身没问题（`Command` 把 `enabled=1` 做 `local $@` 动态作用域，写文件成功）。
- **修法**：把原 `show()` 主体改名为 `__show_data()`（`__json_result__` 保持全局、末尾 `return 0`），
  另加 `show() { Show __json_result__; }`；与 fakesip/netfence 等 19 个正常插件同构。
- **复现/验证**：按 genz 固件 `/etc/ikcommon` 原样复制 `Show`/`Command` 写最小 harness（`/tmp/tbtest_run.sh`）：
  旧版 `show` 输出 `unknown TYPE (data)`；修复后 `set_auto_start enabled=1` → 落 `autostart` 文件、
  `show` 回读 `autostart:1`；`enabled=0` → 删文件、回读 0。`bash -n`、`make static-gate`、`go test` 全过。
- **版本**：`1.0.0.1 → 1.0.0.2`（仅注入版本号重编引擎）；releasenotes 不含 `" \ 反引号 $ 换行`。
- **同类隐患**：`grep -L __show_data plugins/*/script/service.sh` 仍列出 frps/mds/npc/nps/smartdns/socks5/vnt
  7 个，非本轮范围，未动。

## 2026-12-31 NetLoom(runhooks) v1.7.2.32 需求组从 Git 仓库同步（用户名密码 / SSH 私钥）

**用户诉求**：「需求组需要新增从 git 仓库同步的同步，需要支持用户名密码和 ssh 两种方式。因为 ssh 方式，那么需要有私钥哦。」

**仓库约定**（与本地镜像仓库 `devops/netloom` 一致）：根目录「一个需求组一个顶层文件夹」，
文件夹名 = 需求组名称，文件夹内 `group.json` 为组元数据（id/enabled/rule_ids/custom_rule_ids/devices/domain_mode/domains/capture_mode 等），`*.js` 为该组绑定脚本（逐个一一对应，不合并不去重）。

**改动**
- 新增 `go/internal/gitsync`（纯 Go `github.com/go-git/go-git/v5 v5.16.3`，设备无需安装 git；只升该版本，最新版要求 go 1.26 而构建机是 go 1.25）：
  - `Config` 持久化在 `<dataDir>/git-sync/config.json`（0600）：url/branch/auth_type(none|basic|ssh)/username/password/private_key/passphrase + 最近一次同步结果 + ledger（managed_groups 文件夹名→组 ID、managed_scripts）。
  - 认证：basic → `http.BasicAuth`；ssh → `gitssh.PublicKeys{User: sshUser(cfg), Signer, HostKeyCallback: InsecureIgnoreHostKey()}`（私钥支持 PEM/OpenSSH 与口令，`ssh.ParsePrivateKey` 失败再试 `ParsePrivateKeyWithPassphrase`）。
  - 同步：每次清空 `git-sync/repo` 重新 `PlainCloneContext`（分支取 ReferenceName + SingleBranch）→ 扫描带 `group.json` 的顶层文件夹（以文件夹名为组名；脚本清单以文件夹内实际 `*.js` 为准，与 group.json 声明不一致给 warning）→ 脚本逐个写入 `script.Gallery`（内容相同不重写）→ `groups.Store.Create/Update/Delete`（按 group.json id 匹配已有组，改名仍更新原组；无合法 id 时复用本地同名组或按文件夹名生成确定性 grp-<sha1 前10位>）→ 账本里消失的组删除、不再被任何组引用的旧同步脚本从脚本库移除 → `onScriptChange` 热重载脚本。
  - 密钥只写不读：View 只回 `has_password/has_private_key/has_passphrase`；PUT/MCP 密钥留空 = 保持原值；错误信息 `redact` 掉密码/口令。
- REST：`GET/PUT /api/groups/git-sync`、`POST /api/groups/git-sync/run`（`internal/api/groups_gitsync.go`；精确路径注册在 `/api/groups/` 前缀之前不会落进 groupsItem）。`api.Deps` 加 `GitSync`；`app.go` 在 `groups.NewStore` 之后、`mcp.New` 之前构造 `gitsync.NewService(cfg.DataDir, groupsStore, gallery, reloadScripts, log)` 并注入两边。
- MCP：新增 `get_group_git_sync`、`set_group_git_sync`（局部更新，省略字段保持原值）、`run_group_git_sync` 三个工具（`internal/mcp/gitsync_tools.go`，`Deps.GitSync`），`legacy.go` 清单与 `go/docs/mcp.md` 同步更新。
- WebUI：需求组工具条加「Git 仓库同步」按钮，打开右侧抽屉配置仓库地址/分支/认证方式（无认证 / 用户名密码 / SSH 私钥+可选口令）、仅保存配置、立即同步（先保存再同步）、显示最近一次同步结果与提示；密钥框重新打开恒为空且提示「已保存，留空不修改」。
- 顺带修复订阅清理误删：`subscription.Manager.applyAll` 原来删除所有不在 want 里的 `sub-*.js`，会把 git 同步写入的 `sub-sub-47976438-1.js`（真机上由订阅 sub-sub-47976438 生成、被 win10-百度云加速组引用）当过期订阅产物删掉 → 改为只删 `script-gen.json` 里有生成记录的（`prev[name] != ""`）。
- 版本 `1.7.2.31 → 1.7.2.32`；`html/index.html` 的 `netloom-version` 同步改 1.7.2.32（原停留在 1.7.2.30）。

**踩坑**
- go-git `PublicKeys.User` 直接作为 SSH 登录名：曾无条件用默认 `git`，地址是 `ssh://gitea@...` 时认证被拒（`attempted methods [none publickey]`）→ 用户名优先级必须是「地址里的 user（`ssh://user@host` 或 `user@host:path`）> 配置 username > git」，见 `sshUser()`。
- 订阅层 `applyAll` 的 `sub-*.js` 清理与 git 同步脚本命名空间冲突（见上）；下次同步重复写同一脚本就是这个在删。
- `go get github.com/go-git/go-git/v5@latest` 会拉 v5.19.5 并把 `go.mod` 顶到 `go 1.26.0`（构建机 go 1.25.0 编不了），必须钉 `@v5.16.3`（要求 go 1.23.0，go.mod 保持 1.25.0）。
- 构建机 root 非交互 shell 的 PATH 没有 go，需 `export PATH=$PATH:/usr/local/go/bin`；构建机没有 rsync，用 `tar | ssh tar -x`；`/api/groups/git-sync` 是把 `git-sync` 当组 ID 的常见误路由点（精确路径已注册，不落 groupsItem）。

**验证**
- 构建机 `go vet ./...`、`go test ./...` 25 包全绿；新增单测：`gitsync`（本地 repo 同步/幂等/改名保 id/删组删脚本/仍被引用脚本保留/名称不一致与缺 group.json 提示/配置校验与密钥掩码/加密私钥口令/sshUser/cloneURL/失败脱敏）、`mcp`（工具暴露/局部更新/密钥不回显/非法配置）；`gofmt` 改动文件干净。
- 真实仓库联调（构建机 + 编译后的引擎 binary + Playwright）：配置 gitea `ssh://gitea@git.itgank.com:2222/devops/netloom.git` + 私钥，REST 同步返回 9 组 36 脚本（组名与脚本数逐组一一对应：爱奇艺／奇异果TV 24、洪恩svip 5、小伴龙svip 2、其余各 1、学信网替换规则 0），第二次同步零变更；`/tmp/gs-data/scripts` 实际落盘 36 个文件（含 `sub-sub-47976438-1.js`）。
- WebUI 无头 Chromium 实测：打开抽屉 → 填 SSH 地址/私钥 → 立即同步 → 提示「同步完成: 新增 9 组 / 更新 0 组 / 删除 0 组，写入脚本 36 个 / 移除 0 个」、页面出现 9 张需求组卡片；刷新后私钥框为空且 placeholder 显示「已保存，留空不修改」，URL 保留，0 page error。
- 打包：`1.7.2.32` 内嵌字符串 3 处、旧版本 0；新资源 `index-BDdg9cd2.js`/`index-DjGio3EW.css` 各 2 处、旧 `index-H2IywYOr.js`/`index-CAwUl6Kp.css` 0；PT_INTERP 为空；ipk 内二进制与源二进制 MD5 一致（`a20bf22e21c58175ace3f148dabd6306`），大小 25,313,464（+3.6MB from go-git），ipk ~9.7MB。
- **未做**：真机升级（10.10.10.1）未验证；HTTPS 用户名密码仅走配置/单测，未对真实 HTTPS 私仓联调（SSH 已对真实 gitea 联调通过）；未 push（按 §3.3 由用户推送）。

## 2026-12-31 OpenClash v1.0.34.18 修复 mihomo 监听 0.0.0.0 把 7890 等端口暴露到 WAN（含 TVBox 触发链复盘）

- **用户反馈**：「openclash 的插件怎么又把 7890 这些端口包括在 wan 口了啊」→「是不是今天加的 tvbox 导致的啊」→ 重申「所有插件的端口只能在 lan 口，写进 AGENTS.md」。
- **因果链**：openclash `go/core.go` 默认 `config.yaml` 一直是 `bind-address: '*'` + `dns.listen: 0.0.0.0:7874` → mihomo 的 7890/7891/7892/7893/7874 监听 0.0.0.0（含 WAN）。2026-12-10 admin 撤除 WAN/插件 iptables guard 后改成「服务只绑 lan1 IP」，其它 8 个插件改了监听地址，但 openclash 由 mihomo config 驱动从未实际绑过 lan1 IP；设备上残留的旧 `PLUGIN_LAN_GUARD` 链一直挡着没暴露。2026-12-31 安装/升级 TVBox 时 `install.sh` 调共享 helper `lan_guard_all()` → `lan_guard_del` 把旧 `PLUGIN_LAN_GUARD` 链删掉（2026-12-10 既定行为），openclash 的 0.0.0.0 监听因此直接暴露到 WAN。**TVBox 只是触发器，根因是 openclash 未按统一约定只绑 lan1 IP**。
- **修法**（`plugins/openclash`）：
  - 新增 `go/lanbind.go`：`resolveLanBindAddr()` 与 `plugin_lan_bind.sh:lan_bind_addr()` 同口径（lan1 逻辑口 IPv4 → `/sys/class/net/lan1/brif` 成员网卡内网 IPv4 → 兜底 127.0.0.1，绝不 0.0.0.0）；`enforceLanBindYAML` 把顶层 `bind-address` 强制设为 lan1 IP、`dns.listen` 主机强制 lan1 IP（端口保留，默认 7874）；`lanBindSatisfied` 文本快扫。
  - 所有写路径强制收敛：`defaultConfig`（新装首次生成直接绑 lan1 IP）、`ensureConfigLocked`（老配置 `bind-address:'*'` / `0.0.0.0:7874` 在启动快路径不满足 → 走一次整份解析迁移，之后稳态仍走 6MB 文本快路径）、`SaveConfig`（原始文本/JSON 保存）、`hPatchConfigs`（`bind-address` 列为受保护键直接 400 拒绝；`dns` patch 的 listen 主机强制 lan1 IP）、`syncPatchToConfigFile`、`mergeConfig`（订阅合并）、`ensureDNSDefaults`。
  - `script/self_proxy.sh`：设备自身流量/DNS 的 nat OUTPUT 规则由 `REDIRECT --to-ports` 改 `DNAT --to-destination <lan1 IP>:<port>`（OUTPUT 的 REDIRECT 目的固定 127.0.0.1，mihomo 只绑 lan1 IP 时收不到）；`self_bind_ip()` 复用 `lan_bind_addr()`；`self-apply` 回执多 `bind_addr`，state 行多 `bind=<ip>`（不影响 `selfCommitted` 既有 pending=1 判定）。
  - 页面 `CFG_GROUPS` 的 `bind-address` / `dns.listen` 标签标注「插件固定为 lan1 内网 IP」。
  - 版本 `1.0.34.17 → 1.0.34.18`；releasenotes 只保留当前版本（291 字，无 `"` `\` 反引号 `$` 换行）。
- **验证**：构建机 `gofmt` / `go vet ./...` / `go test -count=1 ./...` 全绿（新增 `go/lanbind_test.go` 9 个用例：lan1/bridge/兜底选取、dns.listen 端口保留、enforce 幂等、文本快扫、defaultConfig、EnsureConfig 老配置迁移+幂等、SaveConfig、syncPatchToConfigFile、hPatchConfigs 拒 bind-address+强改 dns 主机）；`bash -n script/self_proxy.sh`；桩 `ip` 输出 192.168.9.1 实跑 `self_proxy.sh apply` 生成 3 条 `DNAT --to-destination 192.168.9.1:{7874,7892}`、无 REDIRECT 残留；`make build-go` 出 15,990,968 字节静态二进制（PT_INTERP=0，md5 `c421d09a624617b870a4257b8c41742e`）；build.py 出 `plugin-openclash-x86_64-v1.0.34.18-Build202612311410.ipk`（28,473,039 字节，sha256 `cf5b21dd…`，包内 `bin/openclashd` 与源 MD5 一致，metadata 1.0.34.18）；构建机（无 lan1）烟测 `openclashd -no-core` 生成的 config.yaml 为 `bind-address: 127.0.0.1` / `listen: 127.0.0.1:7874`（回退 loopback，不再是 0.0.0.0），`/api/health` 报 1.0.34.18。
- **未做**：真机升级与 `/proc/net/tcp` 实测未做；未 push。

## 2026-12-31 OpenClash v1.0.34.20 修复 1.0.34.18 开起来就断网（nat REDIRECT 在只绑 lan1 IP 时失效）

- **现象**：产线升级 1.0.34.18 并启动 OpenClash 后整机无法上网（百度都打不开），回滚 1.0.34.17 立刻恢复；用户要求不在 i.itgank.com 上验证，改在测试机 `192.168.9.1`（固件 Build202612040857，admin/12345678，登录要 `mod-passwd:1` + `passwd=md5(pw)` + `pass=base64("salt_11"+pw)`）验证。
- **根因（测试机复现坐实）**：1.0.34.18 把 mihomo 的 `bind-address` / `dns.listen` 固定成 lan1 IP 后，`script/transparent.sh` 的 nat 透明链仍用 `-j REDIRECT --to-ports <port>`。REDIRECT 的目的地址由内核按「入接口主地址」改写（桥成员口/WAN 口等无匹配地址时回退 `127.0.0.1`），不会落到只监听 `lan1 IP:<port>` 的 mihomo → LAN 的 DNS(53) 与 TCP 透明代理全部打到无监听地址。测试机证据：升级 1.0.34.18 启动后（config `bind-address: 192.168.9.1`、`dns.listen: 192.168.9.1:7874`），从外部向 `192.168.9.1:53` 的 UDP DNS 查询由正常应答变为超时；1.0.34.5/1.0.34.17（bind `*`）正常，因为监听 0.0.0.0 时 127.0.0.1 也能收到。
- **修法**（`plugins/openclash`）：
  - `script/transparent.sh` 新增 `cfg_bind_ip()` / `cfg_dnat_bind()`：读顶层 `bind-address`，为具体非回环 IPv4 时 `gen_rules` 与 `gen_live_rules` 的 TCP/DNS 规则改 `-j DNAT --to-destination <bind>:<port>`，TPROXY 改 `--on-ip <bind>`；通配（`*`/`0.0.0.0`/空）或 `127.0.0.1` 保留原 REDIRECT / `--on-ip 0.0.0.0`（兼容旧配置）。
  - 版本 `1.0.34.18 → 1.0.34.20`：远端 main 的 `992525b` 已把回滚到 1.0.34.17 的包占用了 `1.0.34.19`（`rollback(openclash)`）并在 `05568cf` revert 了 1.0.34.18，因此本修法 rebase 到远端 main 之上（重新带回 f120334 的 lan1 绑定修复 + 本文 DNAT 修复），版本号直接取 `1.0.34.20`，重编 `bins/openclash-x86_64`（`-X main.Version=1.0.34.20`，静态 ELF PT_INTERP 空）。
- **验证**：
  - 新增 `tests/lanbind-dnat.sh`（Mac 本机用桩 `flock` 跑通 validate 与 apply 两条路径）20/20 PASS：lan1 IP → DNAT 7892/7874 + TPROXY on-ip 192.168.9.1、无 REDIRECT 残留；`*`/`127.0.0.1` → 保留 REDIRECT；带引号/行尾注释正确解析；既有 `port-forward-guard.sh` 的 validate 全 PASS（Mac 无 `flock` 时 apply 类旧用例受环境限制，Linux 构建机不受影响）。
  - ipk：`plugin-openclash-x86_64-v1.0.34.20-Build202612311556.ipk`（28,550,211 字节，本地 `/tmp/plugbuild20/ipk/`）。
  - 测试机 `192.168.9.1` 真机验证（本地镜像装同代码 1.0.34.19 构建）：1.0.34.18 → `192.168.9.1:53` UDP DNS 超时（复现）；升级后 `status=1 / coreRunning=1 / apiUp=1 / core_version=v1.19.34 / rules_active=1`，`bind-address=192.168.9.1`、`dns.listen=192.168.9.1:7874`，`192.168.9.1:53` UDP 与 TCP 查询均恢复 `OK ancount=1`，经 `192.168.9.1:7890` 显式代理访问 `www.baidu.com` HTTP/HTTPS 均 200。测试机临时镜像源已删除、官方源已恢复。
- **边界**：未动生产 `i.itgank.com`；已推送 main 由 CI 发布 1.0.34.20 到官方源，测试机通过官方源升级 1.0.34.20 复验。


## 2026-01-01 NetLoom(runhooks) v1.7.2.33 需求组计数拆分 + Git 同步保留 group.json 语义

- **用户反馈**：「小伴龙为例，勾选的脚本的数量都对不上啊，仓库只有2个js，而页面上查看有6个自定义js啊」；此前还说需求组和本地 `/Users/xudingjun/ai/netloom` 对不上、刚同步又出现重复偏差数据。
- **根因 1（页面「自定义」计数误导）**：`go/web/src/components/groups.tsx` 卡片徽标「自定义 N」= `ownCustomEntries(g).rules.length + scripts.length`，把**自定义规则**与**自定义脚本**相加成一个数。小伴龙svip 有 6 条私有规则（`xbl-svip-player-headers` / `purchase-headers` / `login-headers` / `userinfo-headers` / `cors` / `purchase-isbuy`，是规则库里的 header/body_replace 规则，不是 js 文件）+ 2 个绑定脚本（`xbl-svip.js`、`ella-svip.js`），页面上的 6 实际是规则数，与仓库 2 个 js 无关却被当成自定义 js 数。修复：卡片拆成 4 个独立计数——公共规则 / **已选脚本**（`g.scripts.length`，与仓库 `*.js` 一一对应）/ 自定义规则 / 自定义脚本；编辑器 ①公共规则 ②订阅 ③自定义 三段分别显示「规则 N 条 / 脚本 M 个」。旧 `groups-custom-count-<id>` data-testid 拆为 `groups-custom-rules-count-<id>` / `groups-custom-scripts-count-<id>`，新增 `groups-scripts-count-<id>`。
- **根因 2（git-sync 制造偏差）**：`internal/gitsync/gitsync.go` 的 `scanRepo` 按文件名字母序重排 `scripts`（忽略 group.json 声明顺序）；`buildGroup` 把 `custom_scripts` 强制写成全部 `scripts`（忽略 group.json 的 `custom_scripts`）。导致同步后 4 组（爱奇艺／洪恩／小伴龙／win10）的数组顺序 / custom_scripts 与本地仓库 group.json 不一致，二次同步也非严格幂等（`sync.py --dry-run` 报 meta updated 4）。修复：scripts 顺序以 group.json 声明的 scripts 为准，未声明文件按字母序补末尾；custom_scripts 按 group.json 取值并过滤到实际存在的脚本（group.json 未声明该字段时才回退为全部脚本）。新增回归 `TestSyncPreservesScriptOrderAndCustomScripts`。
- **线上数据现场**：`i.itgank.com` NetLoom 最近一次 git-sync 为 00:16:14（commit `452c68d` = 本地仓库/gitea HEAD）；但 00:20~00:22 小伴龙svip 的脚本绑定被清空（`scripts=[]`、`custom_scripts=[]`，`xbl-svip.js` 从脚本库消失、`ella-svip.js` 仍在），与本地仓库 2 个 js 不一致；升级 1.7.2.33 后需重新 git-sync 从仓库恢复 2 个脚本并修正 4 组元数据偏差。
- **构建/验证**：构建机 `npm run build` 出新 bundle `index-DrscPLWU.js` 并替换 `internal/webui/dist/`（旧 `index-BDdg9cd2.js` 删除）；`go vet ./internal/gitsync/...`、`go test -count=1 ./...` 全绿（含新回归）；`make build-go` 出 1.7.2.33（25,317,560 字节，md5 `12fdcbd71193c42a99829841fbbf22b8`）并同步到 `bins/runhooks-x86_64`；`build.py` 出 `plugin-runhooks-x86_64-v1.7.2.33-Build202612311628.ipk`（9,690,396 字节）。


## 2026-01-01 NetLoom(runhooks) v1.7.2.34 需求组自定义脚本与公共脚本库分离

- **用户反馈**：「netloom 的规则库里面出现了一堆需求组里面自定义的脚本，这是不对的啊。需求组自定义的脚本是不能出现在公共规则库里面的，也不能被其他需求组看见啊。产线的 netloom 要更新，数据也要分离调整。」
- **根因**：此前需求组自定义脚本与公共/订阅脚本同放 `scripts/*.js` 一个目录，归属只靠 group.custom_scripts 让前端做过滤（`ownedScriptNames`）。公共接口 `GET /api/scripts`、MCP `list_scripts` 返回整目录所有 `.js`；历史迭代改名/删除后残留的 12 个无主旧脚本（`hen-math.js` / `hen-pinyin.js` / `hen-shizi.js` / `hen-write.js` / `hen-classstudent.js` / `mg-vip.js` / `mg-adblock.js` / `mg-ott-vip.js` / `tx-vip.js` / `iqiyi-vip.js` / `gitv-pseudo-svip.js` / `gitv-vip-all.js`，注释里都写着所属需求组）不在任何 custom_scripts 里，于是出现在规则库并出现在每个需求组编辑器的「①公共规则」脚本可选列表（被其他需求组看见）。
- **修法**（`plugins/runhooks`）：
  - `internal/script/templates.go`：新增 `AddGroup/ReadGroup/RemoveGroup/ListGroupInstalled`（私有目录 `scripts/.groups/<groupID>/`，groupID 严格 `grp-` 校验）、`PrivateOwner/ReadAny/RemoveAny/HasScript`、`MigrateOwnedToPrivate`（把历史遗留在公共目录的组自有脚本迁入私有目录，幂等、冲突保留私有副本清公共副本）。公共列表 `ListInstalled` 只扫顶层文件，天然看不到 `.groups/`。
  - `internal/script/runner.go`：`Reload` 同时加载顶层公共脚本与 `.groups/<groupID>/*.js` 私有脚本（运行时仍执行）。
  - `internal/app/app.go`：启动时按各需求组 `custom_scripts`（含旧版 `grp-` 前缀脚本）自动迁移到私有目录并 `reloadScripts()`；`internal/app/groups_sources.go` 的 `ScriptExists` 改用 `gallery.HasScript`（公共+私有）。新增 `internal/script/group_scripts_test.go` 覆盖分离/迁移/Runner 加载。
  - `internal/gitsync/gitsync.go`：仓库同步改为 `ReadGroup/AddGroup` 写对应组私有目录并清理同名公共副本；清理组脚本用 `RemoveAny` 且引用检查含 `CustomScripts`。
  - `internal/api/phaseb.go`：`POST /api/scripts/import` 支持 `group` 字段写私有目录；`GET/DELETE /api/scripts/<name>` 私有脚本必须带正确 `?group=<gid>`（否则 404）；`GET /api/scripts` 只列顶层公共/订阅脚本。
  - `internal/mcp/server.go`：`list_scripts` 仍只列公共脚本；`get_script` 改 `ReadAny`、`remove_script` 改 `RemoveAny`。
  - 前端 `web/src/components/groups.tsx`：自定义脚本读取/保存/删除带归属组 `group` 参数；编辑器 ①公共规则/②订阅/③自定义脚本列表因公共列表不含私有脚本而天然隔离。
  - 版本 `1.7.2.33 → 1.7.2.34`；`/Users/xudingjun/ai/netloom/sync.py` 同步脚本适配：`list_scripts` 只含公共脚本，组脚本由 `list_groups` 的 scripts 补齐，未分组提示只看公共脚本。
- **验证**：构建机 `go test -count=1 ./...` 25 包全绿；`npm run build` 出 `index-C2syjc6E.js`（替换 `index-DrscPLWU.js`）；`make build-go` 1.7.2.34（25,342,136 字节，md5 `832051162716507fe5da9f8ba936dd6c`）；ipk `plugin-runhooks-x86_64-v1.7.2.34-Build202612311642.ipk`（9,698,910 字节）。
- **产线数据调整**：升级 1.7.2.34 后启动迁移自动把 35 个 custom_scripts 移入私有目录；剩余公共脚本中的 12 个历史无主旧脚本先本地备份再经 `DELETE /api/scripts/<name>` 清理（保留订阅生成的 `sub-sub-47976438-1.js`）。

### 2026-01-01 NetLoom(runhooks) v1.7.2.35 分离边界修复

- 1.7.2.34 上线后发现两处边界: ① `win10-百度云加速/group.json` 的 `sub-sub-47976438-1.js` 名字是订阅脚本(`sub-*.js`)，却被 git-sync 当成组自定义脚本写进组私有目录并从公共目录删掉（订阅脚本应留公共订阅脚本库）；② 公共脚本列表为空时 `/api/scripts` 与 MCP `list_scripts` 返回 `null`，本地 `/Users/xudingjun/ai/netloom/sync.py` 的 `set(...["scripts"])` 直接 TypeError。
- 修法：`gitsync` 中 `sub-` 前缀脚本仍走 `gallery.Read/Add` 公共目录，其余写 `ReadGroup/AddGroup` 私有目录并清理同名公共副本；`/api/scripts`、MCP `list_scripts` 空列表返回 `[]`；`sync.py` 加 `or []` 并已提交/推送 gitea（commit `6fd127a`，含 1.7.2.34 适配）。新增 gitsync 订阅脚本地回归。
- 构建：`go test` 相关包+全量通过；`make build-go` 1.7.2.35（md5 `816bbbc09a4bbfb6473672651b81c3ad`）；ipk `plugin-runhooks-x86_64-v1.7.2.35-Build*.ipk`；前端 bundle 与 1.7.2.34 相同（`index-C2syjc6E.js`）。
- 产线数据修复：1.7.2.34 的 git-sync 曾把 `sub-sub-47976438-1.js` 搬进 `grp-94aba87daa` 私有目录，升级 1.7.2.35 后删除私有副本并再次 git-sync 写回公共目录；12 个历史无主脚本已本地备份到 `/tmp/netloom-orphan-scripts-backup.json` 后经 API 删除。


### 2026-01-01 NetLoom(runhooks) v1.7.2.36 需求组自定义规则与公共规则库分离

- **用户反馈**：「公共规则库里面还有好几个洪恩的脚本，还有叽里呱啦的脚本啊」——规则库 public 列表仍出现 `hen-h5-no-cache` / `hen-sw-block` / `hen-h5-html-no-store`（洪恩）、`jll-svip`（叽里呱啦）、`imp-42713540` 等 5 条无主遗留规则（不在任何 group.custom_rule_ids，历史迭代残留，与 12 个孤儿脚本同源）。
- **修法**：`internal/groups/groups.go` 新增 `RuleOwnedBy/OwnedRuleIDs/RuleOwner`（custom_rule_ids ∪ 旧版 grp- 前缀兜底）；`internal/api/rules.go` `GET /api/rules` 默认只返回公共规则，`?group=<gid>` 额外返回该组自定义规则（组不存在 404），`GET/PUT/DELETE /api/rules/<id>` 对组自定义规则必须带正确 `?group=<gid>` 否则 404；`internal/mcp/server.go` `list_rules` 同口径（可选 group 参数）；前端 `groups.tsx` 打开编辑器时按组拉取 `?group=<gid>` 作为编辑器 allRules（公共规则 + 本组自定义规则），保存/删除自定义规则后刷新。新增回归 `internal/api/rules_scope_test.go`（Groups 为 nil 时行为不变，旧用例不受影响）。
- **构建**：`go test -count=1 ./...` 全绿；`npm run build` 出 `index-C6TqE_vJ.js`；`make build-go` 1.7.2.36（md5 `e107d5223d9ed25ce23317614b184341`）；ipk `plugin-runhooks-x86_64-v1.7.2.36-Build202612311707.ipk`（9,703,411 字节）。
- **产线数据**：5 条无主遗留规则备份到 `/tmp/netloom-orphan-rules-backup.json` 后经 `DELETE /api/rules/<id>` 清理；清理后规则库 public 规则只剩 10 条 builtin。


### 2026-01-01 NetLoom(runhooks) v1.7.2.37 Git 仓库口径定型: 文件夹=组自定义脚本

- **用户口径**：「需求组里面的自定义脚本都属于每个需求组自己，本地仓库需要这些数据，要一一对应；公共库的是公共库的」——仓库文件夹里的 *.js 就是该组自定义脚本（custom_scripts 一一对应）；公共/订阅脚本（如 win10 绑定的订阅脚本 `sub-sub-47976438-1.js`）属于公共订阅脚本库，不进仓库文件夹。
- **修法**（`internal/gitsync/gitsync.go`）：① `scanRepo` 文件夹顺序按 group.json 的 `custom_scripts` 声明排定（未声明文件按字母序补尾，声明与文件夹不一致时告警）；② `buildGroup` 的 `Scripts`= group.json 的 `scripts` 绑定清单（可引用公共/订阅脚本，不再被文件夹内容覆盖；未声明才回退文件夹），`CustomScripts`= 文件夹文件（排除 `sub-*` 订阅命名）；③ 新增回归 `TestSyncBindingKeepsPublicScriptReference`（绑定引用公共脚本、文件夹无该文件时不落任何库）。
- **构建**：`go test -count=1 ./...` 全绿；`make build-go` 1.7.2.37（md5 `92a12420165a4c83e1a5c66983181ba9`）；ipk `plugin-runhooks-x86_64-v1.7.2.37-Build202612312345.ipk`（9,702,870 字节）。
- **配套**：本地镜像仓库 `/Users/xudingjun/ai/netloom`（gitea devops/netloom）已改为「每组 rules.json 镜像该组自定义规则 + 文件夹 js 仅镜像该组自定义脚本（custom_scripts 一一对应）」，公共/订阅脚本不再落仓库；该仓库为后续产线 git 同步的唯一权威源。


### 2026-01-01 NetLoom(runhooks) v1.7.2.38 Git 仓库双向同步补全规则方向

- **用户口径**：「需要，这是一个双向的」——本地镜像仓库(gitea devops/netloom)每组 rules.json 里的自定义规则定义，要能在 git 到产线同步时导入规则库，与脚本方向对等。
- **修法**（internal/gitsync/gitsync.go）：scanRepo 解析每组 rules.json 进 repoGroup.ruleDefs；同步时先导入规则定义再更新组：按 id 幂等 upsert（rules.Chain.UpsertRules），导入后 Enabled=false（激活统一由组勾选管理），内容一致（忽略 Enabled, reflect.DeepEqual）则跳过；sub-* 订阅命名空间、未登记归属(custom_rule_ids)的定义跳过并告警；未归属本组的既有规则(含 builtin/公共)不覆盖；账本新增 managed_rules：仓库删除的规则定义在无任何组归属时随同步从规则库清理，仅删 rules.json 而组仍登记归属则保留规则并告警 rules.json 缺失；同步结果新增 rules_upserted/rules_removed，页面 GitSyncResult 展示并在完成提示计数；NewService 签名加 chain/onRulesChange（变更后热更新引擎规则 slot）。
- **回归**：TestSyncImportsAndPrunesRuleDefinitions（导入/幂等/内容变化重导入/rules.json 缺失保持现状/归属与定义同时删除才清理）；testEnv.rules。
- **构建**：go test 全绿；make build-go 1.7.2.38（md5 0a1fb3ddbfb3cf87531ae91035b45e44）；ipk 9,712,261 字节。
- **首次上线预期**：产线 50 条自定义规则定义与仓库镜像内容一致，首次同步 rules_upserted=0（仅登记账本），后续仓库改动才产生导入/清理。


### 2026-01-01 NetLoom(runhooks) v1.7.2.39 仓库一一对应(不汇总不拆分)

- **用户口径**：「我要的是一一对应，不是乱拆分乱合并」——产线需求组有多少条自定义规则、多少个已选脚本，仓库组文件夹就放多少个独立文件，不合并成 rules.json，也不把一项拆成多份。
- **仓库格式**：每组 `group.json` + 每条自定义规则一个 `<规则id>.json` + 每个已选脚本一个 `<脚本名>.js`；小伴龙svip = 2 个 js + 6 个规则 json + group.json = 9 文件，与产线「已选脚本 2 / 自定义规则 6」逐条对应。
- **修法**：`internal/gitsync/gitsync.go` scanRepo 解析每组除 group.json 外的 `*.json` 为单条规则定义(兼容旧 rules.json)，双向同步按此导入/清理；`/Users/xudingjun/ai/netloom` 的 sync.py 与 README 同步改为一一对应格式(已推送 gitea e90ac7c，50 个规则 json + 36 个脚本 js)。新增 `TestSyncPerRuleJSONFiles`。
- **构建**：`go test -count=1 ./...` 全绿；`make build-go` 1.7.2.39（md5 `e5414bdf84b73ae7576012a22dcdb0a8`）；ipk `plugin-runhooks-x86_64-v1.7.2.39-Build202701010019.ipk`（9,845,761 字节）。


### 2027-01-01 NetLoom(runhooks) v1.7.3.0 → v1.7.3.1 全功能解密改写平台

- **用户口径**：「扩大 netloom 的功能范围，把上面的能力都加到 netloom 里面去，让 netloom 变成一个全功能解密改写平台」「理论上能实现的也先都做到 netloom 里面去，做好口子带接入」。
- **v1.7.3.0 骨架**：新增独立包 `internal/protocol/`（引擎核心不再含单 App 业务代码）；`registry.go` 原生处理器注册表（`HookSlots.Native` 改为注册表，panic 隔离 + 连续失败熔断 + 命中/耗时/错误统计 + 热启停）；`upm.go` 从 `internal/proxy/wasu_upm.go` 抽离并保留 v1.7.2.50 行为（固定服务端公钥 `AKEr...`、固定客户端 512 位 RSA 密钥对、`encryptV=2/V=2`、`price/originalPrice/isFee` 归零）；`crypto.go` + `sm4.go` 通用原语（RSA PKCS#1 v1.5 含 512 位、AES/SM4/3DES/RC4/XOR/HMAC/PBKDF2，SM4 国标向量通过）；`session.go` 会话密钥仓库（按 scope+name 隔离）；`js.go` Goja 受限 `crypto` 绑定；`dsl.go` 配置驱动流水线；`api.go` `/api/protocol/*` REST + `ui.go` 内置管理页。
- **v1.7.3.1 完整数据面**：`dataplane.go` TCP/UDP 透明接管（`SO_ORIGINAL_DST` 读 REDIRECT 原始目标、`StreamHandler` / `FrameRelay` / `LengthPrefixCodec`，默认关闭）；`quic.go` `QUICHandler` 注册表 + `QUICPolicy`（block 丢首包逼回 TCP 或可插拔 QUIC MITM）；`extensions.go` `KeyProvider`/`Signer`/`CodecPlugin` 注册；DSL 新增 `scriptHook` / `extractKey` / `signer` / `plugin`；`mcp/protocol_tools.go` 新增 6 个 MCP 工具（`protocol_overview/handler/key/spec/dataplane/crypto`）；密钥 0600 + PBKDF2+AES-256-GCM 加密备份；处理器 `maxRps`/`maxInFlight` 配额与拒绝计数。
- **文档**：新增权威中文使用说明 `plugins/runhooks/go/docs/protocol-platform.md`（453 行，覆盖架构、REST 16 路由、MCP 6 工具、DSL 规范、Goja crypto 函数、Handler/扩展开发、TCP/UDP、QUIC、密钥备份、配额熔断、UPM 案例、排障与版本兼容）；同步更新 `plugins/runhooks/README.md`、`go/README.md`、`go/docs/mcp.md`、`go/docs/http3-status.md`、`go/docs/USAGE.md`。
- **构建/升级**：`go test -count=1 ./...` 全绿（含 `TestSM4StandardVector`、`TestRSA512HandmadePKCS1`、`TestExtensionPointsAndDataplane`、`TestDSLScriptHookAndExtractKey`）；静态门禁 `STATIC_OK`；ipk `plugin-runhooks-x86_64-v1.7.3.1-Build202701011142.ipk`（9,971,970 字节）；源码推 GitHub `1269dee`。已升级测试机 `192.168.9.1` 到 1.7.3.1，`/api/protocol/overview`、数据面/QUIC/配额/密钥加密备份/管理页实测通过；产线 `10.10.10.1` 保持 1.7.2.50（华数TV 实测稳定）。

### 2027-01-01 NetLoom(runhooks) v1.7.3.2 运维工具箱「使用说明」全面更新

- **用户口径**：「是 netloom 的运维工具里面的使用说明也要写详细清楚」。
- **改动**：`plugins/runhooks/go/web/src/components/settings-panel.tsx` 的 `section === "help"` 新增 7 个卡片（全功能解密改写平台总览 / 管理页+REST+MCP 入口 / 原生处理器与 UPM 案例 / DSL 与 Goja crypto / TCP-UDP 数据面与 QUIC / 会话密钥与加密备份 / 故障排查），并在「观测步骤」末尾引导至新平台；hint 改为「观测步骤、CA 安装与全功能解密改写平台」。
- **构建/实测**：`npm run build`（tsc -b && vite build）通过，新 bundle `index-Brg3M79_.js`；`make build-go` 1.7.3.2，静态门禁 STATIC_OK；ipk `plugin-runhooks-x86_64-v1.7.3.2-Build202701011341.ipk`（9,841,396 字节）；已升级 `192.168.9.1` 至 1.7.3.2，`#tool=help` 实际渲染核对 7 个新卡片完整、无乱码/截断/重叠。

### 2027-01-02 产线配置事故与错误操作复盘（必读，避免重犯）

本轮在产线（`i.itgank.com / 10.10.10.1`）排障与恢复中发生了多次人为错误操作，全部已修复并同步到 `/Users/xudingjun/ai/netloom`（gitea `f0fe0ca` + `STATE.json` + `AGENTS.md`）。以下逐条记录根因、后果与正确做法：

1. **`PUT /api/groups/{id}` 当局部更新用**（最严重）：只传 `{"devices":...}` → 整组替换把 9 个组的 `enabled` 置 false、`domains`/`rule_ids`/`scripts` 清空，`effective` 只剩 1 组 1 域名，华数TV 等全部失效。
   - 正确：先 `GET /api/groups/{id}` 取完整对象，改目标字段后**整对象 PUT**；或用 MCP `update_group`。改完 `GET /api/groups` 核对 `effective` 组数/域名数/规则数/启用状态。
2. **`set_capture` 传 `capture=on`**：服务脚本只认 `capture=true`，其它值走 else 分支执行 `iptables_del` + `__engine_capture 0`，导致两台设备全部停止抓包（`capture=0 / enginePaused=1 / rulesOn=0`）。
   - 正确：`plugin_runhooks set_capture {"capture":"true"}`（关闭 `"false"`）；回读 `show TYPE=data` 的 `capture=1` 与 `/api/capture` 的 `paused=false`。
3. **关闭设备 Wi-Fi / 改 Wi-Fi MAC**（越界）：`svc wifi disable; sleep 2; svc wifi enable` → ADB 立即断线、后续 enable 未执行；再 `su -c "ip link set wlan0 address aa:dc:57:17:d2:16"` 使平板彻底离线，需用户物理重启恢复。随机 MAC 变化还导致网关 ARP 缓存指向旧 MAC，设备能 ping 同网段 10.10.11.12 但 ping 不通网关 10.10.11.1、DNS 失败。
   - 正确：**绝不关设备 Wi-Fi、绝不改设备 MAC**。随机 MAC 变化在 netloom 侧把设备改为按 IP 匹配（已固化：10.10.11.10 仅 IP）；网关 ARP 陈旧时只 `su -c "ip neigh del 10.10.11.1 dev wlan0"` 触发重新 ARP。
4. **nftables 同优先级 hook 抢占**：OpenClash `table ip openclash` 与 NetLoom `table ip runhooks` 各自在 nat prerouting 下发 80/443 REDIRECT，同优先级内核只挂先注册者，NetLoom 计数器恒 0。
   - 正确：单一 NAT 归属（已落地 OpenClash 1.0.36.0 / NetLoom 1.7.4.1）：OpenClash 统一生成引流，按 netloom `devices.json` 的 IP+MAC 直转 `:18062`，其余走 OpenClash；NetLoom 不再自建竞争表。
5. **UPM 动态学习服务端公钥 / 静态密文替换**：动态学 `/um` 公钥在清 `httpcache` 后与固定服务端公钥不一致 → 全量 `470 CRYPT_FAIL`；静态替换 `/e` `/p` 密文 → `0299.UPM0014`。
   - 正确：固定服务端公钥 + 内嵌固定客户端密钥对 + `encryptV=2 / V=2`（`internal/protocol/upm.go`），零外部中转。
6. **WebView 坏进程标记**：`SandboxedProcessService: process is bad` 导致 H5 白屏/转圈，`force-stop` 清不掉；正确做法是**重启整个平板**，别反复改端口/缓存。

**产线现状基线**：NetLoom 1.7.4.1 / OpenClash 1.0.36.0；9 组全启用、33 域名 54 规则 37 脚本；`capture=true / paused=false`；10.10.11.10 按 IP 匹配；华数TV `wasu-vip.js` 空 VAST 去广告 + UPM 原生通道；洪恩数学 `hen-math.js` + 3 条 H5 缓存规则；`STATE.json` 与镜像仓库均为最新。
