#!/bin/bash /etc/ikcommon
PLUGIN_NAME="adguard"
# [storage-anchor] 环境变量由框架 helper 解析(存储卷上的 config.sh / p5 默认值),
# 旧固件(无 helper)回退 sda3 引导文件
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

# [rootfs空间修复] 工作目录放存储分区: /tmp 在 rootfs RAM 盘(仅剩~6MB),
# AdGuardHome 解压后 ~20MB, 解压到 /tmp 必 ENOSPC → 二进制起不来 → 3000 端口从不监听
# [config分区空间修复] 配置分区(sda3)实测仅43MB, AdGuardHome 二进制实测30.6MB,
# 放配置分区直接占到96%只剩1.8MB(GEOIP 11MB CSV 就曾因写不进而误报"下载失败")。
# work 目录(二进制+data)改放安装目录同级 .adguard_work(数据分区2.8G, 抗升级——
# 升级只替换插件安装目录); 配置文件/过滤器仍软链留在配置目录, 语义不变。
WORK_DIR=$EXT_PLUGIN_INSTALL_DIR/../.adguard_work

# [port-display-fix] show/diag 原来用 grep -A 5 读配置, 实测设备上返回空 →
# 页面显示"DNS监听端口 0 / 管理面板 :0"(用户实踩)。两个坑: ①配置被 AG 自己
# 迁移重写后 key 行距超过 5 行; ②升级迁移后文件可能不在预期路径。
# 改为: 多路径找 yaml + 段感知 awk(不限行距) + 读不到就探测实际监听端口。
__ag_find_yaml()
{
	local f
	for f in "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/AdGuardHome.yaml" \
	         "$WORK_DIR/AdGuardHome/AdGuardHome.yaml" \
	         "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/work/AdGuardHome.yaml"; do
		[ -f "$f" ] && { echo "$f"; return 0; }
	done
	return 1
}
# 段感知取 dns 段的 port(第一个缩进 port: 行, 不限行距)
__ag_yaml_dns_port()
{
	local f="$1"
	[ -f "$f" ] || return 1
	awk '/^dns:/{f=1;next} /^[^ \t]/{f=0} f && /^[ \t]+port:/{print $2; exit}' "$f" 2>/dev/null
}
# 段感知取 http 段的 address(形如 0.0.0.0:3000)
__ag_yaml_http_addr()
{
	local f="$1"
	[ -f "$f" ] || return 1
	awk '/^http:/{f=1;next} /^[^ \t]/{f=0} f && /^[ \t]+address:/{print $2; exit}' "$f" 2>/dev/null
}
# 探测实际监听端口(配置读不到时的回退, 比显示 0 强)
__ag_probe_port()
{
	local p
	for p in "$@"; do
		(echo > /dev/tcp/127.0.0.1/$p) >/dev/null 2>&1 && { echo "$p"; return 0; }
	done
	return 1
}

set_auto_start() {
	if [ "$autostart" = "true" ]; then
		[ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ] || touch $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart
	else
		rm -f $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart
	fi
	return 0
}

# 53 接管互斥：除自身 5353 外，识别 OpenClash/NetFence/ShellCrash 与其他直连 REDIRECT。
__adguard_foreign_dns() {
	local selfport="${1:-}"
	[ -n "$selfport" ] || selfport=$(__ag_yaml_dns_port "$(__ag_find_yaml)")
	iptables -t nat -S 2>/dev/null | awk -v self="$selfport" '
		{ split($0,f," "); chain=f[2] }
		f[1]=="-A" && chain=="PREROUTING" { pre[++n]=$0 }
		f[1]=="-A" && chain!="PREROUTING" && /--dport 53/ && /-j REDIRECT/ { bad[chain]=1 }
		END {
			for(i=1;i<=n;i++) {
				line=pre[i]; if(line ~ /-j RETURN/) continue
				if(line ~ /--dport 53/ && line ~ /-j REDIRECT/) {
					port=""; if(match(line,/--to-ports [0-9]+/)) { port=substr(line,RSTART,RLENGTH); sub(/--to-ports /,"",port) }
					if(port != "5353" && port != self) print line
					continue
				}
				split(line,f," ")
				for(j=1;j<=length(f);j++) if(f[j]=="-j" && bad[f[j+1]]) { print line; break }
			}
		}'
}

