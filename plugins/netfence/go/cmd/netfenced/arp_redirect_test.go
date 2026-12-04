package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const arpSample = `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.23     0x1         0x2         aa:bb:cc:dd:ee:ff     *        br-lan
192.168.1.24     0x1         0x0         00:00:00:00:00:00     *        br-lan
192.168.1.25     0x1         0x6         11:22:33:44:55:66     *        br-lan
10.0.0.1         0x1         0x2         00:00:00:00:00:00     *        eth0
incomplete-line
`

func Test_parseARPTable(t *testing.T) {
	m := parseARPTable(arpSample)
	if got := m["192.168.1.23"]; got != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("complete entry: got %q", got)
	}
	if _, ok := m["192.168.1.24"]; ok {
		t.Error("incomplete entry (flags 0x0) must be skipped")
	}
	if got := m["192.168.1.25"]; got != "11:22:33:44:55:66" {
		t.Errorf("static entry (flags 0x6 = COM|PERM, 官方 ARP 绑定): got %q", got)
	}
	if _, ok := m["10.0.0.1"]; ok {
		t.Error("all-zero MAC must be skipped")
	}
	if len(m) != 2 {
		t.Errorf("expect 2 valid entries, got %d: %v", len(m), m)
	}
}

func Test_parseARPTable_empty(t *testing.T) {
	if m := parseARPTable(""); len(m) != 0 {
		t.Errorf("empty input: %v", m)
	}
	if m := parseARPTable("IP address HW type Flags HW address Mask Device\n"); len(m) != 0 {
		t.Errorf("header only: %v", m)
	}
}

func Test_arpCache_Lookup_and_TTL(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "arp")
	if err := os.WriteFile(p, []byte(arpSample), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := time.Now()
	c := &arpCache{path: p, ttl: 10 * time.Second, now: func() time.Time { return fake }}
	if got := c.Lookup("192.168.1.23"); got != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("first lookup: %q", got)
	}
	if got := c.Lookup(""); got != "" {
		t.Fatalf("empty ip must return empty, got %q", got)
	}
	if got := c.Lookup("192.168.9.9"); got != "" {
		t.Fatalf("unknown ip must return empty, got %q", got)
	}
	// 缓存内不改文件也生效? 改文件后 TTL 内应保持旧值, 过期后重读
	updated := `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.23     0x1         0x2         ff:ee:dd:cc:bb:aa     *        br-lan
`
	if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := c.Lookup("192.168.1.23"); got != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("within TTL must use cache, got %q", got)
	}
	fake = fake.Add(11 * time.Second)
	if got := c.Lookup("192.168.1.23"); got != "FF:EE:DD:CC:BB:AA" {
		t.Fatalf("after TTL must reload, got %q", got)
	}
}

func Test_arpCache_missingFile(t *testing.T) {
	c := &arpCache{path: filepath.Join(t.TempDir(), "nonexistent"), ttl: 10 * time.Second, now: time.Now}
	if got := c.Lookup("192.168.1.1"); got != "" {
		t.Fatalf("missing arp file must return empty, got %q", got)
	}
	// 第二次查询不应panic(负缓存)
	if got := c.Lookup("192.168.1.1"); got != "" {
		t.Fatalf("negative cache: %q", got)
	}
}

// 构造一个 A 查询: ID=0x1234, RD=1, QD=1, qname=www.example.com, QTYPE=A, QCLASS=IN
func buildAQuery(qtype uint16) []byte {
	q := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	for _, label := range []string{"www", "example", "com"} {
		q = append(q, byte(len(label)))
		q = append(q, []byte(label)...)
	}
	q = append(q, 0)
	q = append(q, byte(qtype>>8), byte(qtype), 0x00, 0x01)
	return q
}

func Test_redirectResponse_A(t *testing.T) {
	q := buildAQuery(1)
	r := redirectResponse(q)
	if r == nil {
		t.Fatal("nil response")
	}
	if r[0] != 0x12 || r[1] != 0x34 {
		t.Error("transaction ID not preserved")
	}
	if r[2]&0x80 == 0 {
		t.Error("QR bit not set")
	}
	an := int(r[6])<<8 | int(r[7])
	if an != 1 {
		t.Fatalf("ANCOUNT=%d, want 1", an)
	}
	// 最后 4 字节必须是 0.0.0.0
	n := len(r)
	if r[n-4] != 0 || r[n-3] != 0 || r[n-2] != 0 || r[n-1] != 0 {
		t.Errorf("A rdata must be 0.0.0.0, got %v", r[n-4:])
	}
	// rdlength=4
	if r[n-6] != 0 || r[n-5] != 4 {
		t.Errorf("rdlength must be 4")
	}
}

func Test_redirectResponse_AAAA(t *testing.T) {
	r := redirectResponse(buildAQuery(28))
	n := len(r)
	if n < 16 {
		t.Fatal("response too short")
	}
	for _, b := range r[n-16:] {
		if b != 0 {
			t.Fatal("AAAA rdata must be ::")
		}
	}
}

func Test_redirectResponse_otherType_fallsBackToNODATA(t *testing.T) {
	r := redirectResponse(buildAQuery(15)) // MX
	an := int(r[6])<<8 | int(r[7])
	if an != 0 {
		t.Errorf("non-A/AAAA must return empty NOERROR, ANCOUNT=%d", an)
	}
}

func Test_redirectResponse_shortQuery(t *testing.T) {
	if r := redirectResponse([]byte{0x01}); r != nil {
		t.Errorf("short query: %v", r)
	}
}
