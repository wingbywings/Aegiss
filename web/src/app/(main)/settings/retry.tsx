"use client";

import { ModuleCard, ModuleRow, type ModuleTone } from "@/components/console/detail-layout";
import type { LLMRetryPolicy } from "@/lib/runtime-api";

import { usePanel, useText } from "./common";

type Row = [name: string, value: string, description: string];

function PolicyGroup({ title, tone, rows }: { title: string; tone: ModuleTone; rows: Row[] }) {
  return (
    <ModuleCard tone={tone} title={title}>
      <dl className="grid gap-2">
        {rows.map(([name, value, description]) => (
          <ModuleRow key={name} className="space-y-1">
            <dt className="font-medium text-muted-foreground text-xs tracking-wide">{name}</dt>
            <dd className="space-y-1">
              <p className="font-medium tabular-nums">{value}</p>
              <p className="text-muted-foreground leading-relaxed">{description}</p>
            </dd>
          </ModuleRow>
        ))}
      </dl>
    </ModuleCard>
  );
}

export function ModelPolicy() {
  const t = useText();
  const { data, status } = usePanel<LLMRetryPolicy>("/api/v1/llm/retry-policy");
  if (!data) return status;
  const { connect, empty, intent, breaker } = data;
  const sequence = (ms: number[], unit: number) => ms.map((n) => n / unit).join(t("、", ", "));
  const retry = (rule: LLMRetryPolicy["connect"]) => {
    const waits = sequence(rule.delays_ms, 1000);
    return t(`最多重试 ${rule.attempts} 次，依次等待 ${waits} 秒`, `Up to ${rule.attempts} retries after ${waits} s`);
  };
  const cooldowns = sequence(breaker.cooldowns_ms, 60000);
  const test = data.test_timeout_ms / 1000;
  const timeout = data.planning_timeout_ms / 1000;
  const heartbeat = data.heartbeat_ms / 60000;
  return (
    <div className="space-y-4" data-testid="model-policy">
      {status}
      <p className="text-muted-foreground text-sm">
        {t(
          "以下策略由系统统一执行。重试次数不含首次请求。",
          "These policies are fixed. Retry counts exclude the initial request.",
        )}
      </p>
      <PolicyGroup
        tone="indigo"
        title={t("重试与熔断", "Retries & circuit breaker")}
        rows={[
          [
            t("连接失败", "Connection failure"),
            retry(connect),
            t(
              "建立连接时遇到网络故障、限流或服务暂时不可用，先重试同一模型。",
              "Retry the same model on network errors, rate limits or temporary outages while establishing the request.",
            ),
          ],
          [
            t("空响应", "Empty response"),
            retry(empty),
            t(
              "模型正常结束却没有返回内容时，支持此策略的接口会重新请求。仅返回思考内容时，系统也会提示模型继续。",
              "Supported providers retry an empty completion. For thinking-only turns, the system prompts the model to continue.",
            ),
          ],
          [
            t("意图重试", "Intent retry"),
            t(
              `最多重试 ${intent.attempts} 次，每次等待 ${intent.interval_ms / 1000} 秒`,
              `Up to ${intent.attempts} retries, ${intent.interval_ms / 1000} s apart`,
            ),
            t(
              "尝试可用的备用模型后，若仍遇到临时故障或超时，再次尝试当前决策或任务。",
              "Retry the current decision or task if a temporary error or timeout persists after trying available fallback models.",
            ),
          ],
          [
            t("熔断保护", "Circuit breaker"),
            t(
              `连续失败 ${breaker.attempts} 次，依次冷却 ${cooldowns} 分钟`,
              `${breaker.attempts} consecutive failures · cooldowns of ${cooldowns} min`,
            ),
            t(
              "冷却期间优先使用其他模型。密钥无效、余额不足等错误会立即触发熔断。成功调用后重置计数。",
              "Prefer other models during cooldown. Invalid keys and insufficient credit trip immediately. A successful call resets the counters.",
            ),
          ],
        ]}
      />
      <PolicyGroup
        tone="teal"
        title={t("规划请求", "Planning requests")}
        rows={[
          [
            t("模型连接测试时限", "Connection test timeout"),
            t(`${test} 秒`, `${test} s`),
            t(
              "实例模型和模型池的单次连接测试共用此时限。",
              "Applies to each connection test for instance and pool models.",
            ),
          ],
          [
            t("规划请求时限", "Planning request timeout"),
            t(`非流式 ${timeout} 秒 · 流式不限总时长`, `Non-streaming ${timeout} s · No fixed streaming cap`),
            t(
              "单次非流式规划请求超时后可回退或重试。流式请求仍受连接超时和任务截止时间约束。",
              "A timed-out non-streaming request can fall back or retry. Connection timeouts and task deadlines still apply to streams.",
            ),
          ],
          [
            t("Planner 无事件巡检间隔", "Planner idle interval"),
            t(`${heartbeat} 分钟`, `${heartbeat} min`),
            t(
              "从上一轮规划结束开始计时。没有新事件时，Planner 到点检查进度。Worker 回报等事件会提前唤醒它。",
              "After a planning round ends, the planner checks progress when this interval expires. Events such as worker reports wake it earlier.",
            ),
          ],
        ]}
      />
    </div>
  );
}