set_dns_hijacking() {

	if [ "$dnshijacking" = "true" ]; then
		# [方案A] 独占 53 时不查「他方 53 规则」: AdGuard 是 53 的 owner,
		# 独占形态下 AdGuard 自己不占任何 53 REDIRECT 规则, 这条检查只会
		# 误伤(OpenClash 等仍持有 53 规则时, AdGuard 连启动都会被挡)。
		local __ag_own_port=$(__ag_yaml_dns_port "$(__ag_find_yaml)")
		if [ "$__ag_own_port" != "53" ]; then
			local foreign
			foreign=$(__adguard_foreign_dns)
			[ -z "$foreign" ] || { echo "DNS 53 已由其他插件接管，AdGuard 未抢规则: $foreign"; return 1; }
		fi
		PID=$(pidof CrashCore | awk '{print $NF}')
		if [ -n "$PID" ]; then
			if iptables -t nat -L shellcrash_dns -n 2>/dev/null | grep -q '^Chain'; then
				echo "检测到Crash正在劫持本机DNS，请先停止Crash或禁用其DNS劫持。"
				return 1
			fi
		fi

		[ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/dnshijacking" ] || touch $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/dnshijacking
		__do_dns_hijacking start
	else
		rm -f $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/dnshijacking
		__do_dns_hijacking stop
	fi
	return 0
}

# [v2.1.7.9] 判断本机某端口是否正在被监听(TCP / UDP)。
#
# 真机实测: iKuai 固件用户态是精简 busybox，【没有可用的 netstat / ss】
#   (adguard 自己的 `ss -tln` 与 netfence 的 `netstat -lnt/-lnu` 两个独立探测
#    在真机上同时返回空)。start() 的前置自检若只认 netstat，独占 53 形态下
#   AdGuardHome 根本起不来 -> 整个 DNS 停摆。故改用内核导出的 socket 表:
#   /proc/net/{tcp,tcp6,udp,udp6}，不依赖任何外部命令。
#
# 误判风险: TIME_WAIT 残留与已建立的 UDP 会话都带端口号，但不是监听:
#   - TCP 只认 st=0A(LISTEN)
#   - UDP 无 LISTEN 态，以「对端地址为 0」的未连接项为准
__ag_port_in_listen_table() {
	local p="$1" proto="$2" hex f
	case "$p" in ''|*[!0-9]*) return 1;; esac
	hex=$(printf '%04X' "$p")
	if [ "$proto" = "tcp" ]; then
		for f in "${AG_PROC_NET_TCP:-/proc/net/tcp}" "${AG_PROC_NET_TCP6:-/proc/net/tcp6}"; do
			[ -r "$f" ] || continue
			awk -v hx="$hex" '
				NR>1 { split($2,la,":"); split($3,ra,":")
				       if (toupper(la[2])==hx && ra[1]~/^0+$/ && $4=="0A") { found=1; exit } }
				END { exit found?0:1 }' "$f" 2>/dev/null && return 0
		done
	else
		for f in "${AG_PROC_NET_UDP:-/proc/net/udp}" "${AG_PROC_NET_UDP6:-/proc/net/udp6}"; do
			[ -r "$f" ] || continue
			awk -v hx="$hex" '
				NR>1 { split($2,la,":"); split($3,ra,":")
				       if (toupper(la[2])==hx && ra[1]~/^0+$/) { found=1; exit } }
				END { exit found?0:1 }' "$f" 2>/dev/null && return 0
		done
	fi
	return 1
}

__ag_dns_listener_ready() {
	local p="$1" tries=0
	case "$p" in ''|*[!0-9]*) return 1;; esac
	[ "$p" -ge 1 ] && [ "$p" -le 65535 ] || return 1
	while [ "$tries" -lt "${AG_DNS_READY_RETRIES:-15}" ]; do
		if __ag_port_in_listen_table "$p" tcp && __ag_port_in_listen_table "$p" udp; then
			return 0
		fi
		# 兜底: 少数固件带 netstat(有则用, 没有也不影响上面的主路径)
		if command -v netstat >/dev/null 2>&1; then
			if netstat -lnt 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$p$" && \
			   netstat -lnu 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$p$"; then
				return 0
			fi
		fi
		tries=$((tries+1)); sleep 1
	done
	return 1
}

