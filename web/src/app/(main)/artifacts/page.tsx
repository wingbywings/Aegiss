"use client";

import { useState } from "react";

import { GitBranch, Library } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { ModuleCard } from "@/components/console/detail-layout";
import { ArtifactLibrary } from "@/components/console/domain-library";
import { MaterialUpload } from "@/components/console/material-upload";
import { WalletActionsBar } from "@/components/console/wallet-panel";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";

import { ArtifactGit } from "./artifact-git";

export default function ArtifactsPage() {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  const [refreshKey, setRefreshKey] = useState(0);
  if (!projectId) return <EmptyDomain />;
  return (
    <div className="space-y-4">
      <h1 className="flex items-center gap-2 font-semibold text-xl">
        <Library className="size-5" />
        {consoleCopy[locale].navArtifacts}
      </h1>
      <Tabs defaultValue="library" key={projectId}>
        <TabsList>
          <TabsTrigger value="library">{locale === "zh" ? "成果库" : "Library"}</TabsTrigger>
          <TabsTrigger value="git">
            <GitBranch className="size-4" />
            {locale === "zh" ? "Git 版本" : "Git versions"}
          </TabsTrigger>
        </TabsList>
        <TabsContent value="library" className="space-y-4">
          <ModuleCard
            tone="sky"
            title={locale === "zh" ? "上传资料或文件" : "Upload materials or files"}
            description={
              locale === "zh"
                ? "人工上传的文件默认为已发布状态，自动对本领域所有任务只读可见（任务内挂载于 /library）。"
                : "Uploaded files are published immediately and readable across all tasks in this domain (/library)."
            }
          >
            <MaterialUpload project={projectId} dir="" refresh={() => setRefreshKey((n) => n + 1)} />
          </ModuleCard>
          <ModuleCard
            tone="violet"
            title={consoleCopy[locale].navArtifacts}
            description={
              locale === "zh"
                ? "统一管理领域资料、钱包与任务发布的成果。这里的所有未撤回文件均对领域内所有任务默认只读可见，钱包类型仅展示公开收款地址，私钥与助记词不回显到界面或模型上下文。"
                : "Manage domain materials, wallets, and task-published artifacts. Active items are readable across domain tasks by default; wallet items expose public addresses only."
            }
          >
            <div className="mb-3">
              <WalletActionsBar project={projectId} onCreated={() => setRefreshKey((n) => n + 1)} />
            </div>
            <ArtifactLibrary project={projectId} fileChanges={refreshKey} />
          </ModuleCard>
        </TabsContent>
        <TabsContent value="git">
          <ArtifactGit project={projectId} onChanged={() => setRefreshKey((n) => n + 1)} />
        </TabsContent>
      </Tabs>
    </div>
  );
}
