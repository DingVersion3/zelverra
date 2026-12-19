import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";
import {
  CircleHelp,
  FilePlus2,
  FileText,
  Home,
  ListChecks,
  Rss,
  Target,
  TriangleAlert,
  Cpu,
} from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  HomeService,
  HomeSlotState,
  SlotStatus,
  SourceService,
  type HomeView,
  type SourceFailure,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { SourcesChecked, SourcesHealth } from "../../bindings/events";
import { formatDate, statusLabel } from "@/lib/postings";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { StatusChip } from "@/components/StatusChip";
import { SlotStatusBadge } from "@/components/router/SlotStatusBadge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

type LoadState = "loading" | "error" | "ready";

const focusRing =
  "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

const cardClass =
  "rounded-lg border border-border bg-card p-5 text-card-foreground";

/** A clickable summary card that navigates to the screen behind the count. */
function CountCard({
  to,
  icon,
  label,
  count,
  hint,
}: {
  to: string;
  icon: ReactNode;
  label: string;
  count: number;
  hint?: string;
}) {
  return (
    <Link
      to={to}
      className={cn(
        cardClass,
        "block transition-colors hover:border-primary/50 hover:bg-accent/40",
        focusRing,
      )}
    >
      <h2 className="flex items-center gap-2 text-base font-semibold text-foreground">
        <span className="text-muted-foreground" aria-hidden="true">
          {icon}
        </span>
        {label}
      </h2>
      <p className="mt-3 text-2xl font-semibold tabular-nums text-foreground">
        {count.toLocaleString()}
      </p>
      {hint ? (
        <p className="mt-1 text-sm text-muted-foreground">{hint}</p>
      ) : null}
    </Link>
  );
}

/** Map the Home slot state onto the shared slot status badge. */
function badgeStatusFor(state: HomeSlotState): SlotStatus {
  switch (state) {
    case HomeSlotState.HomeSlotActive:
      return SlotStatus.SlotAvailable;
    case HomeSlotState.HomeSlotCooling:
      return SlotStatus.SlotCoolingDown;
    case HomeSlotState.HomeSlotDown:
      return SlotStatus.SlotKeyRefused;
    case HomeSlotState.HomeSlotNone:
    default:
      return SlotStatus.SlotNotChecked;
  }
}

/**
 * The Home screen (/): new matches, questions waiting, total matches, the
 * tracker breakdown, failing sources and which AI slot is reading postings.
 * On the first run it shows only the prompt to set up rules and sources.
 */
