package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/GitterBois/runhooks/internal/protocol"
)

type camoCall struct {
	name string
	args []string
}

type fakeCamoRunner struct {
	mu      sync.Mutex
	calls   []camoCall
	handler func(name string, args []string) (string, error)
}

func (f *fakeCamoRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, camoCall{name: name, args: append([]string{}, args...)})
	f.mu.Unlock()
	return f.handler(name, args)
}

func (f *fakeCamoRunner) count(name string, args ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.name != name {
			continue
		}
		if len(args) == 0 {
			n++
			continue
		}
		if len(c.args) >= len(args) {
			ok := true
			for i := range args {
				if c.args[i] != args[i] {
					ok = false
				}
			}
			if ok {
				n++
			}
		}
	}
	return n
}

func writeRouteFile(t *testing.T, iface string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "route")
	// Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT
	content := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		iface + "\t00000000\t0101A8C0\t0003\t0\t0\t10\t00000000\t0\t0\t0\n" +
		"lan1\t0001A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const fakehttpShowJSON = `{
  "status":1,"autostart":1,"pid":123,"host":"www.baidu.com","iface":"",
  "ipv4":"1","ipv6":"0","inbound":"1","outbound":"1","use_iptables":"0",
  "nftver":"nftables v1.0.6","rules":"table ip fakehttp {\n  chain fh_rules {\n    tcp flags & (syn | fin | rst) == syn queue num 512 bypass\n  }\n}",
  "log":"",
  "presets":[
    {"id":"cn_common","name":"国内通用（推荐）","desc":"家宽/国内线路","host":"www.baidu.com","ipv4":"1","ipv6":"0","inbound":"1","outbound":"1","use_iptables":"0"},
    {"id":"cn_ipv6","name":"国内 IPv4+IPv6","desc":"双栈","host":"www.baidu.com","ipv4":"1","ipv6":"1","inbound":"1","outbound":"1","use_iptables":"0"}
  ]
}`

func newFakesipTestServer(t *testing.T, initial fakesipConfig) (*httptest.Server, func() fakesipConfig) {
	t.Helper()
	var mu sync.Mutex
	cfg := initial
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/config" && r.Method == http.MethodGet:
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(w).Encode(cfg)
		case r.URL.Path == "/api/config" && r.Method == http.MethodPut:
			var in fakesipConfig
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			mu.Lock()
			cfg = in
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	get := func() fakesipConfig {
		mu.Lock()
		defer mu.Unlock()
		return cfg
	}
	return srv, get
}

func TestEgressCamoApplyFullAndStatus(t *testing.T) {
	route := writeRouteFile(t, "eth2")
	fsSrv, fsCfg := newFakesipTestServer(t, defaultFakesipConfig())
	runner := &fakeCamoRunner{handler: func(name string, args []string) (string, error) {
		switch {
		case name == fakehttpFnDefault && len(args) == 1 && args[0] == "show":
			return fakehttpShowJSON, nil
		case name == fakesipFnDefault && len(args) == 1 && args[0] == "show":
			return `{"status":1,"autostart":0,"apiPort":19092,"version":"fakesip 1.0.7.8","pid":432,"detail":{"running":true,"enabled":false,"injected":0},"startup_log":""}`, nil
		case name == fakesipFnDefault && len(args) == 1 && args[0] == "start":
			return "", nil
		default:
			return "", nil
		}
	}}
	svc := &CamoService{Runner: runner, RouteFile: route, APIBase: func(int) string { return fsSrv.URL }, HTTP: fsSrv.Client()}
	mux := NewMux(Deps{Version: "test", Camo: svc})

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/egress-camo", nil))
	if rr.Code != 200 {
		t.Fatalf("status=%d %s", rr.Code, rr.Body.String())
	}
	var st camoStatus
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.WANInterface != "eth2" || len(st.Presets) != 2 || st.Fakehttp["status"].(float64) != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}

	body := `{"mode":"full","preset":"cn_common","quic_split":true,"autostart":true}`
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/egress-camo/apply", strings.NewReader(body)))
	if rr.Code != 200 {
		t.Fatalf("apply=%d %s", rr.Code, rr.Body.String())
	}
	var resp camoApplyResp
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("apply resp: %v %+v", err, resp)
	}
	if runner.count(fakehttpFnDefault, "apply_preset", "preset=cn_common", "launch=1") != 1 {
		t.Fatalf("fakehttp apply_preset not called: %+v", runner.calls)
	}
	if runner.count(fakehttpFnDefault, "set_auto_start", "enabled=1") != 1 {
		t.Fatalf("fakehttp autostart not called")
	}
	if runner.count(fakesipFnDefault, "start") == 0 || runner.count(fakesipFnDefault, "set_auto_start", "enabled=1") != 1 {
		t.Fatalf("fakesip start/autostart not called: %+v", runner.calls)
	}
	cfg := fsCfg()
	if !cfg.Enabled || len(cfg.Interfaces) != 1 || cfg.Interfaces[0] != "eth2" {
		t.Fatalf("fakesip cfg iface/enabled: %+v", cfg)
	}
	if cfg.Direction != "both" || !cfg.IPv4 || cfg.IPv6 {
		t.Fatalf("fakesip cfg direction/family: %+v", cfg)
	}
	if len(cfg.ExcludePorts) != 1 || cfg.ExcludePorts[0] != 443 {
		t.Fatalf("fakesip exclude_ports want [443], got %v", cfg.ExcludePorts)
	}
	if len(resp.Warnings) == 0 {
		t.Fatalf("expected dataplane warning when no protocol manager")
	}
}

func TestEgressCamoApplyValidationAndOff(t *testing.T) {
	route := writeRouteFile(t, "eth2")
	runner := &fakeCamoRunner{handler: func(name string, args []string) (string, error) {
		if len(args) == 1 && args[0] == "show" {
			if name == fakehttpFnDefault {
				return fakehttpShowJSON, nil
			}
			return `{"status":0,"autostart":0,"apiPort":19092,"version":"fakesip 1.0.7.8","pid":0,"detail":{"running":false,"enabled":false},"startup_log":""}`, nil
		}
		return "", nil
	}}
	svc := &CamoService{Runner: runner, RouteFile: route}
	mux := NewMux(Deps{Version: "test", Camo: svc})

	for _, bad := range []string{
		`{"mode":"weird","preset":"cn_common"}`,
		`{"mode":"full","preset":"../bad"}`,
		`{"mode":"full","preset":"cn_common","exclude_ports":[70000]}`,
		`{"mode":"full","preset":"unknown_id"}`,
		`not-json`,
	} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/egress-camo/apply", strings.NewReader(bad)))
		if rr.Code != 400 {
			t.Fatalf("want 400 for %s, got %d %s", bad, rr.Code, rr.Body.String())
		}
	}

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/egress-camo/apply", strings.NewReader(`{"mode":"off","preset":"cn_common"}`)))
	if rr.Code != 200 {
		t.Fatalf("off=%d %s", rr.Code, rr.Body.String())
	}
	if runner.count(fakehttpFnDefault, "stop") != 1 || runner.count(fakesipFnDefault, "stop") != 1 {
		t.Fatalf("off must stop both: %+v", runner.calls)
	}
	if runner.count(fakehttpFnDefault, "apply_preset", "preset=cn_common", "launch=1") != 0 {
		t.Fatalf("off must not start fakehttp")
	}
}

func TestEgressCamoVerify(t *testing.T) {
	route := writeRouteFile(t, "eth2")
	cfg := defaultFakesipConfig()
	cfg.Enabled = true
	cfg.Interfaces = []string{"eth2"}
	cfg.ExcludePorts = []int{443}
	fsSrv, _ := newFakesipTestServer(t, cfg)
	runner := &fakeCamoRunner{handler: func(name string, args []string) (string, error) {
		if name == fakehttpFnDefault && len(args) == 1 && args[0] == "show" {
			return fakehttpShowJSON, nil
		}
		if name == fakesipFnDefault && len(args) == 1 && args[0] == "show" {
			return `{"status":1,"autostart":1,"apiPort":19092,"version":"fakesip 1.0.7.8","pid":432,"detail":{"running":true,"enabled":true,"injected":7,"packets_seen":20,"udp_packets":12},"startup_log":""}`, nil
		}
		return "", nil
	}}
	svc := &CamoService{Runner: runner, RouteFile: route, APIBase: func(int) string { return fsSrv.URL }, HTTP: fsSrv.Client()}
	mux := NewMux(Deps{Version: "test", Camo: svc})

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/egress-camo/verify", nil))
	if rr.Code != 200 {
		t.Fatalf("verify=%d %s", rr.Code, rr.Body.String())
	}
	var vr camoVerifyResp
	if err := json.Unmarshal(rr.Body.Bytes(), &vr); err != nil {
		t.Fatalf("decode verify: %v", err)
	}
	if !vr.OK {
		t.Fatalf("expected verify ok, checks=%+v", vr.Checks)
	}
	seen := map[string]bool{}
	for _, c := range vr.Checks {
		seen[c.ID] = c.OK
	}
	for _, id := range []string{"wan_iface", "fakehttp_running", "fakehttp_nft_rules", "fakesip_running", "fakesip_enabled", "fakesip_injected", "fakesip_quic_split"} {
		if !seen[id] {
			t.Fatalf("check %s should pass: %+v", id, vr.Checks)
		}
	}
}

func TestEgressCamoVerifyDetectsNoInjection(t *testing.T) {
	route := writeRouteFile(t, "eth2")
	cfg := defaultFakesipConfig()
	cfg.Enabled = true
	cfg.Interfaces = []string{"eth2"}
	fsSrv, _ := newFakesipTestServer(t, cfg)
	runner := &fakeCamoRunner{handler: func(name string, args []string) (string, error) {
		if name == fakehttpFnDefault && len(args) == 1 && args[0] == "show" {
			return fakehttpShowJSON, nil
		}
		if name == fakesipFnDefault && len(args) == 1 && args[0] == "show" {
			return `{"status":1,"autostart":1,"apiPort":19092,"version":"fakesip 1.0.7.8","pid":432,"detail":{"running":true,"enabled":true,"injected":0,"packets_seen":0,"udp_packets":0},"startup_log":""}`, nil
		}
		return "", nil
	}}
	svc := &CamoService{Runner: runner, RouteFile: route, APIBase: func(int) string { return fsSrv.URL }, HTTP: fsSrv.Client()}
	vr := svc.verify(context.Background(), nil)
	if vr.OK {
		t.Fatalf("verify should fail when fakesip injected=0")
	}
	failed := []string{}
	for _, c := range vr.Checks {
		if c.Level == "required" && !c.OK {
			failed = append(failed, c.ID)
		}
	}
	if len(failed) != 1 || failed[0] != "fakesip_injected" {
		t.Fatalf("failed checks want [fakesip_injected], got %v", failed)
	}
}

func TestQuicPolicyFlags(t *testing.T) {
	e, b := quicPolicyFlags(protocol.QUICPolicy{Enabled: true, Block: true})
	if !e || !b {
		t.Fatalf("struct flags=%v,%v", e, b)
	}
	e, b = quicPolicyFlags(map[string]any{"enabled": true, "block": false})
	if !e || b {
		t.Fatalf("map flags=%v,%v", e, b)
	}
	e, b = quicPolicyFlags(nil)
	if e || b {
		t.Fatalf("nil flags=%v,%v", e, b)
	}
}
