"use client";

import { createContext, type ReactNode, useContext, useEffect, useState } from "react";

import { getLocalStorageValue, setLocalStorageValue } from "./local-storage.client";

export type Locale = "zh" | "en";
const key = "aegiss.console.locale";
const LocaleContext = createContext({
  locale: "zh" as Locale,
  changeLocale: (_locale: Locale) => {
    /* default no-op */
  },
});

export function LocaleProvider({ children }: { children: ReactNode }) {
  const [locale, setLocale] = useState<Locale>("zh");

  useEffect(() => {
    const saved = getLocalStorageValue(key) ?? getLocalStorageValue("aegiss.workbench.locale");
    if (saved === "en" || saved === "zh") {
      setLocale(saved);
      setLocalStorageValue(key, saved);
    }
  }, []);

  useEffect(() => {
    document.documentElement.lang = locale === "en" ? "en" : "zh-CN";
  }, [locale]);

  function changeLocale(value: Locale) {
    setLocale(value);
    setLocalStorageValue(key, value);
  }

  return <LocaleContext.Provider value={{ locale, changeLocale }}>{children}</LocaleContext.Provider>;
}

export function useLocale() {
  return useContext(LocaleContext);
}

const labels = {
  "common.close": ["关闭", "Close"],
  "common.loading": ["加载中…", "Loading…"],
  "common.previous": ["上一页", "Previous page"],
  "common.next": ["下一页", "Next page"],
  "layout.sidebar": ["侧栏", "Sidebar"],
  "ui.previousSlide": ["上一张", "Previous slide"],
  "ui.nextSlide": ["下一张", "Next slide"],
  "ui.mobileSidebar": ["移动端侧栏", "Mobile sidebar"],
  "ui.toggleSidebar": ["切换侧栏", "Toggle sidebar"],
  "ui.morePages": ["更多页面", "More pages"],
  "ui.commandTitle": ["搜索页面与功能", "Search pages and features"],
  "ui.commandDescription": ["输入关键词搜索可用页面与功能。", "Type a keyword to search pages and features."],
  "ui.sortDescending": ["按{{label}}倒序排序", "Sort {{label}} in descending order"],
  "ui.sortActive": [
    "{{label}}当前{{direction}}，点击切换排序方向",
    "{{label}} is sorted {{direction}}. Click to reverse the order.",
  ],
  "ui.ascending": ["正序", "ascending"],
  "ui.descending": ["倒序", "descending"],
};

export function useTranslation() {
  const { locale } = useLocale();
  return {
    t: (key: keyof typeof labels, values: Record<string, string> = {}) =>
      labels[key][locale === "en" ? 1 : 0].replace(/\{\{(\w+)\}\}/g, (token, name: string) => values[name] ?? token),
  };
}
