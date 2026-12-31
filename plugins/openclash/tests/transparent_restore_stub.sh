#!/bin/sh
# 透明脚本测试共用：记录 restore 参数，并把事务内容展开成旧测试使用的
# “-t <表> <命令>”读数；业务断言仍检查同一批规则，不依赖逐条下发实现。
[ -n "${IPT_CALLS:-}" ] && printf 'RESTORE %s\n' "$*" >>"$IPT_CALLS"
for f in "$@";do :;done
[ -n "${IPT_CALLS:-}" ] && [ -f "$f" ] && awk -v out="$IPT_CALLS" '
  /^\*/ { table=substr($0,2); next }
  /^:/ {
    chain=substr($1,2)
    if (chain ~ /^OPENCLASH_/) print "-t " table " -N " chain >>out
    next
  }
  /^-[ADIFX]/ { print "-t " table " " $0 >>out }
' "$f"
exit 0
