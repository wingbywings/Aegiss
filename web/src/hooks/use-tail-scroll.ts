"use client";

import { type UIEvent, useEffect, useLayoutEffect, useRef } from "react";

export function useTailScroll({
  resetKey,
  firstId,
  lastId,
  hasMore,
  loading,
  onLoadOlder,
}: {
  resetKey: string | number;
  firstId?: number;
  lastId?: number;
  hasMore: boolean;
  loading: boolean;
  onLoadOlder: () => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const anchor = useRef<number | null>(null);
  const loadOlderRef = useRef(onLoadOlder);

  useLayoutEffect(() => {
    loadOlderRef.current = onLoadOlder;
  });

  function requestOlder() {
    const el = ref.current;
    if (!el || !hasMore || loading) return;
    anchor.current = el.scrollHeight - el.scrollTop;
    loadOlderRef.current();
  }

  // biome-ignore lint/correctness/useExhaustiveDependencies: reset scroll tracking when switching session or filter
  useLayoutEffect(() => {
    follow.current = true;
    anchor.current = null;
  }, [resetKey]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: preserve viewport offset after prepending older activities
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || anchor.current === null) return;
    el.scrollTop = el.scrollHeight - anchor.current;
    anchor.current = null;
  }, [firstId]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: stick to tail when new items arrive or view resets
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !follow.current) return;
    el.scrollTop = el.scrollHeight;
  }, [lastId, resetKey]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: auto-fill short containers when older history is available
  useEffect(() => {
    const el = ref.current;
    if (!el || !hasMore || loading) return;
    if (el.scrollHeight <= el.clientHeight + 80) {
      requestOlder();
    }
  }, [firstId, hasMore, loading]);

  function onScroll(e: UIEvent<HTMLDivElement>) {
    const el = e.currentTarget;
    follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 60;
    if (el.scrollTop < 120) {
      requestOlder();
    }
  }

  function stick() {
    follow.current = true;
    const el = ref.current;
    if (el) el.scrollTop = el.scrollHeight;
  }

  return { ref, onScroll, stick };
}
