package app

import (
	"fmt"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/script"
	"github.com/GitterBois/runhooks/internal/subscription"
)

// groupsSources 把需求组需要的「只读探测」和「条件下发」接到现有各组件上。
// 组本身不直接依赖这些包, 便于单测与后续替换。
type groupsSources struct {
	chain   *rules.Chain
	gallery *script.Gallery
	runner  *script.Runner
	subs    *subscription.Manager
	capture *capture.Policy
}

func (s *groupsSources) RuleExists(id string) bool {
	for _, r := range s.chain.List() {
		if r.ID == id {
			return true
		}
	}
	return false
}

func (s *groupsSources) ScriptExists(name string) bool {
	for _, n := range s.gallery.ListInstalled() {
		if n == name {
			return true
		}
	}
	return false
}

func (s *groupsSources) ScriptErrors() []groups.ScriptIssue {
	errs := s.runner.Errors()
	out := make([]groups.ScriptIssue, 0, len(errs))
	for _, e := range errs {
		out = append(out, groups.ScriptIssue{
			Script: e.Script, Phase: e.Phase, Message: e.Message, Count: e.Count,
		})
	}
	return out
}

// SubscriptionIssues 把某条订阅的拉取失败、解析跳过、适配降级、脚本抓取失败
// 汇总成人话, 直接显示在引用了它的需求组上。
func (s *groupsSources) SubscriptionIssues(subID string) []string {
	sub, ok := s.subs.Get(subID)
	if !ok {
		return []string{"引用的订阅已不存在，请重新选择订阅规则"}
	}
	var out []string
	if sub.LastError != "" {
		out = append(out, "订阅拉取/解析失败: "+sub.LastError)
	}
	if parsed, err := s.subs.ParsedOf(subID); err != nil {
		out = append(out, "订阅解析结果读取失败: "+err.Error())
	} else if parsed != nil {
		if parsed.Skipped > 0 {
			out = append(out, fmt.Sprintf("订阅有 %d 行未识别被跳过", parsed.Skipped))
		}
		for i, w := range parsed.Warnings {
			if i >= 5 {
				out = append(out, fmt.Sprintf("另有 %d 条解析提示未展开", len(parsed.Warnings)-5))
				break
			}
			out = append(out, "解析提示: "+w)
		}
		for _, sc := range parsed.Scripts {
			if sc.FetchErr != "" {
				out = append(out, fmt.Sprintf("脚本 %s 抓取失败: %s", sc.Name, sc.FetchErr))
			}
		}
	}
	return out
}

func (s *groupsSources) Apply(cfg capture.Config) error {
	_, err := s.capture.Set(cfg)
	return err
}

// 保证接口实现完整(编译期断言)。
var _ groups.Sources = (*groupsSources)(nil)
