/**
 * kou_UI 的根：把应用已有的三件事接到 KouThemeProvider 上。
 *
 * - 明暗：仍由 lib/theme.ts（本机偏好 dsh-ee:theme）与嵌入模式决定，它们改的是 <html> 的 dark 类；
 *   这里监听这个类，不另存一份，所以用户原来选过的主题继续有效。
 * - 语言：组件自带的文字（翻页、日历、关闭等）跟着 i18next 的当前语言。
 * - 品牌：后台启用企业品牌并设了强调色 / 侧栏色时，作为 kou 的主色与底框色；没设就用 kou 默认。
 *
 * 同一组变量也写到 <html> 上：弹窗、下拉等挂在 body 下，不在 Provider 的 div 里。
 */
import { useLayoutEffect, useMemo, useSyncExternalStore, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { KouThemeProvider, KouToastProvider, useKouTheme } from "@kou-ui/react";
import { en } from "@kou-ui/tokens/locales/en";
import { es } from "@kou-ui/tokens/locales/es";
import { hi } from "@kou-ui/tokens/locales/hi";
import { ptBR } from "@kou-ui/tokens/locales/pt-BR";
import { zhCN } from "@kou-ui/tokens/locales/zh-CN";
import { accentForMode, applyThemeVariables, getOfficialTheme, sidebarForMode, type KouLocale } from "@kou-ui/tokens";
import type { Lang } from "../i18n/langs";
import { useStore } from "../lib/store";

const LOCALES: Record<Lang, KouLocale> = { "zh-CN": zhCN, en, es, pt: ptBR, hi };

function subscribeDark(fn: () => void) {
  const observer = new MutationObserver(fn);
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
  return () => observer.disconnect();
}
const isDark = () => document.documentElement.classList.contains("dark");

/** 当前界面是不是深色（含嵌入页由宿主指定的情况）。 */
export function useDark() {
  return useSyncExternalStore(subscribeDark, isDark, () => false);
}

export function KouRoot({ children }: { children: ReactNode }) {
  const { i18n } = useTranslation();
  const locale = LOCALES[i18n.resolvedLanguage as Lang] ?? en;
  return (
    // storageKey 留空：主题偏好只有一份，存在 dsh-ee:theme
    <KouThemeProvider storageKey="" defaultTheme={isDark() ? "kou-dark" : "kou-light"} locale={locale}>
      <KouToastProvider>{children}</KouToastProvider>
    </KouThemeProvider>
  );
}

const HEX = /^#[0-9a-f]{6}$/i;

/** 放在 StoreProvider 里面：明暗或品牌色变化时更新主题。 */
export function KouThemeSync() {
  const { settings } = useStore();
  const { updateSeeds } = useKouTheme();
  const dark = useDark();
  const colors = settings.brand.enabled ? settings.brand.theme.colors : undefined;
  const accent = colors?.accent?.light ?? "";
  const sidebar = colors?.sidebar?.light ?? "";
  const seeds = useMemo(() => {
    const mode = dark ? "dark" : "light";
    const base = getOfficialTheme(dark ? "kou-dark" : "kou-light").seeds;
    return {
      ...base,
      ...(HEX.test(accent) ? { accent: accentForMode(accent, mode) } : {}),
      ...(HEX.test(sidebar) ? { sidebar: sidebarForMode(sidebar, mode) } : {}),
    };
  }, [dark, accent, sidebar]);
  useLayoutEffect(() => {
    const root = document.documentElement;
    root.dataset.kouTheme = dark ? "kou-dark" : "kou-light";
    applyThemeVariables(root, seeds);
    updateSeeds(seeds);
  }, [dark, seeds, updateSeeds]);
  return null;
}