# [方案A] 清理旧版(5353 时代)下发的 53 REDIRECT 规则。
# 端口迁到 53 后这些规则必须消失: 它们会把客户端 53 流量继续劫到 5353,
# 而 AdGuardHome 已不再监听 5353 -> 客户端 DNS 全黑洞。
# 只删「53 -> 5353」这一类精确规则, 不碰他方插件的 53 规则。
__ag_dns_drop_legacy_redirect() {
	local proto
	for proto in tcp udp; do
		while iptables -t nat -C PREROUTING -p "$proto" --dport 53 -j REDIRECT --to-ports 5353 2>/dev/null; do
			iptables -t nat -D PREROUTING -p "$proto" --dport 53 -j REDIRECT --to-ports 5353 || break
		done
		while ip6tables -t nat -C PREROUTING -p "$proto" --dport 53 -j REDIRECT --to-ports 5353 2>/dev/null; do
			ip6tables -t nat -D PREROUTING -p "$proto" --dport 53 -j REDIRECT --to-ports 5353 || break
		done
	done
	return 0
}

__do_dns_hijacking() {
	mkdir -p /tmp/iktmp
	( flock -x 9 || exit 1; __do_dns_hijacking_body "$@" ) 9>"${AG_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"
}
__do_dns_hijacking_body() {
	local action="$1"
	if [ "$action" = "start" ]; then
		local foreign yaml dns_port
		yaml=$(__ag_find_yaml)
		dns_port=$(__ag_yaml_dns_port "$yaml")
		[ -n "$dns_port" ] || dns_port=$(__ag_probe_port 53 5353)
		__ag_dns_listener_ready "$dns_port" || { echo "AdGuard DNS $dns_port 未同时监听 TCP/UDP，未下发 53 REDIRECT" >&2; return 1; }
		# [方案A] 端口就是 53 时 = 直接独占 53。
		# 此时【不下发任何 53 REDIRECT】: 自己 redirect 到自己会成环; 且 53 已由
		# AdGuardHome 本地监听, 客户端查询直连本机 53 即可, 源 IP 原样保留。
		# 旧版(5353 时代)下发的 53->5353 规则必须一并清掉, 否则它们会继续把
		# 流量劫到 5353(那里已无人监听), 把 DNS 打死。
		if [ "$dns_port" = "53" ]; then
			__ag_dns_drop_legacy_redirect
			return 0
		fi
		foreign=$(__adguard_foreign_dns)
		[ -z "$foreign" ] || { echo "DNS 53 已由其他插件接管，未追加 AdGuard REDIRECT: $foreign" >&2; return 1; }
		# 当前插件只绑定 lan1 IPv4；不下 IPv6 REDIRECT，避免黑洞其他 IPv6 DNS owner。
		iptables -t nat -C PREROUTING -p tcp --dport 53 -j REDIRECT --to-ports "$dns_port" 2>/dev/null || \
			iptables -t nat -A PREROUTING -p tcp --dport 53 -j REDIRECT --to-ports "$dns_port" || return 1
		iptables -t nat -C PREROUTING -p udp --dport 53 -j REDIRECT --to-ports "$dns_port" 2>/dev/null || \
			iptables -t nat -A PREROUTING -p udp --dport 53 -j REDIRECT --to-ports "$dns_port" || return 1
	fi
	if [ "$action" = "stop" ]; then
		local proto
		# 只删自身精确的 53-><自身端口> 规则；不碰他方插件的 53 规则。
		local yaml dns_port
		yaml=$(__ag_find_yaml); dns_port=$(__ag_yaml_dns_port "$yaml")
		[ -n "$dns_port" ] || dns_port=53
		for proto in tcp udp; do
			while iptables -t nat -C PREROUTING -p "$proto" --dport 53 -j REDIRECT --to-ports "$dns_port" 2>/dev/null; do
				iptables -t nat -D PREROUTING -p "$proto" --dport 53 -j REDIRECT --to-ports "$dns_port" || break
			done
		done
		# 兼容旧版固定 5353 与旧 IPv6 黑洞规则(端口迁移前下发的那批)。
		__ag_dns_drop_legacy_redirect
	fi
	return 0
}

show() {
	Show __json_result__
}

