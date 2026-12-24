#!/bin/bash
# runhooks C1 回归自测: 全局「只代理 / 记录」按钮移除后, capture.paused 的
# 唯一语义 = 抓包总开关的镜像。
#
# 背景(v1.7.2.23 真机实锤): 页面顶部 ribbon 的全局「只代理 / 开启记录」按钮已按
# 产品要求删除, 记录与否改由需求组内三态(又代理又记录 / 只代理不记录 / 不代理不记录)
# 决定, 组三态取代全局一刀切记录开关(与 v1.7.2.13 的设计口径一致)。
#
# 但外壳 service.sh 的 __align_capture_pause 仍是旧语义 ——
#   [ -f $CAPTURE_FLAG ] && return 0     # 抓包总开关开着就直接返回
# 于是 capture_paused.json 里陈旧的 paused=true 被原样保留。引擎侧 paused=true 时
# onRequest/onResponse 直接提前返回(连请求/响应体快照都不做), 命中需求组的流压根
# 走不到 record(), 需求组里的「又代理又记录」形同虚设: 线上表现为会话数停更
# (真机 flows=499), 必须反复开关全局按钮才恢复 —— 即用户报的
# 「需求组里面的小伴龙经常需要开启关闭一下才能代理流量」。
#
# 本自测断言 __align_capture_pause 一定把 paused 对齐到抓包总开关状态:
#   总开关开 -> paused=false (记录由需求组三态裁决)
#   总开关关 -> paused=true  (抓包关闭后一律不落库, 含显式代理流量)
# 纯构建机运行: 只抽被测函数 + 桩掉引擎 API, 不碰内核、不需 root、不连真机。
set -u
ROOT="$(mktemp -d)"
FAIL=0
ok(){ echo "  PASS  $1"; }
bad(){ echo "  FAIL  $1"; FAIL=1; }
cleanup(){ rm -rf "$ROOT"; }
trap cleanup EXIT

# [self-locate] 不硬编码 /opt/ikuai4-plugins: 按脚本自身位置推导插件根目录。
SRC="$(cd "$(dirname "$0")/.." && pwd)"
SVC_SRC="$SRC/script/service.sh"
if [ ! -f "$SVC_SRC" ]; then
	echo "  FAIL  找不到 $SVC_SRC"
	exit 1
fi

export EXT_PLUGIN_CONFIG_DIR="$ROOT/config"
export EXT_PLUGIN_LOG_DIR="$ROOT/log"
mkdir -p "$ROOT/config/runhooks" "$ROOT/log/runhooks"
export CAPTURE_FLAG="$ROOT/config/runhooks/capture_on"
export LOGDIR="$ROOT/log/runhooks"
export PAUSE_STATE="$ROOT/pause_state"

# --- 从真 service.sh 抽出被测函数 ---
# 不 source 整个 service.sh: 它依赖固件框架 helper(config.sh / EXT_PLUGIN_*),
# 裸 source 会连带触发框架逻辑。只按函数名抽出 __engine_capture / __engine_paused /
# __align_capture_pause 三段, 保证测的是真实现而不是复制品。
extract_fn() {
	awk -v fn="$1" '
		index($0, fn"()")==1 {on=1}
		on {print}
		on && /^}/ {exit}
	' "$SVC_SRC"
}

cat > "$ROOT/harness.sh" <<'EOF'
# --- 桩: 引擎 API。PUT /api/capture 落盘 paused 状态, GET /api/capture 读回。 ---
__engine_api() {
	local method=$1 path=$2 body=${3-}
	if [ "$method" = "PUT" ]; then
		case "$body" in
			*'"paused":true'*)  echo true  > "$PAUSE_STATE" ;;
			*'"paused":false'*) echo false > "$PAUSE_STATE" ;;
		esac
		echo '{"ok":true}'
		return 0
	fi
	printf '{"paused":%s}' "$(cat "$PAUSE_STATE" 2>/dev/null || echo false)"
}
EOF
extract_fn __engine_capture      >> "$ROOT/harness.sh"
extract_fn __engine_paused       >> "$ROOT/harness.sh"
extract_fn __align_capture_pause >> "$ROOT/harness.sh"

if ! grep -q '__align_capture_pause' "$ROOT/harness.sh"; then
	echo "  FAIL  没抽到 __align_capture_pause(service.sh 结构变了?)"
	exit 1
fi

# run_align <总开关 on|off> <引擎初始 paused> -> 打印 align 后的 paused 与 RC
run_align() {
	local on=$1 init=$2
	echo "$init" > "$PAUSE_STATE"
	if [ "$on" = on ]; then : > "$CAPTURE_FLAG"; else rm -f "$CAPTURE_FLAG"; fi
	bash -c '. "$1" >/dev/null 2>&1; __align_capture_pause >/dev/null 2>&1; rc=$?; printf "%s|%s" "$(__engine_paused)" "$rc"' _ "$ROOT/harness.sh"
}

echo "=== runhooks C1 回归: 记录层开关与抓包总开关对齐 ==="

# ① 核心用例: 总开关开着, 但 capture_paused.json 残留 paused=true。
#    旧实现早退不处理, paused 一直是 true -> 命中需求组的流被整批丢弃(本次缺陷)。
OUT="$(run_align on true)"
GOT="${OUT%%|*}"; RC="${OUT##*|}"
[ "$GOT" = "false" ] && ok "① 总开关开 + 残留 paused=true -> 被强制对齐为 false" \
	|| bad "① 总开关开 + 残留 paused=true -> 仍是 $GOT(应为 false); 这是本次缺陷: 陈旧 paused=true 会让需求组「又代理又记录」整批不落库"
[ "$RC" = "0" ] && ok "② 对齐成功返回 0(无告警)" || bad "② 对齐返回 RC=$RC(应 0)"

# ③ 总开关关 -> 必须强制 paused=true(抓包关闭后一律不落库, 含显式代理流量)。
OUT="$(run_align off false)"
GOT="${OUT%%|*}"
[ "$GOT" = "true" ] && ok "③ 总开关关 -> 强制 paused=true" || bad "③ 总开关关 -> 得到 $GOT(应为 true)"

# ④ 幂等: 已经对齐的状态不应被改坏。
OUT="$(run_align on false)"
GOT="${OUT%%|*}"
[ "$GOT" = "false" ] && ok "④ 总开关开 + 已 paused=false -> 保持 false(幂等)" || bad "④ 幂等被改坏: $GOT"

OUT="$(run_align off true)"
GOT="${OUT%%|*}"
[ "$GOT" = "true" ] && ok "⑤ 总开关关 + 已 paused=true -> 保持 true(幂等)" || bad "⑤ 幂等被改坏: $GOT"

# ⑥ 对齐必须真的下发过 PUT(不能只改本地变量糊弄过去)。
echo true > "$PAUSE_STATE"
: > "$CAPTURE_FLAG"
bash -c '. "$1" >/dev/null 2>&1; __align_capture_pause >/dev/null 2>&1' _ "$ROOT/harness.sh"
GOT="$(cat "$PAUSE_STATE")"
[ "$GOT" = "false" ] && ok "⑥ 通过引擎 API 真正下发 paused=false" || bad "⑥ 未真正下发, 状态仍是 $GOT"

echo "=== 结果: $([ $FAIL -eq 0 ] && echo ALL_PASS || echo HAS_FAILURE) ==="
exit $FAIL
