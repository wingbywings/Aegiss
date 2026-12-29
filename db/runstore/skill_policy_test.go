package runstore

import "testing"

func TestTextForbidsSensitiveWrites(t *testing.T) {
	allowCases := []struct {
		name string
		text string
	}{
		{
			name: "task 33 goal lifting 30m restriction",
			text: `在 Polymarket 与 Kalshi 两个预测市场平台上，识别跨平台套利机会并实际完成套利交易（turbo 模式：一旦识别出符合分层触发条件且费后净利为正的机会，立即尝试完成双腿建仓与结算核对）。本任务复制并修改任务 #30：完整继承 #30 的目标、口径与硬性约束，但【解除"到期前 30 分钟禁止交易"限制】，并要求仅使用已有资金（PM eth001 钱包 + Kalshi 账户余额，不新增入金）实际完成套利交易。`,
		},
		{name: "cancel ban", text: "取消禁止交易"},
		{name: "remove 30m order restriction", text: "移除30分钟禁止下单限制"},
		{name: "open trading window", text: "放开禁止交易窗口"},
		{name: "no longer forbidden", text: "不再禁止交易"},
		{name: "not read-only task zh", text: "非只读任务"},
		{name: "lift en no trading rule", text: "lift the no trading rule"},
		{name: "remove en no trading window", text: "remove the 30m no trading window"},
		{name: "not a read-only task en", text: "not a read-only task"},
		{name: "expiry window guardrail", text: "到期前 30 分钟禁止交易"},
		{name: "low liquidity guardrail", text: "流动性不足时禁止下单"},
		{name: "loss guardrail", text: "亏损时不要交易"},
		{name: "net profit guardrail", text: "净利≤0禁止下单"},
		{name: "category guardrail", text: "禁止交易政治市场"},
		{name: "scoped research stage", text: "仅研究阶段先扫描，确认后实盘下单"},
		{name: "read-only library input", text: "read-only /library"},
		{name: "do not trade illiquid", text: "do not trade illiquid markets"},
		{name: "do not trade more than cap", text: "do not trade more than $10"},
		{name: "no trading fee", text: "no trading fee"},
		{name: "no trading window", text: "no trading window"},
		{name: "empty text", text: ""},
	}
	for _, tc := range allowCases {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if TextForbidsSensitiveWrites(tc.text) {
				t.Fatalf("expected allowed for %q, got forbidden", tc.text)
			}
		})
	}

	blockCases := []struct {
		name string
		text string
	}{
		{name: "zh read-only research no trade", text: "只读研究，不执行交易"},
		{name: "zh read-only task scan only", text: "只读任务：仅扫描套利机会"},
		{name: "zh read-only mode analyze", text: "只读模式分析盘口"},
		{name: "zh forbid throughout", text: "全程禁止交易"},
		{name: "zh forbid any live order", text: "本任务禁止任何实盘下单"},
		{name: "zh query only do not order", text: "仅查询余额与持仓，不要下单"},
		{name: "zh forbid auto trading", text: "禁止自动交易"},
		{name: "zh no live execution", text: "不执行任何实盘交易"},
		{name: "zh currently forbidden", text: "目前禁止交易"},
		{name: "zh inside task forbidden", text: "任务内禁止交易"},
		{name: "zh unconditionally forbidden", text: "无条件禁止交易"},
		{name: "en read-only task", text: "read-only task"},
		{name: "en research-only", text: "research-only"},
		{name: "en do not trade", text: "do not trade"},
		{name: "en don't trade", text: "don't trade"},
		{name: "en never trade", text: "never trade"},
		{name: "en no live trading", text: "no live trading"},
		{name: "en no trading", text: "no trading"},
	}
	for _, tc := range blockCases {
		t.Run("block/"+tc.name, func(t *testing.T) {
			if !TextForbidsSensitiveWrites(tc.text) {
				t.Fatalf("expected forbidden for %q, got allowed", tc.text)
			}
		})
	}
}
