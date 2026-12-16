package app

import (
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/rules"
)

func TestGroupsSourcesApplyDrivesRuleActivation(t *testing.T) {
	dir := t.TempDir()
	chain, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.Save([]rules.Rule{
		{ID: "r1", Enabled: true, Type: rules.TypeHostBlock},
		{ID: "r2", Enabled: true, Type: rules.TypeHostBlock},
	}); err != nil {
		t.Fatal(err)
	}
	if err := chain.SetActiveRules(nil); err != nil {
		t.Fatal(err)
	}
	policy, err := capture.NewPolicy(dir, filepath.Join(dir, "devices.json"), chain)
	if err != nil {
		t.Fatal(err)
	}
	sources := &groupsSources{chain: chain, capture: policy}

	if err := sources.Apply(capture.Config{RuleIDs: []string{"r1"}}); err != nil {
		t.Fatal(err)
	}
	assertRuleEnabled(t, chain, "r1", true)
	assertRuleEnabled(t, chain, "r2", false)

	// 组禁用或清空后 Effective.RuleIDs 为空，Apply 必须同时停掉规则。
	if err := sources.Apply(capture.Config{}); err != nil {
		t.Fatal(err)
	}
	assertRuleEnabled(t, chain, "r1", false)
	assertRuleEnabled(t, chain, "r2", false)
}

func assertRuleEnabled(t *testing.T, chain *rules.Chain, id string, want bool) {
	t.Helper()
	for _, r := range chain.List() {
		if r.ID == id {
			if r.Enabled != want {
				t.Fatalf("%s enabled=%v want %v", id, r.Enabled, want)
			}
			return
		}
	}
	t.Fatalf("rule %s not found", id)
}
