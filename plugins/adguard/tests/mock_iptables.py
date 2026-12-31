#!/usr/bin/env python3
import json, os, sys
state_path = os.environ['AG_IPT_STATE']
log_path = os.environ['AG_IPT_LOG']
family = 'ip6' if os.path.basename(sys.argv[0]) == 'ip6tables' else 'ip'
try:
    state = json.load(open(state_path))
except Exception:
    state = {'ip': [], 'ip6': []}
args = sys.argv[1:]
with open(log_path, 'a') as f:
    f.write(family + ' ' + ' '.join(args) + '\n')
rules = state.setdefault(family, [])
if '-S' in args:
    print('\n'.join(rules))
    sys.exit(0)
for op in ('-C', '-A', '-D'):
    if op in args:
        i = args.index(op)
        rendered = '-A ' + ' '.join(args[i+1:])
        if op == '-C':
            sys.exit(0 if rendered in rules else 1)
        if op == '-A':
            rules.append(rendered)
        elif rendered in rules:
            rules.remove(rendered)
        break
json.dump(state, open(state_path, 'w'))
sys.exit(0)
