package capture

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/GitterBois/runhooks/internal/store"
)

type fakeRules struct{ ids []string }

func (f fakeRules) MatchRules(_, _, _ string) []string { return append([]string(nil), f.ids...) }

type fakeSubs struct{ ids []string }

func (f fakeSubs) MatchFlow(_, _, _, _ string) []string { return append([]string(nil), f.ids...) }

func flow() store.Flow {
	return store.Flow{ClientAddr: "192.168.9.100:52341", DstIP: "1.1.1.1",
		Request: store.Message{Method: "GET", URL: "https://example.com/a"}}
}

func TestPolicyConditionalCaptureAndAttribution(t *testing.T) {
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte(`[{"ip":"192.168.9.100","mac":"aa:bb:cc:dd:ee:ff","name":"手机"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(dir, devicesPath, fakeRules{ids: []string{"r1", "sub-s1-0"}})
	if err != nil {
		t.Fatal(err)
	}
	p.SetSubscriptionMatcher(fakeSubs{ids: []string{"s1"}})
	cfg, err := p.Set(Config{Enabled: true, Devices: []Device{{IP: "192.168.9.100"}}, RuleIDs: []string{"r1"}, SubscriptionIDs: []string{"s1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled {
		t.Fatal("enabled not applied")
	}

	f := flow()
	if !p.Attribut(&f) {
		t.Fatal("matching device+rule+subscription was dropped")
	}
	if f.Attribution.Device.Name != "手机" || f.Attribution.Device.MAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("device=%+v", f.Attribution.Device)
	}
	if !reflect.DeepEqual(f.Attribution.RuleIDs, []string{"r1", "sub-s1-0"}) {
		t.Fatalf("rules=%v", f.Attribution.RuleIDs)
	}
	if !reflect.DeepEqual(f.Attribution.SubscriptionIDs, []string{"s1"}) {
		t.Fatalf("subs=%v", f.Attribution.SubscriptionIDs)
	}

	if _, err := p.Set(Config{Enabled: true, Devices: []Device{{IP: "192.168.9.101"}}}); err != nil {
		t.Fatal(err)
	}
	f = flow()
	if p.Attribut(&f) {
		t.Fatal("wrong device accepted")
	}
	if f.Attribution.Device.Name != "手机" {
		t.Fatal("rejected flow was not attributed before filtering")
	}

	if _, err := p.Set(Config{Enabled: true, RuleIDs: []string{"missing"}}); err != nil {
		t.Fatal(err)
	}
	if p.Attribut(&f) {
		t.Fatal("wrong rule accepted")
	}
	if _, err := p.Set(Config{Enabled: false, RuleIDs: []string{"missing"}}); err != nil {
		t.Fatal(err)
	}
	if !p.Attribut(&f) {
		t.Fatal("disabled policy must not filter")
	}

	// MAC-only selection resolves through the current devices.json mapping.
	if _, err := p.Set(Config{Enabled: true, Devices: []Device{{MAC: "AA:BB:CC:DD:EE:FF"}}}); err != nil {
		t.Fatal(err)
	}
	if !p.Attribut(&f) {
		t.Fatal("known MAC not resolved")
	}

	reloaded, err := NewPolicy(dir, devicesPath, fakeRules{})
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get()
	if !got.Enabled || len(got.Devices) != 1 || got.Devices[0].MAC != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("reload=%+v", got)
	}
}

func TestPolicyRejectsInvalidConfig(t *testing.T) {
	p, err := NewPolicy(t.TempDir(), "", fakeRules{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(Config{Devices: []Device{{IP: "not-ip"}}}); err == nil {
		t.Fatal("invalid IP accepted")
	}
	if _, err := p.Set(Config{Devices: []Device{{}}}); err == nil {
		t.Fatal("empty selector accepted")
	}
	if got := p.KnownDevices(); got == nil {
		t.Fatal("KnownDevices must be [] not nil")
	}
}
