export const DETAIL_LIST_PAGE_SIZE = 8;

export function paginateItems<T>(items: T[], page: number, size = DETAIL_LIST_PAGE_SIZE) {
  const pages = Math.max(1, Math.ceil(items.length / size) || 1);
  const current = Math.min(Math.max(0, page), pages - 1);
  return {
    page: current,
    pages,
    size,
    total: items.length,
    items: items.slice(current * size, current * size + size),
  };
}
