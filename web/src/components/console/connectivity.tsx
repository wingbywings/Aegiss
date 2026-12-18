"use client";

import { useEffect, useState } from "react";

import type { Locale } from "@/lib/locale";

const text = {
  zh: "当前离线。恢复连接后可继续补充指令和读取成果。",
  en: "Offline. Reconnect to add instructions, and read results.",
};

export function Connectivity({ locale }: { locale: Locale }) {
  const [offline, setOffline] = useState(false);
  useEffect(() => {
    const sync = () => setOffline(!navigator.onLine);
    const conceal = () => document.documentElement.classList.add("aegiss-private-suspended");
    const revalidate = (event: PageTransitionEvent) => {
      if (event.persisted) window.location.reload();
      else document.documentElement.classList.remove("aegiss-private-suspended");
    };
    sync();
    window.addEventListener("online", sync);
    window.addEventListener("offline", sync);
    window.addEventListener("pagehide", conceal);
    window.addEventListener("pageshow", revalidate);
    if (window.isSecureContext && "serviceWorker" in navigator) {
      void navigator.serviceWorker.register("/aegiss-sw.js", { scope: "/" }).catch(() => undefined);
    }
    return () => {
      window.removeEventListener("online", sync);
      window.removeEventListener("offline", sync);
      window.removeEventListener("pagehide", conceal);
      window.removeEventListener("pageshow", revalidate);
    };
  }, []);
  return offline ? (
    <p role="status" className="my-3 rounded-md border bg-muted px-3 py-2 text-sm">
      {text[locale]}
    </p>
  ) : null;
}
