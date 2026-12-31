import { useCallback, useEffect, useState } from "react";
import { NavLink, Outlet, Link, useLocation, useNavigate } from "react-router";
import { Bot, ChevronRight, ExternalLink, LogOut, Menu as MenuGlyph, Rocket, Search } from "lucide-react";
import { KouAvatar, KouDrawer, KouKbd } from "@kou-ui/react";
import { WhaleMark } from "./whale-mark";
import { useStore } from "../lib/store";
import { useAuth } from "../lib/auth";
import { useMenuTitle, useMenus } from "../lib/menus";
import { LangSwitch } from "./lang-switch";
import { ThemeToggle } from "./theme-toggle";
import { useLabels } from "../lib/labels";
import { MenuIcon } from "../lib/icons";
import { api, type Menu } from "../lib/api";
import { useApi } from "../lib/use-api";
import { cx, Notice } from "./ui";
import { useTranslation } from "react-i18next";
import { Tip } from "@/components/tip";
import { CommandPalette, useHashFocus, useSearchShortcut } from "./command-palette";
import { entryOf, rememberSpace, rememberedSpace, spaceOfPath, splitSpaces, type NavSpace } from "../lib/nav-space";
import { DemoBar } from "./demo-site";
import { useChatBots } from "../lib/bot-chat";
import { appScroller } from "../lib/scroll";


/** 个别页面在侧边栏上的附加状态（计数、已关闭、按设置隐藏），按 page_key 挂接。 */
function useNavExtras() {
  const { pendingCount: pending, settings } = useStore();
  return (pageKey: string): { count?: number; off?: boolean; hidden?: boolean } => {
    switch (pageKey) {
      case "admin-review":
        return { count: pending };
      case "admin-distribution":
        return { off: !settings.distribution.enabled };
      case "dsh-download":
        return { hidden: !settings.distribution.enabled };
      default:
        return {};
    }
  };
}

/** 侧栏里的一项：kou 的导航行。当前页由 NavLink 自带的 aria-current="page" 标出（左侧一道细线）。 */
const navItemCls = "kou-nav-item flex w-full items-center gap-2.5 px-2.5";

function NavEntry({ m, onNavigate }: { m: Menu; onNavigate: () => void }) {
  const extras = useNavExtras()(m.page_key);
  const { t } = useTranslation();
  const title = useMenuTitle()(m);
  if (extras.hidden) return null;
  if (m.kind === "link") {
    return (
      <a href={m.path} target="_blank" rel="noreferrer" onClick={onNavigate} className={navItemCls}>
        <MenuIcon name={m.icon || "ExternalLink"} className="shrink-0" />
        <span className="truncate">{title}</span>
        <ExternalLink size={12} className="ml-auto shrink-0 opacity-60" />
      </a>
    );
  }
  return (
    <NavLink
      to={m.path}
      end
      onClick={onNavigate}
      className={navItemCls}
    >
      <MenuIcon name={m.icon} className="shrink-0" />
      <span className="truncate">{title}</span>
      {extras.off && (
        <span className="shrink-0 rounded-sm px-1 text-[11px] leading-4 font-normal" style={{ border: "1px solid var(--sh-line)", color: "var(--sh-subtle)" }}>
          {t("shell.off")}
        </span>
      )}
      {!!extras.count && (
        <span className="kou-tabular ml-auto shrink-0" style={{ color: "var(--sh-fg)" }}>{extras.count}</span>
      )}
    </NavLink>
  );
}

/** 当前显示哪一套菜单：当前页面属于哪套就是哪套，不在菜单里的页面沿用上一次的。 */
function useNavSpace() {
  const { tree } = useMenus();
  const { pathname } = useLocation();
  const spaces = splitSpaces(tree);
  const matched = spaceOfPath(spaces, pathname);
  let space: NavSpace = matched ?? rememberedSpace();
  if (!spaces[space].length) space = space === "admin" ? "work" : "admin";
  useEffect(() => {
    if (matched) rememberSpace(matched, pathname);
  }, [matched, pathname]);
  return { spaces, space };
}

