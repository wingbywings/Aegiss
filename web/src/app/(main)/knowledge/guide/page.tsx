"use client";

import Link from "next/link";

import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  BookmarkCheck,
  ClipboardCheck,
  FolderOpen,
  History,
  MessageCircle,
} from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { categories } from "@/components/console/memory-agent";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { consoleCopy } from "@/lib/console-i18n";
import { recallReasons } from "@/lib/knowledge-copy";
import { useLocale } from "@/lib/locale";

function TaskExamples() {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const examples = [
    {
      id: "visits",
      category: categories.warning,
      label: t("分析客流", "Visits"),
      request: t(
        "这周少了 100 位顾客，是生意变差了吗？",
        "We had 100 fewer visitors this week. Is business slowing down?",
      ),
      history: t(
        "上次漏看了休店日，误以为生意变差。复盘后记下「比较客流，先看营业天数」。",
        "Last time, a closure made business look slower. We saved a reminder to check days open before comparing visits.",
      ),
      action: t(
        "先查营业日历。上周开了 7 天，来了 700 人。这周开了 6 天，来了 600 人。",
        "Check the calendar. Last week the shop had 700 visitors over 7 open days. This week it had 600 over 6 days.",
      ),
      result: t(
        "两周平均每天都来了 100 人。总人数少了，日均客流没变。",
        "Both weeks averaged 100 visitors per open day. Total visits fell, but daily traffic held steady.",
      ),
      takeaway: t(
        "这条失败反例提醒 Agent 先核对营业天数，避免只看总数就下结论。",
        "A past mistake prompts an extra check before the assistant draws a conclusion from the totals.",
      ),
    },
    {
      id: "orders",
      category: categories.convention,
      label: t("统计订单", "Orders"),
      request: t("这周的周报里，订单数该填多少？", "How many orders should we report this week?"),
      history: t(
        "上次对账时，销售和财务的数字对不上。双方确认，以后周报只算已付款的订单。",
        "Sales and Finance reported different totals last time. They agreed to count only paid orders in weekly reports.",
      ),
      action: t(
        "按付款状态核对本周的 100 笔订单，发现 80 笔已付款，20 笔待付款。",
        "Check the payment status of all 100 orders this week. 80 are paid and 20 are pending.",
      ),
      result: t(
        "这周计入 80 笔订单，另外列出 20 笔待付款的订单。",
        "By the team’s count, 80 orders go in this week’s total. List the 20 unpaid orders separately.",
      ),
      takeaway: t(
        "上次对账定下的标准，这次可以接着用，前后的数字也好比较。",
        "Reusing the agreed counting rule makes weekly totals comparable.",
      ),
    },
    {
      id: "report",
      category: categories.preference,
      label: t("写周报", "Reports"),
      request: t("根据本周进展，写一份项目周报。", "Draft a project report from this week’s updates."),
      history: t(
        "上次交周报后，负责人说最关心能否按时上线，希望把延期风险放在开头。",
        "After the last report, the project lead asked to see any risks to the launch date first.",
      ),
      action: t(
        "先核对上线计划和测试结果。首页已改好，但支付测试还没通过。",
        "Check the launch plan and test results. The homepage is ready, but payment tests have yet to pass.",
      ),
      result: t(
        "周报开头写道「周五上线有延期风险，支付测试尚未通过。」",
        "The report opens with “Friday’s launch is at risk because payment tests have yet to pass.”",
      ),
      takeaway: t(
        "上次的反馈能指导这次怎么写，你不用每周重复交代。",
        "Feedback from the last report guides the next one without you having to repeat it.",
      ),
    },
  ];
  return (
    <Tabs defaultValue="visits" className="gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <TabsList aria-label={t("选择任务示例", "Choose a sample task")}>
          {examples.map(({ id, label }) => (
            <TabsTrigger key={id} value={id} className="px-2 sm:px-4">
              {label}
            </TabsTrigger>
          ))}
        </TabsList>
        <span className="text-muted-foreground text-xs">
          {t("示例不会写入当前领域", "Examples won’t be saved to your domain.")}
        </span>
      </div>
      {examples.map(({ id, category, request, history, action, result, takeaway }) => (
        <TabsContent key={id} value={id}>
          <figure className="space-y-4 rounded-xl border bg-muted/40 p-4 sm:p-5">
            <h2 className="flex items-start gap-2 font-semibold text-base">
              <MessageCircle className="mt-0.5 size-5 shrink-0" />
              {t("任务目标", "Task goal")} · {request}
            </h2>
            <div className="grid gap-2 md:grid-cols-[1fr_auto_1fr_auto_1fr]">
              <div className="space-y-2 rounded-xl border border-teal-600/30 bg-teal-50 p-4 dark:bg-teal-950">
                <h3 className="flex items-center gap-2 font-semibold text-teal-900 dark:text-teal-100">
                  <History className="size-4" />
                  {t("领域记忆", "Domain memory")} · {t(...category)}
                </h3>
                <p className="leading-relaxed">{history}</p>
              </div>
              <FlowArrow />
              <div className="space-y-2 rounded-xl border bg-card p-4">
                <h3 className="flex items-center gap-2 font-semibold">
                  <ClipboardCheck className="size-4" />
                  {t("本次核查", "Current checks")}
                </h3>
                <p className="leading-relaxed">{action}</p>
              </div>
              <FlowArrow />
              <div className="space-y-2 rounded-xl border bg-card p-4">
                <h3 className="flex items-center gap-2 font-semibold">
                  <BookmarkCheck className="size-4" />
                  {t("本次结论", "Conclusion")}
                </h3>
                <p className="leading-relaxed">{result}</p>
              </div>
            </div>
            <figcaption className="text-center font-medium leading-relaxed">{takeaway}</figcaption>
          </figure>
        </TabsContent>
      ))}
    </Tabs>
  );
}

