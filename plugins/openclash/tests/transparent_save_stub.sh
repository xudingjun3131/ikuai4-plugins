#!/bin/sh
# 透明脚本测试共用：iptables-save 的最小空快照。
cat <<'EOF'
*nat
:PREROUTING ACCEPT [0:0]
COMMIT
*mangle
:PREROUTING ACCEPT [0:0]
COMMIT
*filter
:INPUT ACCEPT [0:0]
COMMIT
EOF
