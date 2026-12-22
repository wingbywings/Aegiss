export const MEMORY_PAGE_SIZES = [10, 20, 40] as const;
export const DEFAULT_MEMORY_PAGE_SIZE = 10;

export type MemoryPageInput = {
  itemCount: number;
  localPage: number;
  pageSize: number;
  batchIndex: number;
  batchLimit: number;
};

export function memoryPageState({ itemCount, localPage, pageSize, batchIndex, batchLimit }: MemoryPageInput) {
  const safeBatchLimit = Math.max(1, batchLimit);
  const effectivePageSize = Math.max(1, Math.min(pageSize, safeBatchLimit));
  const pagesPerBatch = Math.max(1, Math.ceil(safeBatchLimit / effectivePageSize));
  const batchPages = Math.max(1, Math.ceil(itemCount / effectivePageSize));
  const clampedPage = Math.min(Math.max(0, localPage), batchPages - 1);
  const globalPage = batchIndex * pagesPerBatch + clampedPage + 1;
  const batchOffset = batchIndex * safeBatchLimit;
  const globalStart = itemCount === 0 ? 0 : batchOffset + clampedPage * effectivePageSize + 1;
  const globalEnd = itemCount === 0 ? 0 : batchOffset + Math.min(itemCount, (clampedPage + 1) * effectivePageSize);
  const knownTotal = batchOffset + itemCount;
  const knownTotalPages = batchIndex * pagesPerBatch + batchPages;
  const hasMoreServer = itemCount === safeBatchLimit;
  const hasPrev = batchIndex > 0 || clampedPage > 0;
  const hasNext = clampedPage + 1 < batchPages || hasMoreServer;
  const pageNumbers = Array.from({ length: batchPages }, (_, local) => ({
    local,
    global: batchIndex * pagesPerBatch + local + 1,
  }));

  return {
    effectivePageSize,
    pagesPerBatch,
    batchPages,
    clampedPage,
    globalPage,
    globalStart,
    globalEnd,
    knownTotal,
    knownTotalPages,
    hasMoreServer,
    hasPrev,
    hasNext,
    pageNumbers,
  };
}

type MemoryDetailFields = {
  evidence?: string | null;
  scope?: Record<string, string[] | undefined>;
  distinct_names?: string[];
  object_distinct_names?: string[];
  starts_at?: string | null;
  applies?: string | null;
  expires_at?: string | null;
  aliases?: string[];
  object_aliases?: string[];
  sources?: unknown[];
};

const SCOPE_KEYS = ["task_types", "scenarios", "operations", "require_all", "require_any", "exclude"] as const;

export function describeMemoryDetails(item: MemoryDetailFields, summaryMode: boolean) {
  const hasEvidence = !summaryMode && Boolean(item.evidence?.trim());
  let conditionCount = 0;
  for (const key of SCOPE_KEYS) {
    if (item.scope?.[key]?.length) conditionCount++;
  }
  if (item.distinct_names?.length) conditionCount++;
  if (item.object_distinct_names?.length) conditionCount++;
  if (item.starts_at) conditionCount++;
  if (item.applies) conditionCount++;
  if (item.expires_at) conditionCount++;
  const aliasCount = (item.aliases?.length ?? 0) + (item.object_aliases?.length ?? 0);
  const sourceCount = item.sources?.length ?? 0;
  const hasAny = hasEvidence || conditionCount > 0 || aliasCount > 0 || sourceCount > 0;

  return {
    hasEvidence,
    conditionCount,
    aliasCount,
    sourceCount,
    hasAny,
  };
}