function FlowArrow() {
  return (
    <div className="place-self-center text-muted-foreground">
      <ArrowRight className="hidden size-4 md:block" />
      <ArrowDown className="size-4 md:hidden" />
    </div>
  );
}

function GuideList({ rows }: { rows: [string, string][] }) {
  return (
    <dl className="divide-y rounded-xl border px-4">
      {rows.map(([name, description]) => (
        <div key={name} className="grid gap-1 py-3 leading-relaxed sm:grid-cols-[12rem_1fr] sm:gap-4">
          <dt className="font-medium">{name}</dt>
          <dd className="text-foreground/80">{description}</dd>
        </div>
      ))}
    </dl>
  );
}

export default function MemoryGuidePage() {
  const { projectId, projects } = useConsoleContext();
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const back = projectId ? `/knowledge/?project=${projectId}` : "/knowledge/";
  const domain = projects.find(({ id }) => String(id) === projectId)?.name;
  return (
    <article className="mx-auto max-w-4xl space-y-7 pb-8 text-sm">
      <header className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground">
          <Link href={back} className="inline-flex items-center gap-2 hover:text-foreground">
            <ArrowLeft className="size-4" />
            {consoleCopy[locale].navKnowledge}
          </Link>
          {domain && (
            <span className="wrap-anywhere inline-flex min-w-0 items-center gap-2">
              <FolderOpen className="size-4 shrink-0" />
              {t("当前领域", "Current domain")} · {domain}
            </span>
          )}
        </div>
        <h1 className="font-semibold text-2xl tracking-tight sm:text-3xl">
          {t("新任务为什么要召回记忆？", "Why recall memories from past tasks?")}
        </h1>
        <p className="text-base text-foreground/80 leading-relaxed">
          {t(
            "ReAct 任务启动后，Aegiss 可以召回当前领域内历史任务留下的长期记忆。成功经验能帮助 Agent 选择做法，失败反例能提醒它避免重犯，长期约定能让不同任务沿用同一套标准。Agent 仍需结合本次任务的证据核实结论。",
            "When a ReAct task starts, Aegiss can recall memories from past tasks in the current domain. Lessons suggest proven approaches, counterexamples flag past mistakes, and conventions keep tasks consistent. The agent still needs evidence from the current task to verify its conclusions.",
          )}
        </p>
      </header>
      <TaskExamples />
      <section className="space-y-3">
        <h2 className="font-semibold text-lg">{t("记忆召回", "Memory recall")}</h2>
        <p className="text-foreground/80 leading-relaxed">
          {t(
            "「自动召回」根据任务目标和当前上下文匹配领域记忆。执行过程中，Agent 也可以发起「主动查询」。两种方式都只返回当前领域中「有效」的记忆。若设置了「适用关键词」，任务上下文还须包含该关键词。",
            "Usage distinguishes Automatic recall based on the task goal and context from Search initiated by the agent. Both return only active memories in the current domain. If a Required keyword is set, the task context must include it.",
          )}
        </p>
        <h3 className="font-semibold">{t("召回原因", "Recall reason")}</h3>
        <GuideList
          rows={[
            [
              t(...recallReasons.entity),
              t(
                "任务目标或查询中直接出现主体实体或关联实体的名称，例如「营业日历」。",
                "The task goal or query names a subject or related entity, such as “Store calendar”.",
              ),
            ],
            [
              t(...recallReasons.alias),
              t(
                "匹配主体别名或关联实体别名，例如将「开店日历」登记为「营业日历」的别名。",
                "A subject or related entity alias matches, such as “Opening calendar” registered for “Store calendar”.",
              ),
            ],
            [
              t(...recallReasons.text),
              t(
                "通过全文搜索匹配实体、关系或结论中的文字，例如「实际营业天数」。",
                "Full text search matches wording in an entity, relation or statement, such as “days open”.",
              ),
            ],
            [
              t(...recallReasons.character),
              t(
                "用本地向量比较字符和相邻字符组合，例如「门店客流统计」与「门店客流分析」。",
                "Local vectors compare characters and adjacent pairs. “Store visitor count” and “Store visitor trends” share several sequences.",
              ),
            ],
            [
              t(...recallReasons.graph),
              t(
                "沿知识图检索相邻记忆。例如命中「营业日历」后，可关联到同一日历下的休店记录。",
                "Follow a graph link to a neighboring memory. Matching the store calendar can surface closure records linked to that calendar.",
              ),
            ],
            [
              t(...recallReasons.semantic),
              t(
                "混合模式通过主向量服务比较语义。例如「进店人数减少」可能匹配「客流下降」。",
                "Hybrid mode uses Primary embeddings to compare meaning. “Fewer people came in” can match “Foot traffic declined”.",
              ),
            ],
            [
              t(...recallReasons.version),
              t(
                "主动查询时，Agent 可以按记忆版本 ID 读取仍然有效且适用的指定版本。",
                "During a search, the agent can request a specific memory version by ID if it is still active and applicable.",
              ),
            ],
          ]}
        />
        <p className="text-foreground/80 leading-relaxed">
          {t(
            "「基础模式」支持前五种匹配方式，「混合模式」增加语义相似度匹配。打开「使用记录」可核对召回原因、适用范围和原有证据。记录仅表示模型收到参考内容。",
            "Basic mode supports the first five matches. Hybrid mode adds semantic similarity. Version lookup is available during a search. Open Usage to review the recall reason, scope and original evidence. A receipt only confirms delivery to the model.",
          )}
        </p>
      </section>
      <section className="space-y-3">
        <h2 className="font-semibold text-lg">
          {t("任务结束后的记忆提炼与审阅", "Recording and reviewing memories after a task")}
        </h2>
        <GuideList
          rows={[
            [
              t("记录记忆", "New memory"),
              t(
                "在任务的「记忆」页签中，通过「记忆管理助手」生成记忆草稿，或选择「手动填写」，核对后点「确认并保存」。",
                "On the task’s Memory tab, use the Memory agent to draft an entry or select Enter manually. Check the draft and choose Verify and save.",
              ),
            ],
            [
              t("从本任务提炼", "Extract from task"),
              t(
                "助手从任务事实、核验报告和结构化研究中归纳可复用的来源、口径和经验。没有合适内容时可不生成候选。",
                "The memory agent distills reusable sources, methods and lessons from facts, verified reports and research. A task can yield no candidates.",
              ),
            ],
            [
              t("助手批量审阅", "Batch review"),
              t(
                "在已结束任务的「记忆」页签中点「助手批量审阅」，记忆管理助手会逐条为待审候选填写表单（最多 100 条）。核对后勾选并批量保存；存在相似或冲突的条目需逐条编辑核对。",
                "On a finished task’s Memory tab, choose Batch review. The memory agent drafts each pending candidate (up to 100). Check the drafts, select entries and save them together. Entries with similar or conflicting memories need individual review.",
              ),
            ],
            [
              t("任务结束后自动生成待审候选", "Suggest candidates on completion"),
              t(
                "在「记忆设置」中开启。此后任务结束时，Aegiss 自动提炼待审候选。",
                "Enable this in Memory settings to extract candidates automatically when future tasks end.",
              ),
            ],
          ]}
        />
        <p className="leading-relaxed">
          <strong className="mr-2">{t("对齐已有知识", "Align with existing knowledge")}</strong>
          {t(
            "助手会参考本领域的有效记忆，尽量沿用同一实体和关系的写法。可以自定义业务术语。保存时若发现重名、重复或可能冲突，先核对再决定是否保存。",
            "The agent uses relevant domain memories to suggest consistent names and relations. Custom terms are welcome. Check possible duplicates, ambiguous names or conflicts before saving.",
          )}
        </p>
        <p className="leading-relaxed">
          <strong className="mr-2">{t("记忆质量巡检", "Memory quality checks")}</strong>
          {t(
            "在「记忆设置」选择手动、变更后、每日或每周巡检。每次先在本地检查重复、冲突、同名和写法差异。可选的 AI 深度检查还会比较语义并复核结构化冲突。在领域记忆页展开「记忆质量巡检」，核对两条原文后修订、撤回或忽略提醒。AI 建议和忽略操作都不会解除召回限制。",
            "In Memory settings, choose manual, on-change, daily or weekly checks. Local rules flag duplicates, conflicts, shared names and inconsistent wording. Optional AI checks compare meaning and reassess structural conflicts. Open Memory quality checks on the domain page to review, revise, withdraw or dismiss. Suggestions and dismissals leave recall rules unchanged.",
          )}
        </p>
        <p className="leading-relaxed">
          <strong className="mr-2">{t("适用范围", "Scope")}</strong>
          {t(
            "任务类型、业务场景和操作类型影响排序。若一条记忆只适用于海外销售报表，可在「至少出现一项」填写「海外、国外、overseas」，在「出现任一项即排除」填写「国内、domestic」。这些词按任务或对话原文匹配。",
            "Task types, scenarios and operations affect ranking. For overseas sales reports only, enter overseas, 海外, 国外 under Require any and domestic, 国内 under Exclude if any. Conditions match the original task or conversation.",
          )}
        </p>
        <p className="leading-relaxed">
          <strong className="mr-2">{t("审阅候选", "Review")}</strong>
          {t(
            "在「待审阅」中点击「审阅候选」，记忆管理助手会根据候选和证据预填表单。核对原文、来源和适用范围，按需修改后点击「确认并保存」。也可以手动填写或拒绝候选。待审阅和已拒绝的记忆不会被召回。",
            "Under Pending, select Review. The memory agent prefills the form from the candidate and its evidence. Check the original text, source and scope, edit as needed, then select Verify and save. You can also enter details manually or reject the candidate. Pending and rejected memories are excluded from recall.",
          )}
        </p>
        <p className="leading-relaxed">
          <strong className="mr-2">
            {t("修订", "Revise")} · {t("撤回记忆", "Withdraw")}
          </strong>
          {t(
            "修订会生成新版本。撤回后停止召回，保留历史内容和使用记录。",
            "Revise creates a new version. Withdraw stops future recall while retaining earlier content and usage history.",
          )}
        </p>
      </section>
      <section className="space-y-3">
        <h2 className="font-semibold text-lg">{t("记忆类别", "Memory categories")}</h2>
        <p className="text-foreground/80">
          {t(
            "以门店客流分析为例，以下是七种记忆类别。",
            "Here are all seven memory categories, illustrated with store traffic examples.",
          )}
        </p>
        <GuideList
          rows={[
            [t(...categories.fact), t("客流表按天记录进店人数。", "The visitor log records daily entries.")],
            [
              t(...categories.convention),
              t("每周都按实际营业天数计算日均客流。", "Use days open to calculate the weekly average per day."),
            ],
            [
              t(...categories.preference),
              t("店长喜欢先看趋势图，再看明细。", "The manager prefers a trend chart before the details."),
            ],
            [
              t(...categories.decision),
              t(
                "上次例会决定，从本月起分开统计工作日和周末。",
                "The team decided to report weekdays and weekends separately starting this month.",
              ),
            ],
            [
              t(...categories.lesson),
              t(
                "先对照营业日历，再查客流表，能更快找出异常日期。",
                "Checking the opening calendar first helped us spot unusual dates faster.",
              ),
            ],
            [
              t(...categories.warning),
              t(
                "上次忽略了休店日，误以为生意变差。失败反例只作提醒。",
                "Ignoring closures once led us to misread a drop in visits. This type serves only as a caution.",
              ),
            ],
            [
              t(...categories.exception),
              t("只有这周临时提前一天交报告。", "This week only, submit the report a day early."),
            ],
          ]}
        />
      </section>
      <div className="flex flex-wrap gap-3">
        <Button asChild>
          <Link href={back}>
            {t("返回记忆列表", "Back to memories")}
            <ArrowRight />
          </Link>
        </Button>
        {projectId && (
          <Button asChild variant="outline">
            <Link href={`/settings/?tab=memory&project=${projectId}`}>{t("记忆设置", "Memory settings")}</Link>
          </Button>
        )}
      </div>
    </article>
  );
}