__show_data() {

	local status=0

	PID=$(pidof AdGuardHome | awk '{print $NF}')
	[ -n "$PID" ] && status=1
	[ -f /tmp/iktmp/plugins/adguard_installed ] || status=2

	local autostart=0
	[ -f $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart ] && autostart=1

	local dnshijacking=0
	[ -f $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/dnshijacking ] && dnshijacking=1

	local __yaml=$(__ag_find_yaml)
	local listenPort=$(__ag_yaml_dns_port "$__yaml")
	local __addr=$(__ag_yaml_http_addr "$__yaml")
	local webPort=""
	[ -n "$__addr" ] && webPort="${__addr##*:}"
	# 配置读不到就探测实际端口(修复页面显示 0)
	[ -z "$listenPort" ] && listenPort=$(__ag_probe_port 53 5353)
	[ -z "$webPort" ] && webPort=$(__ag_probe_port 3000 80 8080)


	local runningTime=""
	start_time=$(cat $WORK_DIR/adguards_start_time 2>/dev/null)
	if [ -n "$start_time" ]; then 
		time=$((`date +%s`-start_time))
		day=$((time/86400))
		[ "$day" = "0" ] && day='' || day="$day天"
		time=`date -u -d @${time} +%H小时%M分%S秒`
		runningTime="已运行: ${day}${time}"
	fi

	json_append __json_result__ autostart:int
	json_append __json_result__ status:int
	json_append __json_result__ listenPort:int
	json_append __json_result__ webPort:int
	json_append __json_result__ dnshijacking:int
	json_append __json_result__ runningTime:str

}

# [规则清理] 删掉本插件加过的所有 INPUT 规则(含旧版无 -d 的一刀切 DROP), 幂等可重入
__clean_adguard_rules()
{
	local __iface=$1 __cidr __wip
	for __cidr in 10.0.0.0/8 192.168.0.0/16 172.16.0.0/12 100.64.0.0/10; do
		while iptables -C INPUT -i "$__iface" -p tcp --dport 3000 -s $__cidr -j ACCEPT 2>/dev/null; do iptables -D INPUT -i "$__iface" -p tcp --dport 3000 -s $__cidr -j ACCEPT 2>/dev/null; done
		while iptables -C INPUT -i "$__iface" -p tcp --dport 53 -s $__cidr -j ACCEPT 2>/dev/null; do iptables -D INPUT -i "$__iface" -p tcp --dport 53 -s $__cidr -j ACCEPT 2>/dev/null; done
	done
	for __wip in $(ip -4 addr show dev $__iface 2>/dev/null | grep inet | awk '{print($2)}' | cut -d/ -f1); do
		while iptables -C INPUT -i "$__iface" -p tcp --dport 3000 -d $__wip -j DROP 2>/dev/null; do iptables -D INPUT -i "$__iface" -p tcp --dport 3000 -d $__wip -j DROP 2>/dev/null; done
		while iptables -C INPUT -i "$__iface" -p tcp --dport 53 -d $__wip -j DROP 2>/dev/null; do iptables -D INPUT -i "$__iface" -p tcp --dport 53 -d $__wip -j DROP 2>/dev/null; done
	done
	# 旧版(≤2.0.6)遗留: 不带 -d 的一刀切 DROP
	while iptables -C INPUT -i "$__iface" -p tcp --dport 3000 -j DROP 2>/dev/null; do iptables -D INPUT -i "$__iface" -p tcp --dport 3000 -j DROP 2>/dev/null; done
	while iptables -C INPUT -i "$__iface" -p tcp --dport 53 -j DROP 2>/dev/null; do iptables -D INPUT -i "$__iface" -p tcp --dport 53 -j DROP 2>/dev/null; done
	return 0
}