export function HomePage() {
  const [view, setView] = useState<HomeView | null>(null);
  const [failures, setFailures] = useState<SourceFailure[]>([]);
  const [loadState, setLoadState] = useState<LoadState>("loading");

  // Mark the visit when Home unmounts, not on load, so counts stay put while
  // the user looks. The timer lets StrictMode's simulated unmount be
  // cancelled by the immediate remount without calling the backend on load.
  const leaveTimerRef = useRef<number | null>(null);

  useEffect(() => {
    if (leaveTimerRef.current !== null) {
      window.clearTimeout(leaveTimerRef.current);
      leaveTimerRef.current = null;
    }
    return () => {
      leaveTimerRef.current = window.setTimeout(() => {
        leaveTimerRef.current = null;
        HomeService.MarkHomeVisited().catch(() => {
          toast.error("Couldn't update your last visit.");
        });
      }, 0);
    };
  }, []);

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      const [home, failing] = await Promise.all([
        HomeService.GetHome(),
        SourceService.FailingSources(),
      ]);
      setView(home);
      setFailures(failing ?? []);
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // Keep the failing-sources card fresh as checks finish or health changes.
  useEffect(() => {
    let cancelled = false;

    const refreshFailures = () => {
      SourceService.FailingSources()
        .then((result) => {
          if (!cancelled) setFailures(result ?? []);
        })
        .catch(() => {
          // The shared banner reports load failures; keep the last list here.
        });
    };

    const offHealth = Events.On(SourcesHealth, refreshFailures);
    const offChecked = Events.On(SourcesChecked, refreshFailures);
    return () => {
      cancelled = true;
      offHealth();
      offChecked();
    };
  }, []);

  const header = <PageHeader title="Home" />;

  if (loadState === "loading") {
    return (
      <div className="p-6 md:p-8">
        {header}
        <LoadingSkeleton lines={6} />
      </div>
    );
  }

  if (loadState === "error" || !view) {
    return (
      <div className="p-6 md:p-8">
        {header}
        <ErrorState
          title="Couldn't load Home"
          message="Something went wrong reading your dashboard. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  if (view.firstRun) {
    return (
      <div className="p-6 md:p-8">
        {header}
        <EmptyState
          icon={Home}
          title="Set up your rules and sources to start finding jobs."
          action={
            <div className="flex flex-wrap items-center justify-center gap-2">
              <Button asChild>
                <Link to="/settings/rules">
                  <ListChecks aria-hidden="true" />
                  Set up rules
                </Link>
              </Button>
              <Button asChild variant="outline">
                <Link to="/settings/sources">
                  <Rss aria-hidden="true" />
                  Set up sources
                </Link>
              </Button>
            </div>
          }
        />
      </div>
    );
  }

  const { slot } = view;
  const tracked = view.tracked ?? [];
  const badgeStatus = badgeStatusFor(slot.state);

  const newMatchesHint = view.lastVisit
    ? `Since ${formatDate(view.lastVisit) || view.lastVisit}`
    : "Since your last visit";

  let aiMessage: ReactNode;
  if (slot.state === HomeSlotState.HomeSlotActive) {
    aiMessage = `Reading postings with ${slot.model}`;
  } else if (slot.state === HomeSlotState.HomeSlotCooling) {
    const backAt = slot.coolingUntil
      ? formatDate(slot.coolingUntil) || slot.coolingUntil
      : "soon";
    aiMessage = `Back at ${backAt}`;
  } else if (slot.state === HomeSlotState.HomeSlotDown) {
    aiMessage = (
      <Link
        to="/settings/ai-providers"
        className={cn(
          "text-primary underline underline-offset-4 hover:opacity-80",
          focusRing,
        )}
      >
        No AI model can read postings
      </Link>
    );
  } else {
    aiMessage = (
      <Link
        to="/settings/ai-providers"
        className={cn(
          "text-primary underline underline-offset-4 hover:opacity-80",
          focusRing,
        )}
      >
        No AI model set up
      </Link>
    );
  }

  return (
    <div className="p-6 md:p-8">
      {header}
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        <CountCard
          to="/postings"
          icon={<FilePlus2 className="size-4" />}
          label="New matches"
          count={view.newMatches}
          hint={newMatchesHint}
        />
        <CountCard
          to="/review"
          icon={<CircleHelp className="size-4" />}
          label="Questions waiting"
          count={view.questionsWaiting}
        />
        <CountCard
          to="/postings"
          icon={<FileText className="size-4" />}
          label="All matches"
          count={view.matches}
        />

        <section
          aria-labelledby="home-tracker-heading"
          className={cn(cardClass, "md:col-span-2 xl:col-span-2")}
        >
          <h2
            id="home-tracker-heading"
            className="flex items-center gap-2 text-base font-semibold text-foreground"
          >
            <Target
              className="size-4 text-muted-foreground"
              aria-hidden="true"
            />
            Tracker
          </h2>
          {tracked.length === 0 ? (
            <p className="mt-3 text-sm text-muted-foreground">
              No tracked jobs yet.
            </p>
          ) : (
            <ul className="mt-3 grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-3">
              {tracked.map((item) => (
                <li key={item.status}>
                  <Link
                    to="/tracker"
                    aria-label={`${statusLabel(item.status)}: ${item.count} tracked. Open tracker.`}
                    className={cn(
                      "flex items-center justify-between gap-2 rounded-md border border-border px-3 py-2 transition-colors hover:bg-accent",
                      focusRing,
                    )}
                  >
                    <StatusChip status={item.status} />
                    <span className="text-sm font-semibold tabular-nums text-foreground">
                      {item.count.toLocaleString()}
                    </span>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </section>

        <section
          aria-labelledby="home-ai-heading"
          className={cardClass}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2
              id="home-ai-heading"
              className="flex items-center gap-2 text-base font-semibold text-foreground"
            >
              <Cpu
                className="size-4 text-muted-foreground"
                aria-hidden="true"
              />
              AI
            </h2>
            <SlotStatusBadge
              status={badgeStatus}
              cooldownUntil={
                slot.state === HomeSlotState.HomeSlotCooling
                  ? slot.coolingUntil
                  : undefined
              }
            />
          </div>
          <p className="mt-3 text-sm text-foreground">{aiMessage}</p>
        </section>

        <section
          aria-labelledby="home-failures-heading"
          className={cn(cardClass, "md:col-span-2 xl:col-span-3")}
        >
          <h2
            id="home-failures-heading"
            className="flex items-center gap-2 text-base font-semibold text-foreground"
          >
            <Rss
              className="size-4 text-muted-foreground"
              aria-hidden="true"
            />
            Failing sources
          </h2>
          {failures.length === 0 ? (
            <p className="mt-3 text-sm text-muted-foreground">
              No failing sources.
            </p>
          ) : (
            <ul className="mt-3 grid gap-2 md:grid-cols-2">
              {failures.map((failure) => (
                <li key={failure.sourceId}>
                  <Link
                    to="/settings/sources"
                    className={cn(
                      "flex flex-col gap-1 rounded-md border border-border px-3 py-2 transition-colors hover:bg-accent",
                      focusRing,
                    )}
                  >
                    <span className="flex items-center gap-2 text-sm font-medium text-foreground">
                      <TriangleAlert
                        className="size-4 shrink-0 text-destructive-text"
                        aria-hidden="true"
                      />
                      {failure.name}
                    </span>
                    {failure.error ? (
                      <span className="pl-6 text-sm text-destructive-text">
                        {failure.error}
                      </span>
                    ) : null}
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>
    </div>
  );
}
