/** Build the in-app URL after the sidebar domain changes. */
export function hrefAfterProjectSwitch(href: string, projectId: string): string | null {
  const url = new URL(href, "http://local.invalid");
  const path = url.pathname.replace(/\/$/, "") || "/";
  const project = encodeURIComponent(projectId);
  if (path === "/tasks" || path === "/research") return `/tasks/?project=${project}`;
  if (url.pathname.startsWith("/chat")) url.searchParams.delete("agent");
  if (url.searchParams.has("project") || url.pathname.startsWith("/settings")) {
    url.searchParams.set("project", projectId);
    return `${url.pathname}${url.search}${url.hash}`;
  }
  return null;
}

export function hrefAfterProjectDeleted(href: string, deletedId: string): string | null {
  const url = new URL(href, "http://local.invalid");
  if (url.searchParams.get("project") !== deletedId) return null;
  if (url.pathname.startsWith("/settings")) return "/settings/?tab=domains";
  url.searchParams.delete("project");
  url.searchParams.delete("id");
  url.searchParams.delete("agent");
  url.searchParams.delete("series");
  url.searchParams.delete("view");
  url.searchParams.delete("from");
  url.searchParams.delete("to");
  return `${url.pathname}${url.search}${url.hash}`;
}