start() {

	# [方案A] 独占 53 (dns.port=53) 时不做「他方 53 规则」拦截:
	# AdGuard 已经是 53 的 owner, 此时拦的是别人而不是自己; 真正要避让的是
	# iKuai 固件自带 DNS 之类【监听态】占用, 由 __ag_dns_listener_ready 判定。
	# 非 53 端口(自定义)仍走老逻辑: 需要靠 REDIRECT 抢 53, 必须确认没人抢。
	local __ag_own_port=$(__ag_yaml_dns_port "$(__ag_find_yaml)")
	if [ "$__ag_own_port" != "53" ] && [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/dnshijacking" ]; then
		local foreign
		foreign=$(__adguard_foreign_dns)
		[ -z "$foreign" ] || { echo "DNS 53 已由其他插件接管，AdGuard 启动已取消: $foreign"; return 1; }
	fi
	PID=$(pidof AdGuardHome 2>/dev/null | awk '{print $NF}')
	[ -n "$PID" ] && return 0

	BIN_DIR=$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin
	AGDIR=$WORK_DIR/AdGuardHome

	# 解压到存储分区(二进制不存在才解; stop 会删二进制, 升级/重开自动生效)
	mkdir -p $AGDIR/data
	if [ ! -f $AGDIR/AdGuardHome ]; then
		tar -zxf $BIN_DIR/AdGuardHome.tar.gz -C $WORK_DIR 2>/dev/null || {
			echo "解压 AdGuardHome 失败: $BIN_DIR/AdGuardHome.tar.gz(存储空间不足或包缺失)"
			return 1
		}
	fi
	if [ ! -x $AGDIR/AdGuardHome ]; then
		chmod +x $AGDIR/AdGuardHome 2>/dev/null || { echo "二进制不可执行: $AGDIR/AdGuardHome"; return 1; }
	fi
	# 一次性迁移: 旧 work 目录在配置分区(实测占34.9MB/43MB=96%满), 新二进制
	# 就位后才清理旧目录, 保证迁移失败可回退
	local OLD_WORK=$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/work
	[ "$OLD_WORK" != "$WORK_DIR" ] && [ -d "$OLD_WORK" ] && rm -rf "$OLD_WORK" 2>/dev/null
	ln -sf $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/AdGuardHome.yaml $AGDIR/AdGuardHome.yaml
	ln -sf $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/filters $AGDIR/data/filters

	# [4.x web栈适配] 守护化启动: start-stop-daemon -b(新会话, 脱离 func 进程组/管道),
	# 失败回退子 shell 模式; stdio 全部重定向(裸 & 会继承 $(...) 管道致 SIGPIPE 打死)
	local __yaml0=$(__ag_find_yaml)
	local __addr0=$(__ag_yaml_http_addr "$__yaml0")
	local webPort=""
	[ -n "$__addr0" ] && webPort="${__addr0##*:}"
	[ -z "$webPort" ] && webPort=$(__ag_probe_port 3000 80 8080)
	[ -z "$webPort" ] && webPort=3000
	# [日志落地] AdGuardHome 的启动报错(stdout/stderr)落文件, 不再丢 /dev/null,
	# 否则"DNS起了Web没起"这类故障完全看不见原因
	local LOG=$WORK_DIR/adguard.log
	if command -v start-stop-daemon >/dev/null 2>&1; then
		start-stop-daemon -S -x $AGDIR/AdGuardHome -b -- \
			-c $AGDIR/AdGuardHome.yaml -w $AGDIR/data --no-check-update \
			>>$LOG 2>&1
	else
		( 	# [lan1-bind] 管理口/DNS 监听从通配 0.0.0.0 改为 lan1 网卡地址(不再 0.0.0.0)
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. "$(cd "$(dirname "$__slf")" && pwd)/plugin_lan_bind.sh" || { echo "plugin_lan_bind.sh 加载失败(软链自定位): $(dirname "$__slf")" >&1; __lan_bind_unavailable=1; }
	__lan_ip=$(lan_bind_addr)
	[ -z "$__lan_ip" ] && { echo "取不到 lan1 网卡地址, 安全失败不启动(不绑 0.0.0.0)" >&2; return 1; }
	__lan_ip=$__lan_ip
	for __yf in "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/AdGuardHome.yaml" "$AGDIR/AdGuardHome.yaml"; do
		[ -f "$__yf" ] && sed -i "s/0\.0\.0\.0/$__lan_ip/g" "$__yf"
	done
$AGDIR/AdGuardHome -c $AGDIR/AdGuardHome.yaml -w $AGDIR/data --no-check-update >>$LOG 2>&1 & )
	fi

	# 等待监听(最多5秒), 起不来要把原因报出来(不再静默"成功")
	local i=0
	while [ $i -lt 10 ]; do
		pidof AdGuardHome >/dev/null 2>&1 && break
		sleep 0.5
		i=$((i+1))
	done
	if ! pidof AdGuardHome >/dev/null 2>&1; then
		echo "AdGuardHome 进程未存活(工作目录: $AGDIR, 端口: $webPort); 日志: $(tail -3 $LOG 2>/dev/null | tr '\n' ' ')"
		return 1
	fi
	# Web 端口探测(最多再等3秒): 进程活着但 3000 没听=HTTP 绑定失败, 必须报出来
	local __w=0
	while [ $__w -lt 6 ]; do
		curl -s -o /dev/null -m 2 http://127.0.0.1:$webPort/ 2>/dev/null && break
		sleep 0.5
		__w=$((__w+1))
	done
	if ! curl -s -o /dev/null -m 2 http://127.0.0.1:$webPort/ 2>/dev/null; then
		echo "AdGuardHome 进程在跑但 Web 端口 $webPort 未监听(DNS 端口 $(grep -A5 '^dns' $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/AdGuardHome.yaml 2>/dev/null | grep 'port:' | awk '{print($2)}') 正常则说明仅 HTTP 绑定失败); 日志尾部: $(tail -5 $LOG 2>/dev/null | tr '\n' ' | ')"
		return 1
	fi

	if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/dnshijacking" ]; then
		if ! __do_dns_hijacking start; then
			stop
			return 1
		fi
	fi

		# [访问控制架构] 公网直连挡 / NAT 映射放 / LAN 全开 / 私有来源放行:
		#   ① 私有段(10/8,192.168/16,172.16/12,100.64/10)来源 → ACCEPT(管理网从 wan 口接入)
		#   ② 只挡"公网直连本机 WAN IP"(-d $wip): NAT 端口映射经 DNAT 后目标被改写为
		#      LAN IP, 不打 -d wan_ip, 自然放行; LAN 口(lanX)不进本规则, 全开
		#   ③ 先清旧规则再装(版本过渡: 旧版 DROP 不带 -d, 会把 NAT 映射一起挡掉)
		for iface in $(ip link show 2>/dev/null | awk -F: '/: wan[0-9]+:/{print $2}' | tr -d ' '); do
			__clean_adguard_rules "$iface"
			for cidr in 10.0.0.0/8 192.168.0.0/16 172.16.0.0/12 100.64.0.0/10; do
				iptables -C INPUT -i "$iface" -p tcp --dport 3000 -s $cidr -j ACCEPT 2>/dev/null || iptables -I INPUT 1 -i "$iface" -p tcp --dport 3000 -s $cidr -j ACCEPT
				iptables -C INPUT -i "$iface" -p tcp --dport 53 -s $cidr -j ACCEPT 2>/dev/null || iptables -I INPUT 1 -i "$iface" -p tcp --dport 53 -s $cidr -j ACCEPT
			done
			for wip in $(ip -4 addr show dev $iface 2>/dev/null | grep inet | awk '{print($2)}' | cut -d/ -f1); do
				iptables -C INPUT -i "$iface" -p tcp --dport 3000 -d $wip -j DROP 2>/dev/null || iptables -A INPUT -i "$iface" -p tcp --dport 3000 -d $wip -j DROP
				iptables -C INPUT -i "$iface" -p tcp --dport 53 -d $wip -j DROP 2>/dev/null || iptables -A INPUT -i "$iface" -p tcp --dport 53 -d $wip -j DROP
			done
		done

	echo `date +%s` > $WORK_DIR/adguards_start_time
	echo "AdGuardHome 已启动(Web 管理端口: $webPort)"
	return 0
}

# [diag] 一键诊断: 页面/终端调用, 输出每一步的状态(定位"端口没起来")
# [clean_logs] 清理 AdGuardHome 查询日志/统计(配置分区实测43MB已96%满)。
# [TYPE通道] 框架只对 show 动作回传 stdout(Exec_Return 成功即丢弃), 所以诊断/
# 清理类动作必须走 show&TYPE=xxx: __show_ 前缀函数由 Show() 分发并回显。
# 进程在跑时不能删日志(删了 inode 不释放且进程持旧 fd), 只能截断;
# 过滤规则/配置/二进制不动。tab 换空格(页面 JSON.parse 不容忍字符串里的字面 tab)。
__show_clean_logs()
{
	local freed=0 f sz list
	list=$(du -ak $WORK_DIR 2>/dev/null | sort -rn | head -15 | tr '\t\n' ' ' | tr -s ' ' | tr -d '"\\')
	for f in $WORK_DIR/data/querylog.json $WORK_DIR/data/querylog.json.* $WORK_DIR/data/stats.db; do
		[ -f "$f" ] || continue
		sz=$(wc -c < "$f" 2>/dev/null || echo 0)
		: > "$f" 2>/dev/null
		freed=$((freed + sz))
	done
	__json_result__="{\"mark\":\"clean_ran\",\"freed_kb\":$((freed / 1024)),\"files\":\"$list\",\"workdir\":\"$WORK_DIR\"}"
	return 0
}

clean_logs()
{
	__show_clean_logs
}

__show_diag()
{
	# [JSON 输出] 框架只把可解析为 JSON 的 stdout 放进 results, 纯文本会被丢弃,
	# 所以诊断信息必须包成 JSON 才能回传到页面/调用方
	local PID=$(pidof AdGuardHome 2>/dev/null | tr '\n' ',' )
	local BIN_OK=no; [ -x $WORK_DIR/AdGuardHome/AdGuardHome ] && BIN_OK=yes
	local PKG_OK=no; [ -f $EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/AdGuardHome.tar.gz ] && PKG_OK=yes
	local WR_OK=no; [ -w $WORK_DIR ] && WR_OK=yes
	local SS_CMD=$(command -v start-stop-daemon 2>/dev/null || echo "不在PATH")
	local PORTS=$(ss -tln 2>/dev/null | tr '\n' ';' )
	local __yaml=$(__ag_find_yaml)
	local __addr=$(__ag_yaml_http_addr "$__yaml")
	local __wc="${__addr##*:}"
	[ -z "$__wc" ] && __wc=$(__ag_probe_port 3000 80 8080)
	[ -z "$__wc" ] && __wc=3000
	local WEB=no; curl -s -o /dev/null -m 2 http://127.0.0.1:$__wc/ 2>/dev/null && WEB=yes
	local LOGTAIL=$(tail -15 $WORK_DIR/adguard.log 2>/dev/null | tr '\n' '|' | tr '"' "'")
	local HTTPADDR="$__addr"
	local YAMLPATH="${__yaml:-未找到}"
	local YAMLINFO=""; [ -n "$__yaml" ] && YAMLINFO="$(ls -la "$__yaml" 2>/dev/null | tr '\n' ' ')"
	local LOADAVG=$(cat /proc/loadavg 2>/dev/null)
	# [CPU 99% 诊断] busybox ps 不支持 --sort/-C, 改 /proc 采样:
	# ① 总占用率: /proc/stat 两次采样(隔2秒)
	local __c1=$(awk '/^cpu /{print $2+$3+$4+$5+$6+$7+$8}' /proc/stat 2>/dev/null)
	local __i1=$(awk '/^cpu /{print $5}' /proc/stat 2>/dev/null)
	sleep 2
	local __c2=$(awk '/^cpu /{print $2+$3+$4+$5+$6+$7+$8}' /proc/stat 2>/dev/null)
	local __i2=$(awk '/^cpu /{print $5}' /proc/stat 2>/dev/null)
	local CPUUSE=""
	if [ -n "$__c1" ] && [ -n "$__c2" ] && [ "$__c2" -gt "$__c1" ]; then
		local __dt=$((__c2-__c1)); local __di=$((__i2-__i1))
		CPUUSE="$(( (__dt-__di)*100/__dt ))%"
	fi
	# ② 进程累计 CPU ticks TOP(吃CPU的进程累计值一定最大)
	local PROCCPU=""
	local HEAVY=0
	local HEAVYINFO=""
	for __p in /proc/[0-9]*/stat; do
		[ -r "$__p" ] || continue
		local __st=$(cat "$__p" 2>/dev/null); [ -z "$__st" ] && continue
		local __t=$(echo "$__st" | awk '{print $14+$15}')
		case "$__t" in ''|*[!0-9]*) continue;; esac
		# >5000 ticks 的才细查(带 ppid+cmdline, 定位失控进程的来源)
		if [ "$__t" -gt 5000 ]; then
			local __pid=$(echo "$__st" | awk '{print $1}')
			local __ppid=$(echo "$__st" | awk '{print $4}')
			local __cmd=$(tr '\0' ' ' < /proc/$__pid/cmdline 2>/dev/null | cut -c1-100)
			PROCCPU="$PROCCPU$__pid($(echo "$__st" | awk '{print $2}'),ppid=$__ppid,cpu=$__t,cmd=$__cmd);"
			# 最重进程的现场: state/syscall/wchan(判断是死循环还是阻塞)
			if [ -z "$HEAVY" ] || [ "$__t" -gt "$HEAVY" ]; then
				HEAVY=$__t
				HEAVYINFO="pid=$__pid state=$(echo "$__st" | awk '{print $3}') syscall=$(cat /proc/$__pid/syscall 2>/dev/null | cut -c1-60) wchan=$(cat /proc/$__pid/wchan 2>/dev/null)"
			fi
		fi
	done
	# monitor_iface.sh 的 gawk 读的文件是否存在(缺失→getline 返回 -1→while(-1) 死循环)
	local FILES=""
	for __f in /proc/ikuai/stats/remote_if_stats /tmp/proc.net.dev /proc/net/dev /tmp/iktmp/monitor-ikstat/iface /tmp/iktmp/cache/ifname_comment/wan $EXT_PLUGIN_INSTALL_DIR/../..$IK_DIR_CACHE/ifname/wan; do
		if [ -f "$__f" ]; then FILES="$FILES$__f=OK($(wc -c < $__f 2>/dev/null)B);"
		else FILES="$FILES$__f=缺失!;"
		fi
	done
	FILES="$FILES| proc_ikuai_stats: $(ls /proc/ikuai/stats/ 2>/dev/null | tr '\n' ',')"
	local TMPINFO="tmp使用: $(df -h /tmp 2>/dev/null | tail -1 | awk '{print $3"/"$2" ("$5")"}')"
	local AGCPU=$(pidof AdGuardHome 2>/dev/null | awk '{print $1}')
	__json_result__="{\"diag\":{\"pid\":\"$PID\",\"binary\":\"$BIN_OK\",\"package\":\"$PKG_OK\",\"workdir_writable\":\"$WR_OK\",\"start_stop_daemon\":\"$SS_CMD\",\"ports_listening\":\"$PORTS\",\"web_port\":\"$__wc\",\"web_reachable\":\"$WEB\",\"http_address\":\"$HTTPADDR\",\"yaml_path\":\"$YAMLPATH\",\"yaml_info\":\"$YAMLINFO\",\"loadavg\":\"$LOADAVG\",\"cpu_use\":\"$CPUUSE\",\"ag_cpu\":\"$AGCPU\",\"proc_cpu_ticks\":\"$PROCCPU\",\"heavy_proc\":\"$HEAVYINFO\",\"stat_files\":\"$FILES\",\"tmp_usage\":\"$TMPINFO\",\"log_tail\":\"$LOGTAIL\"}}"
	return 0
}


