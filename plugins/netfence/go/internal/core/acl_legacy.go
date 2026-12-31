package core

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// 加固固件能力实证(2026-12-01, /tmp/fixp/m0658 明文 rootfs + vmlinux317):
//   - usr/sbin/nft 不存在; usr/sbin/iptables -> xtables-legacy-multi (v1.8.3)
//   - vmlinux 里 nft_do_chain / nf_tables_* 符号 0 命中, lib/modules 无 nf_tables.ko
//
// 即厂商内核根本没编 nftables 子系统。v1.1.x 的 /api/acl/apply 只会跑
// `nft -f -`, 在这台设备上 100% 失败(页面错误文案里已猜到「固件可能无 nft」)。
//
// 本版补第二条落地路径: 用固件自带的 iptables-legacy 下发 L3 封禁。只使用
// 内建目标 DROP/RETURN/ACCEPT, 不需要任何 libxt_*.so 扩展, 因此不需要动固件。
// 仍保留「先预览、二次确认才下发、按自有链整链撤销」的既有安全语义。
const legacyChain = "NETFENCE_FWD"

type ACLBackend string

const (
	BackendNFTables ACLBackend = "nftables"
	BackendIPTables ACLBackend = "iptables-legacy"
	BackendNone     ACLBackend = "none"
)

// lookPath 是可替换的探针接缝, 单测用 PATH 形态 shim 复刻设备无 nft 的场景。
var lookPath = exec.LookPath

// DetectACLBackend: 有 nft 用 nftables, 否则退回 firmware 的 iptables-legacy。
func DetectACLBackend() ACLBackend {
	if _, err := lookPath("nft"); err == nil {
		return BackendNFTables
	}
	if _, err := lookPath("iptables"); err == nil {
		return BackendIPTables
	}
	return BackendNone
}

