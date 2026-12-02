#!/bin/bash
# fakesip v1.0.2 后端真框架验证（chroot 固件 rootfs 可写副本）
set -u
RC=/root/.hermes/cache/scratch/iptverify/rootfs
IPK=$(ls /root/.hermes/cache/scratch/fs102build/out/ipk/plugin-fakesip-x86_64-v1.0.2-Build*.ipk | head -1)
INST=$RC/etc/log/plugins_installed/fakesip
CFG=$RC/etc/log/plugins_configs/fakesip
LOG=/tmp/fs102_backend.log
: > "$LOG"

rm -rf "$INST" "$CFG" "$RC/usr/ikuai/function/plugin_fakesip" "$RC/usr/ikuai/www/plugins/fakesip"
mkdir -p "$INST" "$CFG" "$RC/tmp" "$RC/usr/ikuai/www/plugins"
tar -xzf "$IPK" -C "$INST"
chmod +x "$INST/install.sh" "$INST/script/service.sh"
ln -sfn /etc/log/plugins_installed/fakesip/script/service.sh "$RC/usr/ikuai/function/plugin_fakesip"

cat > "$RC/tmp/run_fakesip.sh" <<'EOF'
#!/bin/bash
export EXT_PLUGIN_CONFIG_DIR=/etc/log/plugins_configs
export EXT_PLUGIN_INSTALL_DIR=/etc/log/plugins_installed
export EXT_PLUGIN_LOG_DIR=/etc/log/plugins_configs/fakesip
exec /usr/ikuai/function/func_api.sh plugin_fakesip "$@"
EOF
chmod +x "$RC/tmp/run_fakesip.sh"

echo "=== A) set_auto_start / show 真框架 ===" | tee -a "$LOG"
rm -f "$CFG/autostart"
echo -n "  enabled=1 -> " | tee -a "$LOG"
chroot "$RC" /bin/bash /tmp/run_fakesip.sh set_auto_start enabled=1 2>/dev/null | tee -a "$LOG"
echo "  autostart 文件: $([ -f "$CFG/autostart" ] && cat "$CFG/autostart" || echo '(不存在)')" | tee -a "$LOG"
echo -n "  show 回读 -> " | tee -a "$LOG"
chroot "$RC" /bin/bash /tmp/run_fakesip.sh show TYPE=data 2>/dev/null | tee -a "$LOG"
echo -n "  enabled=0 -> " | tee -a "$LOG"
chroot "$RC" /bin/bash /tmp/run_fakesip.sh set_auto_start enabled=0 2>/dev/null | tee -a "$LOG"
echo "  autostart 文件: $([ -f "$CFG/autostart" ] && echo 仍存在 || echo '已删除')" | tee -a "$LOG"
echo -n "  show 回读 -> " | tee -a "$LOG"
chroot "$RC" /bin/bash /tmp/run_fakesip.sh show TYPE=data 2>/dev/null | tee -a "$LOG"

echo | tee -a "$LOG"
echo "=== B) install.sh boot 分支是否按标志拉起引擎 ===" | tee -a "$LOG"
# 把引擎二进制换成写日志的桩，只记录「start 是否被调用」，不真起 AF_PACKET
cp "$INST/bin/fakesipd" "$RC/tmp/fakesipd.real"
cat > "$INST/bin/fakesipd" <<'EOF'
#!/bin/bash
echo "ENGINE_CALLED $*" >> /tmp/fs_boot_calls.log
exit 0
EOF
chmod +x "$INST/bin/fakesipd"
cat > "$RC/tmp/run_boot.sh" <<'EOF'
#!/bin/bash
export EXT_PLUGIN_CONFIG_DIR=/etc/log/plugins_configs
export EXT_PLUGIN_INSTALL_DIR=/etc/log/plugins_installed
export EXT_PLUGIN_LOG_DIR=/etc/log/plugins_configs/fakesip
exec bash /etc/log/plugins_installed/fakesip/install.sh "${1-boot}"
EOF
chmod +x "$RC/tmp/run_boot.sh"

for CASE in boot_no_flag boot_with_flag upgrade_no_flag uninstall_symlink; do
  rm -f "$CFG/autostart" "$RC/tmp/fs_boot_calls.log"
  case "$CASE" in
    boot_with_flag) echo 1 > "$CFG/autostart" ;;
    *) : ;;
  esac
  case "$CASE" in
    uninstall_symlink)
      chroot "$RC" /bin/bash -c 'export EXT_PLUGIN_CONFIG_DIR=/etc/log/plugins_configs; export EXT_PLUGIN_INSTALL_DIR=/etc/log/plugins_installed; bash /etc/log/plugins_installed/fakesip/uninstall.sh' >/dev/null 2>&1
      ;;
    upgrade_no_flag) chroot "$RC" /bin/bash /tmp/run_boot.sh upgrade >/dev/null 2>&1 ;;
    *) chroot "$RC" /bin/bash /tmp/run_boot.sh boot >/dev/null 2>&1 ;;
  esac
  N=$(awk 'BEGIN{n=0} /ENGINE_CALLED/{n++} END{print n}' "$RC/tmp/fs_boot_calls.log" 2>/dev/null || echo 0); N=${N:-0}
  # uninstall 场景用目录是否被清判断
  if [ "$CASE" = "uninstall_symlink" ]; then
    echo "  $CASE: 安装目录已清=$([ -d "$INST" ] && echo NO || echo YES)  www软链已清=$([ -e "$RC/usr/ikuai/www/plugins/fakesip" ] && echo NO || echo YES)" | tee -a "$LOG"
  else
    echo "  $CASE: 引擎 start 调用次数=$N" | tee -a "$LOG"
  fi
done
[ -d "$INST/bin" ] && cp "$RC/tmp/fakesipd.real" "$INST/bin/fakesipd" 2>/dev/null || true
echo | tee -a "$LOG"
echo "=== END ===" | tee -a "$LOG"
