package reportfield

import "testing"

const body = `# 九号公司（689009）投资决策建议

## 一、投资摘要

- **评级**：增持（维持）
- 3个月目标价：43.58 元
- 现价期望收益率：+22.0%
- 止损价: 31.2
- 催化剂：两轮车新品发布，海外渠道扩张；四季度旺季
- 投资期截止：2027-06-30

### 风险

- 评级下调风险：中性

## 二、估值

- 评级：减持
- 期望收益率：-5%

## 三、补充
- 目标价（3个月）：45
`

func rule(section, contains string) *Rule {
	return &Rule{Kind: RuleLabel, Section: section, Contains: contains}
}

func TestLabelRuleReadsTheValueAfterItsLabel(t *testing.T) {
	enum := []EnumValue{{"增持", ToneUp}, {"中性", ToneNeutral}, {"减持", ToneDown}}
	for _, c := range []struct {
		name  string
		f     Field
		value string
		at    string
	}{
		// Markup and the bracketed note are dropped; the first line under the section wins.
		{"enum", Field{Type: "enum", EnumValues: enum, Rule: rule("投资摘要", "评级")}, "增持", "一、投资摘要:5"},
		// The 3 inside the label is not the value.
		{"price", Field{Type: "price", Rule: rule("投资摘要", "目标价")}, "43.58", "一、投资摘要:6"},
		{"ratio", Field{Type: "ratio", Rule: rule("投资摘要", "期望收益率")}, "0.22", "一、投资摘要:7"},
		{"ascii colon", Field{Type: "price", Rule: rule("投资摘要", "止损价")}, "31.2", "一、投资摘要:8"},
		{"text", Field{Type: "text", Rule: rule("投资摘要", "催化剂")}, "两轮车新品发布，海外渠道扩张；四季度旺季", "一、投资摘要:9"},
		{"date", Field{Type: "date", Rule: rule("投资摘要", "投资期截止")}, "2027-06-30", "一、投资摘要:10"},
		// A later section is reached by naming it.
		{"other section", Field{Type: "ratio", Rule: rule("估值", "期望收益率")}, "-0.05", "二、估值:19"},
		// The rule names part of a longer label: the bracketed 3 is not the value.
		{"longer label", Field{Type: "price", Rule: rule("补充", "目标价")}, "45", "三、补充:22"},
		// No section reads the whole body, top down.
		{"whole body", Field{Type: "enum", EnumValues: enum, Rule: rule("", "评级")}, "增持", "一、投资摘要:5"},
	} {
		hit := Extract(c.f, body)
		if !hit.OK || hit.Value != c.value || hit.At != c.at {
			t.Errorf("%s: %+v, want %q at %s", c.name, hit, c.value, c.at)
		}
	}
}

func TestLabelRuleSaysWhyItMissed(t *testing.T) {
	enum := []EnumValue{{"增持", ToneUp}}
	for _, c := range []struct {
		name string
		f    Field
		miss string
	}{
		{"no such section", Field{Type: "price", Rule: rule("盈利预测", "目标价")}, MissNoSection},
		{"no such line", Field{Type: "price", Rule: rule("投资摘要", "市盈率")}, MissNoLine},
		{"no number on the line", Field{Type: "price", Rule: rule("投资摘要", "评级")}, MissNoValue},
		// A percent where a price is asked for is not silently read as a price.
		{"percent for a price", Field{Type: "price", Rule: rule("投资摘要", "期望收益率")}, MissInvalidValue},
		// The section ends at the next heading of its level: the valuation's rating is not read.
		{"enum value not allowed", Field{Type: "enum", EnumValues: enum, Rule: rule("估值", "评级")}, MissInvalidValue},
	} {
		hit := Extract(c.f, body)
		if hit.OK || hit.Miss != c.miss {
			t.Errorf("%s: %+v, want miss %s", c.name, hit, c.miss)
		}
	}
	// A deeper heading stays inside the section; a heading at its level closes it.
	hit := Extract(Field{Type: "enum", EnumValues: []EnumValue{{"中性", ToneNeutral}}, Rule: rule("风险", "评级下调")}, body)
	if !hit.OK || hit.Value != "中性" {
		t.Fatalf("subsection: %+v", hit)
	}
}

func TestRegexRuleTakesItsCaptureGroup(t *testing.T) {
	f := Field{Type: "price", Rule: &Rule{Kind: RuleRegex, Pattern: `目标价[:：]\s*([\d.]+)`}}
	hit := Extract(f, body)
	if !hit.OK || hit.Value != "43.58" || hit.At != "一、投资摘要:6" || hit.Line != "- 3个月目标价：43.58 元" {
		t.Fatalf("regex: %+v", hit)
	}
	f.Rule.Pattern = `止损价:\s*(\S*)元`
	if hit := Extract(f, body); hit.OK || hit.Miss != MissNoLine {
		t.Fatalf("no match: %+v", hit)
	}
	f.Rule.Pattern = `评级[:：](\S+)`
	if hit := Extract(f, body); hit.OK || hit.Miss != MissInvalidValue {
		t.Fatalf("capture is not a price: %+v", hit)
	}
}