/** 「工作台 / 管理后台」切换；两套里有一套是空的（例如普通员工）就不显示。 */
function SpaceSwitch({ onNavigate }: { onNavigate: () => void }) {
  const { spaces, space } = useNavSpace();
  const navigate = useNavigate();
  const { t } = useTranslation();
  if (!spaces.work.length || !spaces.admin.length) return null;
  return (
    <div className="mb-3.5 grid grid-cols-2 gap-0.5 rounded-md p-0.5" style={{ border: "1px solid var(--sh-line)", backgroundColor: "var(--sh-surface)" }} role="tablist" aria-label={t("nav.admin")}>
      {(["work", "admin"] as const).map((s) => {
        const active = s === space;
        return (
          <button
            key={s}
            type="button"
            role="tab"
            aria-selected={active}
            {...(active ? {} : { "data-nav-switch": "" })}
            onClick={() => {
              if (active) return;
              const to = entryOf(spaces, s);
              if (to) {
                navigate(to);
                onNavigate();
              }
            }}
            className={cx(
              "rounded-sm py-1 text-xs leading-5 transition-colors",
              active ? "bg-(--sh-active) font-medium text-(--sh-fg)" : "text-(--sh-muted) hover:text-(--sh-fg)",
            )}
          >
            {t(s === "work" ? "nav.work" : "nav.admin")}
          </button>
        );
      })}
    </div>
  );
}

/** 还没有 DSH 接入过时侧栏顶部的唯一接入入口；接入之后不再显示，接入相关页面从账号页进。 */
function GetStartedEntry({ onNavigate }: { onNavigate: () => void }) {
  const welcome = useApi(api.welcome);
  const { t } = useTranslation();
  if (!welcome.data || welcome.data.connected) return null;
  return (
    <Link
      to="/get-started"
      onClick={onNavigate}
      data-get-started=""
      className="kou-side-search group mb-3.5 flex items-start gap-2.5 px-2.5 py-2"
    >
      <Rocket size={15} className="mt-0.5 shrink-0" />
      <span className="min-w-0 flex-1 leading-tight">
        <span className="block text-xs font-medium text-(--sh-fg)">{t("shell.getStarted.title")}</span>
        <span className="mt-1 block text-xs text-(--sh-muted)">{t("shell.getStarted.desc")}</span>
      </span>
      <ChevronRight size={14} className="mt-0.5 shrink-0 transition-transform group-hover:translate-x-0.5" />
    </Link>
  );
}

/**
 * 「机器人对话」入口：不在后端菜单里，按探测结果显示——云端机器人已启用、且当前账号是
 * 可以网页对话的员工时才出现。探测结果与页面共用（lib/bot-chat.ts），不会重复请求。
 */
function BotChatEntry({ onNavigate }: { onNavigate: () => void }) {
  const { status } = useChatBots();
  const { t } = useTranslation();
  if (status !== "ready") return null;
  return (
    <nav className="kou-menu">
      <NavLink
        to="/bot-chat"
        onClick={onNavigate}
        data-bot-chat-entry=""
        className={navItemCls}
      >
        <Bot size={16} className="shrink-0" />
        <span className="truncate">{t("botChat.nav")}</span>
      </NavLink>
    </nav>
  );
}

function SearchButton({ onOpen }: { onOpen: () => void }) {
  const { t } = useTranslation();
  const mac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform);
  return (
    <button
      type="button"
      onClick={onOpen}
      className="kou-side-search kou-touch mb-2.5 flex h-8 w-full items-center gap-2 px-2.5 text-left text-xs"
    >
      <Search size={14} />
      <span className="flex-1 truncate">{t("nav.search")}</span>
      <KouKbd tone="sidebar">{mac ? "⌘K" : "Ctrl K"}</KouKbd>
    </button>
  );
}

