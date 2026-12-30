"use client";
import { useState } from "react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

import { usePanel, useText } from "./common";

type Profile = {
  description: string;
  goal: string;
  rules: string;
  revision: number;
};
export function ProfileEditor({ project }: { project: string }) {
  const t = useText();
  const url = "/api/v1/projects/" + project + "/profile";
  const profile = usePanel<Profile>(url);
  const [draft, set] = useState<Profile>();
  const [busy, wait] = useState(false);
  const [message, notice] = useState("");
  const value = draft ?? profile.data;
  useDraftGuard(!!draft, true);
  if (!value) return profile.status;
  async function save() {
    if (!draft) return;
    wait(true);
    try {
      profile.replace(await runtimeMutate<Profile>(url, draft, "PUT"));
      set(undefined);
      notice(t("领域信息已保存", "Domain profile saved"));
    } catch (e) {
      notice(
        e instanceof RuntimeAPIError && e.status === 409
          ? t("其他窗口已更新。请保留草稿后重新载入。", "Profile changed elsewhere. Copy your draft before reloading.")
          : t("保存失败，内容总计不得超过 16 KiB。", "Save failed. Maximum total size is 16 KiB."),
      );
    } finally {
      wait(false);
    }
  }
  const labels = {
    description: t("领域描述", "Description"),
    goal: t("长期目标", "Long-term goal"),
    rules: t("领域规则", "Domain rules"),
  };
  return (
    <>
      <ModuleCard
        tone="sky"
        title={t("领域信息", "Domain profile")}
        description={t(
          "供本领域任务和对话参考。长期目标不会自动执行，规则不会授予操作权限。",
          "Shared with tasks and chats. Goals do not start tasks and rules cannot grant permissions.",
        )}
      >
        {(Object.keys(labels) as (keyof typeof labels)[]).map((k) => (
          <label key={k} className="grid gap-1.5">
            <span>{labels[k]}</span>
            <Textarea
              rows={2}
              disabled={busy}
              value={value[k]}
              onChange={(e) => {
                set({ ...value, [k]: e.target.value });
                notice("");
              }}
            />
          </label>
        ))}
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={busy || !draft} onClick={save}>
            {t("保存领域信息", "Save domain profile")}
          </Button>
          {draft && (
            <Button
              variant="outline"
              size="sm"
              disabled={busy}
              onClick={() => {
                set(undefined);
                profile.refresh();
                notice("");
              }}
            >
              {t("放弃并重新载入", "Discard and reload")}
            </Button>
          )}
          <span role="status">{message}</span>
        </div>
      </ModuleCard>
      <SkillPolicyEditor project={project} key={project} />
    </>
  );
}

type Policy = { revision: number; allowed: string[] | null; catalog?: string[] };
function SkillPolicyEditor({ project }: { project: string }) {
  const t = useText();
  const url = "/api/v1/projects/" + project + "/skill-policy";
  const panel = usePanel<Policy>(url);
  const [draft, set] = useState<Policy>();
  const [busy, wait] = useState(false);
  const [message, notice] = useState("");
  useDraftGuard(!!draft, true);
  const policy = draft ?? panel.data;
  if (!policy) return panel.status;
  const selected = policy.allowed ?? policy.catalog ?? [];
  async function save() {
    if (!draft) return;
    wait(true);
    try {
      panel.replace(
        await runtimeMutate<Policy>(
          url,
          { revision: draft.revision, inherit: draft.allowed === null, allowed: draft.allowed ?? [] },
          "PUT",
        ),
      );
      set(undefined);
      notice(t("已保存", "Saved"));
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.status === 409) {
        panel.refresh();
        set(undefined);
        notice(
          t("策略已在别处更新，已自动刷新，请重新编辑。", "Policy was updated elsewhere. Refreshed — please retry."),
        );
      } else {
        notice(t("保存失败，请重新载入后再试。", "Save failed. Reload and try again."));
      }
    } finally {
      wait(false);
    }
  }
  return (
    <ModuleCard
      tone="sky"
      title={t("领域技能", "Domain skills")}
      description={t(
        "只能缩小已有授权。关闭继承并清空选择可禁用全部技能。",
        "Only narrows existing grants. Turn off inheritance and clear the selection to disable all skills.",
      )}
    >
      <fieldset className="grid gap-2" disabled={busy}>
        <label>
          <input
            type="checkbox"
            checked={policy.allowed === null}
            onChange={(e) => set({ ...policy, allowed: e.target.checked ? null : [...selected] })}
          />{" "}
          {t("继承全局授权", "Inherit global grants")}
        </label>
        {(policy.catalog ?? []).map((name) => (
          <label key={name}>
            <input
              type="checkbox"
              disabled={policy.allowed === null}
              checked={selected.includes(name)}
              onChange={(e) =>
                set({ ...policy, allowed: e.target.checked ? [...selected, name] : selected.filter((n) => n !== name) })
              }
            />{" "}
            {name}
          </label>
        ))}
      </fieldset>
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" disabled={!draft || busy} onClick={save}>
          {t("保存领域技能", "Save domain skills")}
        </Button>
        {draft && (
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => {
              set(undefined);
              panel.refresh();
              notice("");
            }}
          >
            {t("放弃并重新载入", "Discard and reload")}
          </Button>
        )}
        <span role="status">{message}</span>
      </div>
    </ModuleCard>
  );
}
