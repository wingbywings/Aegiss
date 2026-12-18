// A statement belongs to one version of a relationship, not to every
// occurrence of the object. Keep each branch (including its object) intact.
export type GraphRecord = {
  id: number;
  subject_id?: number;
  subject: string;
  kind: string;
  predicate: string;
  object_id?: number;
  object?: string;
  object_kind?: string;
  body: string;
};

export function knowledgeLayout<T extends GraphRecord>(items: T[], compact = false) {
  const rowHeight = compact ? 298 : 166;
  const graphWidth = compact ? 384 : 788;
  const gap = compact ? 148 : 24;
  const subjects = new Map<string, T[]>();
  const entities = new Set<number>();
  for (const item of items) {
    const key = item.subject_id ? String(item.subject_id) : `record-${item.id}`;
    const group = subjects.get(key) ?? [];
    group.push(item);
    subjects.set(key, group);
    if (item.subject_id) entities.add(item.subject_id);
    if (item.object_id) entities.add(item.object_id);
  }
  const branches: { item: T; y: number; hub: string; hubY: number; first: boolean }[] = [];
  let top = 0;
  for (const group of subjects.values()) {
    // Repeat high-degree hubs so the source stays visible and labels don't overlap.
    const size = compact ? 1 : Math.ceil(group.length / Math.ceil(group.length / 5));
    for (let i = 0; i < group.length; i += size) {
      const batch = group.slice(i, i + size);
      const hub = `subject-${batch[0].id}`;
      const hubY = top + ((batch.length - 1) * rowHeight) / 2;
      for (const [index, item] of batch.entries()) {
        branches.push({ item, y: top + index * rowHeight, hub, hubY, first: index === 0 });
      }
      top += batch.length * rowHeight + gap;
    }
  }
  return { branches, rowHeight, graphWidth, entities: entities.size, height: Math.max(0, top - gap) };
}
