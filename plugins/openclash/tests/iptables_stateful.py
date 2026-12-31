#!/usr/bin/env python3
# OpenClash 透明脚本的有状态 iptables-save/iptables-restore/iptables 桩。
import json, os, shlex, sys
STATE=os.environ['MOCK_IPT_STATE']
tool=os.path.basename(sys.argv[0])
def load():
    with open(STATE) as f:return json.load(f)
def save(s):
    with open(STATE,'w') as f:json.dump(s,f,sort_keys=True)
def die(msg,code=1):
    print(msg,file=sys.stderr);sys.exit(code)
def dump(s):
    builtins={'nat':{'PREROUTING'},'mangle':{'PREROUTING'},'filter':{'INPUT'}}
    for table,chains in s['tables'].items():
        print('*'+table)
        for chain,rules in chains.items():
            print(':'+chain+(' ACCEPT' if chain in builtins.get(table,set()) else ' -')+' [0:0]')
        for rules in chains.values():
            for rule in rules:print(rule)
        print('COMMIT')
def do_iptables(s,args):
    if '-S' not in args:return 0
    table=args[args.index('-t')+1]
    chain=args[args.index('-S')+1] if args[-1]!='-S' else None
    chains=s['tables'].get(table,{})
    if chain is not None:
        if chain not in chains:return 1
        print(('-P ' if chain=='PREROUTING' or chain=='INPUT' else '-N ')+chain+' ACCEPT' if chain=='PREROUTING' or chain=='INPUT' else '-N '+chain)
        for r in chains[chain]:print(r)
    else:
        for rs in chains.values():
            for r in rs:print(r)
    return 0
def apply_rule(s,table,line):
    a=shlex.split(line)
    if not a:return
    if a[0].startswith(':'):
        s['tables'][table].setdefault(a[0][1:],[]);return
    op=a[0]
    if op=='COMMIT':return
    if op in ('-F','-X'):
        chain=a[1]
        if chain not in s['tables'][table]:die('missing chain '+chain,2)
        if op=='-F':s['tables'][table][chain]=[]
        else:del s['tables'][table][chain]
        return
    if op not in ('-A','-D','-I'):die('unsupported '+line,2)
    chain=a[1]
    chains=s['tables'][table]
    if chain not in chains:die('missing parent '+chain,2)
    if op=='-I':
        i=2;pos=1
        if a[i].isdigit():pos=int(a[i]);i+=1
        chains[chain].insert(pos-1,'-A '+chain+' '+' '.join(a[i:]));return
    rule='-A '+chain+' '+' '.join(a[2:])
    if op=='-A':chains[chain].append(rule);return
    try:chains[chain].remove(rule)
    except ValueError:die('delete absent rule: '+rule,2)
def do_restore(s,args):
    if '--noflush' not in args:die('test requires --noflush',2)
    path=args[-1]
    with open(path) as f:lines=[x.strip() for x in f if x.strip()]
    # --test 必须只读；真实 restore 失败也不预改状态。
    if '--test' in args:return 0
    if os.environ.get('MOCK_RESTORE_FAIL')=='1':return 1
    table=None
    for line in lines:
        if line.startswith('*'):table=line[1:];continue
        if table is None:die('rule outside table',2)
        apply_rule(s,table,line)
    save(s);return 0
s=load()
if tool=='iptables-save':dump(s);sys.exit(0)
if tool=='iptables-restore':sys.exit(do_restore(s,sys.argv[1:]))
if tool=='iptables':sys.exit(do_iptables(s,sys.argv[1:]))
die('unknown tool '+tool,2)