function Sidebar({ onNavigate, onSearch, drawer }: { onNavigate: () => void; onSearch: () => void; drawer?: boolean }) {
  const { settings } = useStore();
  const { user, logout } = useAuth();
  const { loading, error, reload } = useMenus();
  const { spaces, space } = useNavSpace();
  const tree = spaces[space];
  const { t } = useTranslation();
  const menuTitle = useMenuTitle();
  const L = useLabels();
  return (
    <div className={cx("on-tray flex flex-col text-xs", drawer ? "min-h-full" : "h-full w-60")} style={{ color: "var(--sh-fg)" }}>
      <div className={drawer ? "" : "px-3 pt-3.5"}>
      {!drawer && (
        <Link to="/" className="kou-hit mb-3 flex items-center gap-2.5 px-1" onClick={onNavigate}>
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md" style={{ backgroundColor: "var(--sh-active)", border: "1px solid var(--sh-line)" }}>
            <WhaleMark size={19} />
          </span>
          <span className="min-w-0 leading-tight">
            <span className="block text-[13px] font-semibold">dsh-ee</span>
            <span className="block truncate" style={{ color: "var(--sh-muted)" }}>{settings.orgName}</span>
          </span>
        </Link>
      )}
      <SearchButton onOpen={onSearch} />
      <SpaceSwitch onNavigate={onNavigate} />
      {space === "work" && <GetStartedEntry onNavigate={onNavigate} />}
      </div>
      <div className={cx("kou-side-scroll flex-1 space-y-3.5 pb-4", !drawer && "min-h-0 overflow-y-auto px-3")}>
        {space === "work" && <BotChatEntry onNavigate={onNavigate} />}
        {loading && <div className="px-2.5 text-(--sh-muted)">{t("shell.loadingMenus")}</div>}
        {error && (
          <button type="button" onClick={() => void reload()} className="px-2.5 text-left text-(--sh-fg) underline underline-offset-4">
            {t("shell.menusFailed")}
          </button>
        )}
        {tree.map((n) =>
          n.kind === "group" ? (
            n.children.length ? (
              <div key={n.id} className="border-t border-(--sh-line) pt-3.5 first:border-0 first:pt-0">
                <div className="px-2.5 pb-1.5" style={{ color: "var(--sh-subtle)" }}>{menuTitle(n)}</div>
                <nav className="kou-menu">
                  {n.children
                    .map((c) => (
                      <NavEntry key={`${c.id}-${c.page_key}`} m={c} onNavigate={onNavigate} />
                    ))}
                </nav>
              </div>
            ) : null
          ) : (
            <nav key={n.id} className="kou-menu">
              <NavEntry key={`${n.id}-${n.page_key}`} m={n} onNavigate={onNavigate} />
            </nav>
          ),
        )}
      </div>
      <div className={cx("mt-auto shrink-0", !drawer && "px-3 pb-3")}>
      <div className="flex items-center justify-between border-t border-(--sh-line) px-2.5 pt-2.5">
        <LangSwitch />
        <ThemeToggle />
      </div>
      {user && (
        <div className="flex items-center gap-1 pt-1.5">
          <Link
            to="/account"
            onClick={onNavigate}
            className="kou-menu-item flex min-w-0 flex-1 items-center gap-2.5 px-2.5 py-1.5"
          >
            <KouAvatar name={(user.display_name || user.username).toUpperCase()} size={26} />
            <span className="min-w-0 leading-tight">
              <span className="block truncate font-medium text-(--sh-fg)">{user.display_name || user.username}</span>
              <span className="mt-0.5 block truncate text-(--sh-muted)">
                {[user.department, (user.roles ?? []).map((r) => L.role(r)).join(", ")].filter(Boolean).join(" · ")}
              </span>
            </span>
          </Link>
          <Tip label={t("shell.logout")} side="top">
            <button
              type="button"
              aria-label={t("shell.logout")}
              onClick={() => void logout()}
              className="kou-menu-item kou-touch flex items-center justify-center p-2"
            >
              <LogOut size={16} />
            </button>
          </Tip>
        </div>
      )}
      </div>
    </div>
  );
}

