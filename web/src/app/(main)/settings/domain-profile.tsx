"use client";
import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

import { card, usePanel, useText } from "./common";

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
    <section className={card}>
      <h2 className="font-semibold">{t("领域信息", "Domain profile")}</h2>
      <p className="text-xs text-muted-foreground">
        {t(
          "供本领域任务和对话参考。长期目标不会自动执行，规则不会授予操作权限。",
          "Shared with tasks and chats. Goals do not start tasks and rules cannot grant permissions.",
        )}
      </p>
      {(Object.keys(labels) as (keyof typeof labels)[]).map((k) => (
        <label key={k} className="block space-y-1">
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
    </section>
  );
}
