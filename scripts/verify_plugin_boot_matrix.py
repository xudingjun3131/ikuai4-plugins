#!/usr/bin/env python3
"""全量实证：在可写固件 rootfs 副本里 chroot 跑每个插件的 `install.sh boot`，
分别在「无 autostart 标志」「有 autostart 标志」两种状态，统计 start 调用次数。
桩 service.sh 记录所有 start/stop 调用，复刻 init_plugins.sh boot() 的入口。
"""
import os, shutil, subprocess, json, sys

RC = '/root/.hermes/cache/scratch/iptverify/rootfs'
B = '/opt/ikuai4-plugins/plugins'
STUB = '''#!/bin/bash
echo "CALL $1" >> "${PGBOOT_LOG:-/tmp/pgboot_calls.log}"
exit 0
'''
WRAP = '''#!/bin/bash
export EXT_PLUGIN_CONFIG_DIR=/etc/log/plugins_configs
export EXT_PLUGIN_INSTALL_DIR=/etc/log/plugins_installed
export EXT_PLUGIN_LOG_DIR=/etc/log/plugins_configs
export EXT_PLUGIN_IPK_DIR=/etc/log/plugins
export EXT_PLUGIN_FW_DIR=/etc/log/plugins_fw
export EXT_PLUGIN_STORAGE_SET=no
export PATH=/usr/sbin:/usr/bin:/bin
export PGBOOT_LOG=/tmp/pgboot_{n}.log
exec bash /etc/log/plugins_installed/{n}/install.sh boot
'''


def sh(c):
    return subprocess.run(c, shell=True, capture_output=True, text=True)


names = sorted(n for n in os.listdir(B) if os.path.isfile(B + '/' + n + '/install.sh'))
out = []
for n in names:
    inst = RC + '/etc/log/plugins_installed/' + n
    cfg = RC + '/etc/log/plugins_configs/' + n
    fn = RC + '/usr/ikuai/function/plugin_' + n
    www = RC + '/usr/ikuai/www/plugins/' + n
    shutil.rmtree(inst, ignore_errors=True)
    shutil.rmtree(cfg, ignore_errors=True)
    for p in (fn, www):
        try: os.unlink(p)
        except Exception: pass
    os.makedirs(inst + '/html', exist_ok=True)
    os.makedirs(inst + '/script', exist_ok=True)
    os.makedirs(cfg, exist_ok=True)
    os.makedirs(RC + '/usr/ikuai/www/plugins', exist_ok=True)
    os.makedirs(RC + '/usr/ikuai/function', exist_ok=True)
    os.makedirs(RC + '/etc/log/plugins', exist_ok=True)
    os.makedirs(RC + '/tmp/iktmp/plugins', exist_ok=True)
    # netfence 等有 bin-preflight，造够大的假引擎避免提前 return
    os.makedirs(inst + '/bin', exist_ok=True)
    for bn in ('netfenced', 'openclashd', 'fakesipd', n):
        open(inst + '/bin/' + bn, 'wb').write(b'\0' * 200000)
    shutil.copyfile(B + '/' + n + '/install.sh', inst + '/install.sh')
    open(inst + '/html/metadata.json', 'w').write(json.dumps({"name": n}))
    open(inst + '/script/service.sh', 'w').write(STUB)
    os.chmod(inst + '/install.sh', 0o755)
    os.chmod(inst + '/script/service.sh', 0o755)
    open(RC + '/tmp/bootwrap.sh', 'w').write(WRAP.format(n=n))
    os.chmod(RC + '/tmp/bootwrap.sh', 0o755)

    counts = []
    for flag in (0, 1):
        af = cfg + '/autostart'
        if os.path.exists(af): os.unlink(af)
        if flag: open(af, 'w').write('1')
        log = RC + '/tmp/pgboot_' + n + '.log'
        try: os.unlink(log)
        except Exception: pass
        sh('chmod -R u+w ' + inst + ' ' + cfg + ' ' + inst + '/bin')
        sh('chroot ' + RC + ' /bin/bash /tmp/bootwrap.sh')
        # vnt/vremote 的 start 在后台子 shell，等一下再读
        subprocess.run('sleep 0.6', shell=True)
        try:
            lines = open(log).read().splitlines()
        except Exception:
            lines = []
        counts.append(sum(1 for l in lines if l.strip() == 'CALL start'))
    # install.sh 里是否还有非桩路径的 start（chrootmgt / menu.sh 等）
    ins = open(B + '/' + n + '/install.sh', encoding='utf-8', errors='replace').read()
    other = [l.strip() for l in ins.splitlines()
             if ('start' in l and not l.strip().startswith('#')
                 and 'plugin_$PLUGIN_NAME start' not in l and 'function/plugin_' not in l)]
    out.append((n, counts[0], counts[1], other[:2]))

print('%-15s %-12s %-12s %s' % ('plugin', 'boot无标志', 'boot有标志', '非桩start行'))
verdict = []
for n, a, b, other in out:
    ok = (a == 0 and b >= 1)
    tag = 'OK' if ok else ('关不掉!' if a >= 1 else '不自启?')
    print('%-15s %-12s %-12s %-6s %s' % (n, a, b, tag, ' | '.join(x[:70] for x in other)))
    if not ok: verdict.append((n, a, b, tag))
print()
print('异常插件:', [(n, a, b, t) for n, a, b, t in verdict])
print('总数', len(out))
