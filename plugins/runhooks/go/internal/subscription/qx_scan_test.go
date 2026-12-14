package subscription

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestQXScan(t *testing.T) {
	dir := os.Getenv("QX_DIR")
	if dir == "" {
		t.Skip("QX_DIR not set")
	}
	entries, _ := os.ReadDir(dir)
	type row struct {
		name, format string
		skipped, warns, rules, hosts, rewrites, scripts, refs int
		warnMsgs                                             []string
	}
	var rows []row
	warnCount := map[string]int{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		p := Parse(string(b), FormatAuto)
		r := row{name: e.Name(), format: p.Format, skipped: p.Skipped,
			warns: len(p.Warnings), rules: len(p.Rules), hosts: len(p.MitmHosts),
			rewrites: len(p.Rewrites), scripts: len(p.Scripts), refs: len(p.RemoteRefs),
			warnMsgs: p.Warnings}
		rows = append(rows, r)
		for _, w := range p.Warnings {
			// 归一化: 去掉 Lxx 与具体行内容, 只留原因
			reason := w
			if i := strings.Index(w, " — "); i >= 0 {
				reason = w[i+len(" — "):]
			}
			warnCount[reason]++
		}
	}
	ok, degraded, unrecognized, empty := 0, 0, 0, 0
	var bad []row
	for _, r := range rows {
		out := r.rules + r.hosts + r.rewrites + r.scripts + r.refs
		switch {
		case r.skipped == 0 && r.warns == 0 && out > 0:
			ok++
		case r.skipped == 0 && r.warns == 0 && out == 0:
			empty++
		case out > 0:
			degraded++
		default:
			unrecognized++
			bad = append(bad, r)
		}
	}
	fmt.Printf("TOTAL=%d OK=%d DEGRADED=%d UNRECOGNIZED=%d EMPTY=%d\n", len(rows), ok, degraded, unrecognized, empty)
	if out := os.Getenv("QX_OUT"); out != "" {
		var sb strings.Builder
		sb.WriteString("name,format,skipped,warnings,rules,hosts,rewrites,scripts,refs,class\n")
		for _, r := range rows {
			o := r.rules + r.hosts + r.rewrites + r.scripts + r.refs
			class := "OK"
			if r.skipped > 0 || r.warns > 0 {
				class = "DEGRADED"
				if o == 0 {
					class = "NON_SUBSCRIPTION_OR_UNRECOGNIZED"
				}
			}
			sb.WriteString(fmt.Sprintf("%s,%s,%d,%d,%d,%d,%d,%d,%d,%s\n", r.name, r.format,
				r.skipped, r.warns, r.rules, r.hosts, r.rewrites, r.scripts, r.refs, class))
		}
		_ = os.WriteFile(out, []byte(sb.String()), 0o644)
	}
	fmt.Println("=== 格式分布")
	fm := map[string]int{}
	for _, r := range rows {
		fm[r.format]++
	}
	for k, v := range fm {
		fmt.Printf("  %-14s %d\n", k, v)
	}
	fmt.Println("=== 警告原因 TOP")
	type kv struct {
		k string
		v int
	}
	var ws []kv
	for k, v := range warnCount {
		ws = append(ws, kv{k, v})
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].v > ws[j].v })
	for i, x := range ws {
		if i >= 25 {
			break
		}
		fmt.Printf("  %4d  %s\n", x.v, x.k)
	}
	fmt.Println("=== 非 OK 逐条明细")
	for _, r := range rows {
		out := r.rules + r.hosts + r.rewrites + r.scripts + r.refs
		if r.skipped == 0 && r.warns == 0 && out > 0 {
			continue
		}
		fmt.Printf("  %-40s fmt=%-6s skipped=%-3d warns=%-3d rules=%d hosts=%d rw=%d sc=%d refs=%d\n", r.name, r.format, r.skipped, r.warns, r.rules, r.hosts, r.rewrites, r.scripts, r.refs)
		for i, w := range r.warnMsgs {
			if i >= 6 {
				fmt.Printf("      ...还有 %d 条\n", len(r.warnMsgs)-6)
				break
			}
			fmt.Printf("      %s\n", w)
		}
	}
	fmt.Println("=== 完全不识别样本(最多 25)")
	for i, r := range bad {
		if i >= 25 {
			break
		}
		fmt.Printf("  %-40s fmt=%-6s skipped=%d warns=%d\n", r.name, r.format, r.skipped, r.warns)
	}
}
