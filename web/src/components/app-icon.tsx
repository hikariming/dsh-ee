import { createElement } from "react";
import { appGlyph } from "../lib/workbench-render";
import { cx } from "./ui";

/** 微应用图标：细边方块里一个线条图标（emoji 会换成对应的线条图标），没写就用标题首字。和 DSH 里同一份图形。 */
export function AppIcon({ icon, title, size = 40, plain, className }: { icon?: string; title: string; size?: number; plain?: boolean; className?: string }) {
  return (
    <span
      aria-hidden
      style={{ width: size, height: size, fontSize: Math.round(size * 0.44) }}
      className={cx("flex shrink-0 items-center justify-center leading-none font-medium text-(--ink-1) [--ee-a:var(--accent)]", !plain && "rounded-md border border-(--rule-strong)", className)}
    >
      {appGlyph(createElement, icon, title, Math.round(size * (plain ? 0.9 : 0.56)))}
    </span>
  );
}
