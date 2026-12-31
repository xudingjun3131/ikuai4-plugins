package rules_test

import (
	"testing"

	"github.com/GitterBois/runhooks/internal/rules"
)

func enabledIDs(c *rules.Chain) map[string]bool {
	out := map[string]bool{}
	for _, r := range c.List() {
		out[r.ID] = r.Enabled
	}
	return out
}

// 生产链启用后，磁盘上的 enabled 只是兼容输入，不再是独立开关。
func TestActiveRulesDefaultOffAndFollowGroupSelection(t *testing.T) {
	c, err := rules.NewChain(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save([]rules.Rule{
		{ID: "r1", Enabled: true, Type: rules.TypeHostBlock, Match: rules.Match{Host: "a.example"}},
		{ID: "r2", Enabled: true, Type: rules.TypeHostBlock, Match: rules.Match{Host: "b.example"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetActiveRules(nil); err != nil {
		t.Fatal(err)
	}
	for id, on := range enabledIDs(c) {
		if on {
			t.Fatalf("空需求组集合仍启用 %s", id)
		}
	}

	// 模拟旧客户端直接 PUT enabled=true：空集合下仍不能生效。
	list := c.List()
	for i := range list {
		if list[i].ID == "r1" {
			list[i].Enabled = true
		}
	}
	if err := c.Save(list); err != nil {
		t.Fatal(err)
	}
	if enabledIDs(c)["r1"] {
		t.Fatal("直接 PUT enabled=true 绕过了需求组")
	}

	if err := c.SetActiveRules([]string{"r1"}); err != nil {
		t.Fatal(err)
	}
	got := enabledIDs(c)
	if !got["r1"] || got["r2"] || got["builtin-cors"] {
		t.Fatalf("选中状态错误: %+v", got)
	}

	// 取消选择立即停用；订阅重载也不能把未选规则重新激活。
	if err := c.SetActiveRules(nil); err != nil {
		t.Fatal(err)
	}
	if enabledIDs(c)["r1"] {
		t.Fatal("取消选择后 r1 仍启用")
	}
	if err := c.SaveSubRules([]rules.Rule{{ID: "sub-x", Enabled: true, Type: rules.TypeHostBlock}}); err != nil {
		t.Fatal(err)
	}
	if enabledIDs(c)["sub-x"] {
		t.Fatal("订阅更新重新激活了未选规则")
	}
	if err := c.SetActiveRules([]string{"sub-x"}); err != nil {
		t.Fatal(err)
	}
	if !enabledIDs(c)["sub-x"] {
		t.Fatal("启用需求组选中的订阅规则未生效")
	}
}
