"use client";
import { useEffect } from "react";

import { useLocale } from "./locale";

const drafts = new Map<symbol, { zh: boolean; project: boolean }>();
let approvedUntil = 0;
export function canLeaveSettings(projectOnly = false) {
  const active = Array.from(drafts.values()).find((d) => !projectOnly || d.project);
  if (!active) return true;
  return confirm(
    active.zh
      ? "有未保存的修改。确定放弃并离开？取消可继续编辑或保存。"
      : "Discard unsaved changes? Cancel to keep editing or save.",
  );
}

export function allowPageUnload() {
  approvedUntil = Date.now() + 500;
}

function listen() {
  const original = location.href;
  const unload = (e: BeforeUnloadEvent) => {
    if (Date.now() > approvedUntil) e.preventDefault();
  };
  const link = (e: MouseEvent) => {
    if (
      e.defaultPrevented ||
      e.button ||
      e.ctrlKey ||
      e.metaKey ||
      e.altKey ||
      e.shiftKey ||
      !(e.target instanceof Element)
    )
      return;
    const anchor = e.target.closest("a");
    if (anchor && anchor.target !== "_blank" && anchor.href !== location.href) {
      if (canLeaveSettings()) {
        allowPageUnload();
        return;
      }
      e.preventDefault();
      e.stopPropagation();
    }
  };
  const back = (e: PopStateEvent) => {
    if (location.href !== original && !canLeaveSettings()) {
      e.stopImmediatePropagation();
      history.pushState(null, "", original);
    }
  };
  window.addEventListener("beforeunload", unload);
  window.addEventListener("popstate", back, true);
  document.addEventListener("click", link, true);
  return () => {
    window.removeEventListener("beforeunload", unload);
    window.removeEventListener("popstate", back, true);
    document.removeEventListener("click", link, true);
  };
}
let stop: (() => void) | undefined;
// Keep one set of navigation handlers even when several independent forms are dirty.
export function useDraftGuard(changed: boolean, project = false) {
  const { locale } = useLocale();
  useEffect(() => {
    if (!changed) return;
    const id = Symbol();
    drafts.set(id, { zh: locale === "zh", project });
    stop ??= listen();
    return () => {
      drafts.delete(id);
      if (!drafts.size) {
        stop?.();
        stop = undefined;
        approvedUntil = 0;
      }
    };
  }, [changed, locale, project]);
}
