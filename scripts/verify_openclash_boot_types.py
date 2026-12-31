#!/usr/bin/env python3
"""openclash 安装四种类型 × autostart 两态：boot 按标志，new/upgrade/reinstall 无条件 start。"""
import os, shutil, subprocess, json
RC='/root/.hermes/cache/scratch/iptverify/rootfs'
B='/opt/ikuai4-plugins/plugins/openclash'
STUB='''#!/bin/bash
echo "CALL $1" >> "${PGBOOT_LOG:-/tmp/pgoc_calls.log}"
exit 0
'''
n='openclash'
inst=RC+'/etc/log/plugins_installed/'+n
cfg=RC+'/etc/log/plugins_configs/'+n
shutil.rmtree(inst,ignore_errors=True);shutil.rmtree(cfg,ignore_errors=True)
for p in (RC+'/usr/ikuai/function/plugin_'+n,RC+'/usr/ikuai/www/plugins/'+n):
    try:os.unlink(p)
    except Exception:pass
os.makedirs(inst+'/html',exist_ok=True);os.makedirs(inst+'/script',exist_ok=True)
os.makedirs(inst+'/bin',exist_ok=True);os.makedirs(cfg,exist_ok=True)
shutil.copyfile(B+'/install.sh',inst+'/install.sh')
open(inst+'/html/metadata.json','w').write(json.dumps({"name":n}))
open(inst+'/script/service.sh','w').write(STUB)
open(inst+'/bin/openclashd','wb').write(b'\0'*200000)
os.chmod(inst+'/install.sh',0o755);os.chmod(inst+'/script/service.sh',0o755)
for t in ('boot','new','upgrade','reinstall'):
    line=[]
    for flag in (0,1):
        af=cfg+'/autostart'
        try:os.unlink(af)
        except Exception:pass
        if flag:open(af,'w').write('1')
        log=RC+'/tmp/pgoc_'+t+'_'+str(flag)+'.log'
        try:os.unlink(log)
        except Exception:pass
        wrap='''#!/bin/bash
export EXT_PLUGIN_CONFIG_DIR=/etc/log/plugins_configs
export EXT_PLUGIN_INSTALL_DIR=/etc/log/plugins_installed
export EXT_PLUGIN_LOG_DIR=/etc/log/plugins_configs
export EXT_PLUGIN_IPK_DIR=/etc/log/plugins
export PATH=/usr/sbin:/usr/bin:/bin
export PGBOOT_LOG=/tmp/pgoc_%s_%s.log
exec bash /etc/log/plugins_installed/openclash/install.sh %s
'''%(t,flag,t)
        open(RC+'/tmp/bootwrap.sh','w').write(wrap)
        subprocess.run('chmod -R u+w '+inst+' '+cfg,shell=True)
        subprocess.run('chroot '+RC+' /bin/bash /tmp/bootwrap.sh',shell=True,capture_output=True)
        subprocess.run('sleep 0.4',shell=True)
        try:ls=open(log).read().splitlines()
        except Exception:ls=[]
        line.append(sum(1 for l in ls if l.strip()=='CALL start'))
    print('%-12s 无标志=%s 有标志=%s'%(t,line[0],line[1]))
print('期望: boot 0/1; new/upgrade/reinstall 1/1')