diag()
{
	__show_diag
}

# [cpu-rescue] 立即降压: monitor_iface.sh 的 gawk 因 while(getline<缺失文件) 死循环
# (getline 返回 -1 → while(-1) 恒真 → 100% CPU), 积压的每个都吃满一核。
# 杀掉累计 CPU ticks > 50000 的 gawk(正常统计 gawk 一次只跑几百 ticks),
# 先把 CPU 还给设备; 根治要靠固件补丁(改 while((getline<f)>0))。
__show_kill_stuck_gawk()
{
	local killed=0 pid ticks
	for __p in /proc/[0-9]*/stat; do
		[ -r "$__p" ] || continue
		local __st=$(cat "$__p" 2>/dev/null); [ -z "$__st" ] && continue
		echo "$__st" | grep -q '(gawk)' || continue
		ticks=$(echo "$__st" | awk '{print $14+$15}')
		case "$ticks" in ''|*[!0-9]*) continue;; esac
		if [ "$ticks" -gt 50000 ]; then
			pid=$(echo "$__st" | awk '{print $1}')
			kill -9 "$pid" 2>/dev/null && killed=$((killed+1))
		fi
	done
	echo "已杀掉 $killed 个失控 gawk(>50000 ticks)"
	return 0
}

stop() {

	# 先撤 DNS/IPv4 NAT，再停监听进程，避免重定向到死端口。
	__do_dns_hijacking stop
	# 杀掉全部 AdGuardHome 进程(pidof 可能返回多个: 旧版裸& 时代的孤儿会占着
	# 3000 不放, 只杀最后一个会导致新进程 HTTP 绑定失败)
	for PID in $(pidof AdGuardHome 2>/dev/null); do
		kill $PID 2>/dev/null
	done
	sleep 1
	for PID in $(pidof AdGuardHome 2>/dev/null); do
		kill -9 $PID 2>/dev/null
	done
	# 删二进制(下次 start 重新解压, 升级即生效); 保留 data(统计/会话)
	rm -f $WORK_DIR/AdGuardHome/AdGuardHome

		# 恢复外网对3000端口的访问(全部规则清掉, 防泄漏)
		for iface in $(ip link show | awk -F: '/: wan[0-9]+:/{print $2}' | tr -d ' '); do
			__clean_adguard_rules "$iface"
		done

	return 0
}
