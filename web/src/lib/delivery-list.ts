export type DeliveryItem = {
  goal_id: number;
  goal_summary?: string;
  fact_id: number;
  revision: number;
  name: string;
  sha256: string;
  size_bytes?: number;
  created_at?: string;
};

export type DeliveryGoalRef = {
  id: number;
  summary?: string;
};

export type DeduplicatedDelivery = DeliveryItem & {
  /** Unique goals proved by this exact file content (sorted by id ascending). */
  goals: DeliveryGoalRef[];
  /** 1-based version number among distinct SHA-256 contents of the same filename in a revision. */
  versionIndex?: number;
};

export type DeliveryFileEntry = DeduplicatedDelivery & {
  /** Older distinct SHA-256 versions of the same filename in this revision (newest first). */
  olderVersions: DeduplicatedDelivery[];
};

export type DeliveryRevisionGroup = {
  revision: number;
  isLatest: boolean;
  latestAt?: string;
  items: DeliveryFileEntry[];
};

function parseTimestamp(value?: string): number {
  if (!value) return 0;
  const ts = Date.parse(value);
  return Number.isNaN(ts) ? 0 : ts;
}

function compareNewestFirst(a: DeliveryItem, b: DeliveryItem): number {
  const timeDiff = parseTimestamp(b.created_at) - parseTimestamp(a.created_at);
  if (timeDiff !== 0) return timeDiff;
  if (b.fact_id !== a.fact_id) return b.fact_id - a.fact_id;
  return a.goal_id - b.goal_id;
}

function mergeGoalRefs(items: DeliveryItem[]): DeliveryGoalRef[] {
  const byId = new Map<number, DeliveryGoalRef>();
  for (const item of items) {
    const summary = item.goal_summary?.trim();
    const existing = byId.get(item.goal_id);
    if (!existing) {
      byId.set(item.goal_id, summary ? { id: item.goal_id, summary } : { id: item.goal_id });
    } else if (!existing.summary && summary) {
      existing.summary = summary;
    }
  }
  return Array.from(byId.values()).sort((a, b) => a.id - b.id);
}

export function groupDeliveriesByRevision(
  deliveries: DeliveryItem[] | undefined,
  currentRevision?: number,
): DeliveryRevisionGroup[] {
  if (!deliveries?.length) return [];

  const buckets = new Map<number, DeliveryItem[]>();
  for (const item of deliveries) {
    const rev = item.revision || 1;
    const list = buckets.get(rev);
    if (list) list.push(item);
    else buckets.set(rev, [item]);
  }

  const revisions = Array.from(buckets.keys()).sort((a, b) => b - a);
  const highestRev = revisions[0];

  return revisions.map((revision) => {
    const revItems = buckets.get(revision) ?? [];

    // Level 1: deduplicate by (name, sha256) and merge all referenced goals.
    const byContent = new Map<string, DeliveryItem[]>();
    for (const item of revItems) {
      const contentKey = `${item.name}\0${item.sha256 || `${item.goal_id}:${item.fact_id}`}`;
      const list = byContent.get(contentKey);
      if (list) list.push(item);
      else byContent.set(contentKey, [item]);
    }

    const dedupedByName = new Map<string, DeduplicatedDelivery[]>();
    for (const group of byContent.values()) {
      const sorted = group.slice().sort(compareNewestFirst);
      const primary = sorted[0];
      const merged: DeduplicatedDelivery = {
        ...primary,
        goals: mergeGoalRefs(sorted),
      };
      const byName = dedupedByName.get(primary.name);
      if (byName) byName.push(merged);
      else dedupedByName.set(primary.name, [merged]);
    }

    // Level 2: group distinct SHA-256 versions under the same filename.
    const items: DeliveryFileEntry[] = [];
    for (const versions of dedupedByName.values()) {
      const sortedVersions = versions.slice().sort(compareNewestFirst);
      const total = sortedVersions.length;
      const numbered: DeduplicatedDelivery[] = sortedVersions.map((entry, idx) =>
        total > 1 ? { ...entry, versionIndex: total - idx } : entry,
      );
      items.push({
        ...numbered[0],
        olderVersions: numbered.slice(1),
      });
    }

    items.sort((a, b) => {
      const timeDiff = parseTimestamp(b.created_at) - parseTimestamp(a.created_at);
      if (timeDiff !== 0) return timeDiff;
      return a.name.localeCompare(b.name);
    });

    const latestAt = items.find((item) => Boolean(item.created_at))?.created_at;
    const isLatest = currentRevision
      ? revision === currentRevision || revision === highestRev
      : revision === highestRev;

    return {
      revision,
      isLatest,
      latestAt,
      items,
    };
  });
}

export function formatDeliverySize(bytes?: number): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(bytes < 10 * 1024 ? 1 : 0)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}
