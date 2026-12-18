import { type ComponentProps, useSyncExternalStore } from "react";

import { Textarea } from "@/components/ui/textarea";
import { getLocalStorageValue } from "@/lib/local-storage.client";
import { cn } from "@/lib/utils";

function shortcutChanged(listener: () => void) {
  window.addEventListener("aegiss:shortcut", listener);
  window.addEventListener("storage", listener);
  return () => {
    window.removeEventListener("aegiss:shortcut", listener);
    window.removeEventListener("storage", listener);
  };
}
export function MessageInput({ className, ...props }: ComponentProps<"textarea">) {
  const modified = useSyncExternalStore(
    shortcutChanged,
    () => getLocalStorageValue("aegiss-send-key") === "modified",
    () => false,
  );
  return (
    <Textarea
      title={(modified ? "Ctrl / ⌘ + Enter" : "Enter") + " ↵ · Shift + Enter ↲"}
      {...props}
      rows={1}
      className={cn("min-h-9 min-w-0 flex-1", className)}
      onKeyDown={(e) => {
        if (e.key !== "Enter" || e.nativeEvent.isComposing || e.shiftKey || e.altKey) return;
        if (getLocalStorageValue("aegiss-send-key") === "modified" && !e.ctrlKey && !e.metaKey) return;
        e.preventDefault();
        if (!e.repeat) e.currentTarget.form?.requestSubmit();
      }}
    />
  );
}