/**
 * 工作台与管理后台共用的外壳：深色底框托着一张圆角的纸，只有纸里滚动。窄屏时导航收进抽屉。
 * 用 kou 的类名自己拼，没有直接用 KouAppShell：它的侧栏放不下「工作台 / 管理后台」切换、
 * 开始使用入口和站内 <Link>（它的菜单项是按钮，不能中键或右键打开新标签）。
 */
export function AppLayout() {
  const { settings } = useStore();
  const { user } = useAuth();
  // 公开演示站：每页顶上提醒共用账号、会重置
  const demo = useApi(api.authMethods).data?.demo ?? null;
  const { search } = useLocation();
  const [open, setOpen] = useState(false);
  const { t } = useTranslation();
  const { pathname, hash } = useLocation();
  const [searching, setSearching] = useState(false);
  const toggleSearch = useCallback(() => setSearching((v) => !v), []);
  useSearchShortcut(toggleSearch);
  useHashFocus(pathname, hash);
  // 用块体：新版浏览器的 scrollTo 会返回 Promise，被当成 effect 的清理函数会报错
  useEffect(() => {
    appScroller()?.scrollTo(0, 0);
    setOpen(false);
  }, [pathname]);

  return (
    <div className="kou-shell flex h-dvh flex-col lg:flex-row">
      <aside className="hidden shrink-0 lg:block">
        <Sidebar onNavigate={() => {}} onSearch={() => setSearching(true)} />
      </aside>

      <header className="on-tray flex h-13 shrink-0 items-center gap-2 px-4 lg:hidden">
        <WhaleMark size={22} className="shrink-0" />
        <span className="text-[13px] font-semibold">dsh-ee</span>
        <span className="min-w-0 truncate text-[13px] text-(--sh-muted)">{settings.orgName}</span>
        {/* 窄屏顶栏的语言入口：Globe + 原生下拉，375px 宽下仍可用（与搜索按钮同一行）。 */}
        <LangSwitch compact className="ml-auto" />
        <button type="button" aria-label={t("nav.search")} onClick={() => setSearching(true)} className="kou-menu-item flex h-9 w-9 shrink-0 items-center justify-center">
          <Search size={17} />
        </button>
        <button type="button" aria-label={t("shell.openNav")} aria-expanded={open} onClick={() => setOpen(true)} className="kou-menu-item -mr-2 flex h-9 w-9 shrink-0 items-center justify-center">
          <MenuGlyph size={19} />
        </button>
      </header>
      <CommandPalette open={searching} onOpenChange={setSearching} />
      <KouDrawer open={open} onClose={() => setOpen(false)} title={settings.orgName || "dsh-ee"} tone="tray">
        <Sidebar drawer onNavigate={() => setOpen(false)} onSearch={() => { setOpen(false); setSearching(true); }} />
      </KouDrawer>

      <div data-app-scroll="" className="kou-viewport min-h-0 min-w-0 flex-1 overflow-y-auto">
        {/* 工作流编辑器的画布占满整个区域，自己管滚动 */}
        <main className={/^\/workflows\/\d+$/.test(pathname) ? "h-full" : "mx-auto max-w-[1240px] px-4 py-6 sm:px-8 lg:px-10 lg:py-8"}>
          {demo && <DemoBar demo={demo} className="mb-5" />}
          {user?.limited && (
            <Notice role="status" className="mb-5">
              <span className="mr-3">{t(user.reauth ? "shell.limited.admin" : "shell.limited.employee")}</span>
              <Link className="font-medium whitespace-nowrap text-brand-600 underline-offset-2 hover:underline" to={`/login?reauth=1&next=${encodeURIComponent(pathname + search)}`}>
                {t("shell.limited.action")}
              </Link>
            </Notice>
          )}
          <Outlet />
        </main>
      </div>
    </div>
  );
}
