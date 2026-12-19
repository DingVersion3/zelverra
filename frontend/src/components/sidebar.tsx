import { useState } from "react";
import { NavLink, useLocation } from "react-router";
import { ChevronDown, PanelLeftClose, PanelLeftOpen, Settings } from "lucide-react";

import { cn } from "@/lib/utils";
import { mainNav, settingsNav, type NavItem } from "@/lib/navigation";
import { useReviewCount } from "@/lib/review-count";
import { Button } from "@/components/ui/button";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { ThemeSwitcher } from "./theme-switcher";

const focusRing =
  "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

function NavLinkItem({
  item,
  collapsed,
  count,
}: {
  item: NavItem;
  collapsed: boolean;
  /** Optional waiting count shown beside the item, such as for Review queue. */
  count?: number | null;
}) {
  const location = useLocation();
  // Match by prefix so a sub-route (e.g. /postings/:id) keeps its parent's
  // item selected. The home item matches only exactly, so every other route
  // does not also highlight Home.
  const isActive =
    item.path === "/"
      ? location.pathname === "/"
      : location.pathname === item.path ||
        location.pathname.startsWith(`${item.path}/`);
  const hasCount = count !== undefined && count !== null;
  const countLabel = hasCount
    ? `${count} ${count === 1 ? "question" : "questions"} waiting`
    : "";

  const countBadge = hasCount ? (
    <>
      <span
        aria-hidden="true"
        className={cn(
          "shrink-0 rounded-md px-1.5 py-0.5 text-xs font-medium tabular-nums",
          isActive
            ? "bg-primary/15 text-primary"
            : "bg-muted text-zinc-600 dark:text-muted-foreground",
        )}
      >
        {count}
      </span>
      <span className="sr-only">{countLabel}</span>
    </>
  ) : null;

  const link = (
    <NavLink
      to={item.path}
      className={cn(
        "flex items-center gap-3 rounded-md px-3 py-2 text-sm font-medium transition-colors",
        focusRing,
        isActive
          ? "bg-primary/10 text-primary"
          : "text-muted-foreground hover:bg-accent hover:text-foreground",
        collapsed && "justify-center px-2",
        collapsed && hasCount && "relative",
      )}
    >
      <item.icon className="size-5 shrink-0" aria-hidden="true" />
      {!collapsed && (
        <>
          <span className="flex-1 truncate">{item.title}</span>
          {countBadge}
        </>
      )}
      {collapsed && hasCount ? (
        <>
          <span
            aria-hidden="true"
            className="absolute top-0.5 right-0.5 min-w-4 rounded px-1 text-[10px] leading-4 font-semibold tabular-nums bg-muted text-zinc-600 dark:text-muted-foreground"
          >
            {count}
          </span>
          <span className="sr-only">{countLabel}</span>
        </>
      ) : null}
    </NavLink>
  );

  if (collapsed) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>{link}</TooltipTrigger>
        <TooltipContent side="right" align="center">
          {item.title}
          {hasCount ? ` (${countLabel})` : ""}
        </TooltipContent>
      </Tooltip>
    );
  }

  return link;
}

export function Sidebar() {
  const [collapsed, setCollapsed] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(true);
  const location = useLocation();
  const inSettings = location.pathname.startsWith("/settings");
  const { count: reviewCount } = useReviewCount();

  const toggleSettings = () => {
    if (collapsed) {
      setCollapsed(false);
      setSettingsOpen(true);
    } else {
      setSettingsOpen((open) => !open);
    }
  };

  const settingsHeader = (
    <button
      type="button"
      onClick={toggleSettings}
      aria-expanded={collapsed ? false : settingsOpen}
      aria-controls={collapsed ? undefined : "settings-group"}
      className={cn(
        "flex w-full items-center gap-3 rounded-md px-3 py-2 text-sm font-medium transition-colors",
        focusRing,
        inSettings && collapsed
          ? "bg-primary/10 text-primary"
          : inSettings
            ? "text-foreground"
            : "text-muted-foreground hover:bg-accent hover:text-foreground",
        collapsed && "justify-center px-2",
      )}
    >
      <Settings className="size-5 shrink-0" aria-hidden="true" />
      {!collapsed && (
        <>
          <span className="flex-1 text-left">Settings</span>
          <ChevronDown
            className={cn(
              "size-4 transition-transform duration-150",
              settingsOpen && "rotate-180",
            )}
            aria-hidden="true"
          />
        </>
      )}
    </button>
  );

  const collapseButton = (
    <Button
      variant="ghost"
      aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
      onClick={() => setCollapsed((value) => !value)}
      className={cn(
        "w-full justify-start gap-2 px-3 text-muted-foreground hover:text-foreground",
        collapsed && "justify-center px-0",
      )}
    >
      {collapsed ? (
        <PanelLeftOpen className="size-4" aria-hidden="true" />
      ) : (
        <PanelLeftClose className="size-4" aria-hidden="true" />
      )}
      {!collapsed && <span>Collapse</span>}
    </Button>
  );

  return (
    <TooltipProvider>
      <aside
        aria-label="Main navigation"
        className={cn(
          "flex h-full flex-col border-r border-border bg-card transition-[width] duration-150",
          collapsed ? "w-16" : "w-60",
        )}
      >
        <div className="flex h-14 items-center gap-2 border-b border-border px-3">
          <div className="flex size-8 shrink-0 items-center justify-center rounded-md bg-primary text-primary-foreground">
            <span className="text-sm font-semibold">Z</span>
          </div>
          {!collapsed && (
            <span className="truncate text-sm font-semibold tracking-tight text-foreground">
              Zelverra
            </span>
          )}
        </div>

        <nav className="flex-1 space-y-1 overflow-y-auto px-2 py-3">
          {mainNav.map((item) => (
            <NavLinkItem
              key={item.path}
              item={item}
              collapsed={collapsed}
              count={item.path === "/review" ? reviewCount : undefined}
            />
          ))}

          {collapsed ? (
            <Tooltip>
              <TooltipTrigger asChild>{settingsHeader}</TooltipTrigger>
              <TooltipContent side="right" align="center">
                Settings
              </TooltipContent>
            </Tooltip>
          ) : (
            settingsHeader
          )}

          {!collapsed && settingsOpen && (
            <div id="settings-group" className="ml-3 space-y-1 border-l border-border pl-2">
              {settingsNav.map((item) => (
                <NavLinkItem key={item.path} item={item} collapsed={false} />
              ))}
            </div>
          )}
        </nav>

        <div className="space-y-1 border-t border-border p-2">
          <ThemeSwitcher collapsed={collapsed} />
          {collapsed ? (
            <Tooltip>
              <TooltipTrigger asChild>{collapseButton}</TooltipTrigger>
              <TooltipContent side="right" align="center">
                {collapsed ? "Expand sidebar" : "Collapse sidebar"}
              </TooltipContent>
            </Tooltip>
          ) : (
            collapseButton
          )}
        </div>
      </aside>
    </TooltipProvider>
  );
}