func sortedUnique(ss []string) []string {
	m := map[string]bool{}
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		if s == "" || m[s] {
			continue
		}
		if !IsValidIPSpec(s) {
			continue
		}
		m[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// RenderIPTablesLegacy 生成 iptables-restore 格式的只读预览(纯函数, 不下发)。
// 放行优先于封禁; 未匹配的包从自有链返回 FORWARD, 不会切断网络。
func RenderIPTablesLegacy(c ACLConfig) (string, error) {
	if c.Table == "" {
		c.Table = "netfence"
	}
	if !validTableName(c.Table) {
		return "", fmt.Errorf("非法表名 %q", c.Table)
	}
	for _, s := range append(append([]string{}, c.BlockIPs...), c.AllowIPs...) {
		if !IsValidIPSpec(s) {
			return "", fmt.Errorf("非法封禁/放行地址 %q", s)
		}
	}
	for _, i := range c.LANIfaces {
		if !validIface(i) {
			return "", fmt.Errorf("非法接口名 %q", i)
		}
	}
	block, allow := sortedUnique(c.BlockIPs), sortedUnique(c.AllowIPs)
	var b strings.Builder
	fmt.Fprintf(&b, "*filter\n")
	fmt.Fprintf(&b, "# netfence %s ruleset - DO NOT EDIT, regenerate from policy UI\n", BackendIPTables)
	fmt.Fprintf(&b, "# chain %s; only explicitly listed IPs/CIDRs are dropped\n", legacyChain)
	// [--test 兼容性] 不要把 "-A FORWARD -j <自有链>" 写进 restore 文本:
	// iptables-restore 在 --test / --noflush 下不会先创建用户链, 跳到一个还不存在的
	// 链会直接 "line N failed"。跳链由 applyIPTablesLegacy 用 -C/-I 幂等挂载, 这里
	// 只留说明, 保证本文本既能被固件 iptables-restore --test 解析, 也能 --noflush 下发。
	fmt.Fprintf(&b, "# FORWARD 跳链由 apply 用 iptables -C/-I 幂等挂载, 不在本 restore 文本内\n")
	fmt.Fprintf(&b, ":%s - [0:0]\n", legacyChain)
	for _, s := range allow {
		fmt.Fprintf(&b, "-A %s -s %s -j RETURN\n", legacyChain, s)
		fmt.Fprintf(&b, "-A %s -d %s -j RETURN\n", legacyChain, s)
	}
	for _, s := range block {
		fmt.Fprintf(&b, "-A %s -s %s -j DROP\n", legacyChain, s)
		fmt.Fprintf(&b, "-A %s -d %s -j DROP\n", legacyChain, s)
	}
	fmt.Fprintf(&b, "COMMIT\n")
	return b.String(), nil
}

// runIPT 是可替换的执行接缝; 与 runNft 同理, 便于无 root 单测与形态 shim。
var runIPT = func(args ...string) (string, error) {
	out, err := exec.Command("iptables", args...).CombinedOutput()
	return string(out), err
}

func applyIPTablesLegacy(c ACLConfig) (string, error) {
	// 先跑一遍渲染做输入校验, 保证非法 IP 不会拼进命令行
	if _, err := RenderIPTablesLegacy(c); err != nil {
		return "", err
	}
	var log strings.Builder
	must := func(args ...string) error {
		o, err := runIPT(args...)
		if o != "" {
			log.WriteString(o)
		}
		if err != nil {
			return fmt.Errorf("iptables %s: %w", strings.Join(args, " "), err)
		}
		return nil
	}
	// 1. 幂等建链(已存在会报错, 忽略)
	_, _ = runIPT("-t", "filter", "-N", legacyChain)
	// 2. 跳链只挂一次
	if _, err := runIPT("-t", "filter", "-C", "FORWARD", "-j", legacyChain); err != nil {
		if err := must("-t", "filter", "-I", "FORWARD", "1", "-j", legacyChain); err != nil {
			return log.String(), err
		}
	}
	// 3. 只清空自己的链, 不碰 FORWARD 上别人的规则
	if err := must("-t", "filter", "-F", legacyChain); err != nil {
		return log.String(), err
	}
	// 4. 放行优先, 5. 封禁
	for _, s := range sortedUnique(c.AllowIPs) {
		if err := must("-t", "filter", "-A", legacyChain, "-s", s, "-j", "RETURN"); err != nil {
			return log.String(), err
		}
		if err := must("-t", "filter", "-A", legacyChain, "-d", s, "-j", "RETURN"); err != nil {
			return log.String(), err
		}
	}
	for _, s := range sortedUnique(c.BlockIPs) {
		if err := must("-t", "filter", "-A", legacyChain, "-s", s, "-j", "DROP"); err != nil {
			return log.String(), err
		}
		if err := must("-t", "filter", "-A", legacyChain, "-d", s, "-j", "DROP"); err != nil {
			return log.String(), err
		}
	}
	return log.String(), nil
}

func flushIPTablesLegacy() (string, error) {
	var log strings.Builder
	collect := func(args ...string) {
		o, _ := runIPT(args...)
		if o != "" {
			log.WriteString(o)
		}
	}
	for i := 0; i < 8; i++ {
		if _, err := runIPT("-t", "filter", "-C", "FORWARD", "-j", legacyChain); err != nil {
			break
		}
		collect("-t", "filter", "-D", "FORWARD", "-j", legacyChain)
	}
	collect("-t", "filter", "-F", legacyChain)
	collect("-t", "filter", "-X", legacyChain)
	return log.String(), nil
}

// ApplyACL 按探测到的后端下发。返回 (后端, 工具输出, 错误)。
func ApplyACL(c ACLConfig) (ACLBackend, string, error) {
	b := DetectACLBackend()
	switch b {
	case BackendNFTables:
		rs, err := RenderACL(c)
		if err != nil {
			return b, "", err
		}
		out, err := ApplyRuleset(rs)
		return b, out, err
	case BackendIPTables:
		out, err := applyIPTablesLegacy(c)
		return b, out, err
	default:
		return b, "", fmt.Errorf("未找到 nft 或 iptables, 无法下发 L3 规则")
	}
}

// FlushACL 撤销自有规则。nft 后端按表名整表删, iptables 后端按自有链整链删。
func FlushACL(c ACLConfig) (ACLBackend, string, error) {
	b := DetectACLBackend()
	switch b {
	case BackendNFTables:
		out, err := FlushRuleset(c.Table)
		return b, out, err
	case BackendIPTables:
		out, err := flushIPTablesLegacy()
		return b, out, err
	default:
		return b, "", fmt.Errorf("未找到 nft 或 iptables, 无法撤销 L3 规则")
	}
}
