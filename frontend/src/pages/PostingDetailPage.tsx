import { useCallback, useEffect, useState } from "react";
import { useLocation, useNavigate, useParams } from "react-router";
import {
  ArrowLeft,
  BookmarkPlus,
  Briefcase,
  Calendar,
  CalendarPlus,
  History,
  Loader2,
  MapPin,
} from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  GhostService,
  PostingService,
  PostingStatus,
  type PostingDetail,
  type PostingVersion,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { PostingsFacts } from "../../bindings/events";
import {
  formatDate,
  versionKindLabel,
  workModeLabel,
} from "@/lib/postings";
import { cleanError } from "@/lib/errors";
import { ExternalLink } from "@/components/ExternalLink";
import { ErrorState } from "@/components/ErrorState";
import { EvergreenLabel, GhostLabel } from "@/components/GhostEvergreenLabels";
import { GhostSignals } from "@/components/GhostSignals";
import { StatusChip } from "@/components/StatusChip";
import { HiddenByRulesNotice } from "@/components/postings/HiddenByRulesNotice";
import { FactsPanel } from "@/components/postings/FactsPanel";
import { CopyPanel } from "@/components/postings/CopyPanel";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

type LoadState =
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready" };

function DetailSkeleton() {
  return (
    <div className="space-y-6" aria-busy="true" aria-label="Loading posting">
      <div className="h-8 w-2/3 animate-pulse rounded-md bg-muted" />
      <div className="h-5 w-1/3 animate-pulse rounded-md bg-muted" />
      <div className="space-y-2">
        <div className="h-4 w-full animate-pulse rounded-md bg-muted" />
        <div className="h-4 w-5/6 animate-pulse rounded-md bg-muted" />
        <div className="h-4 w-4/6 animate-pulse rounded-md bg-muted" />
      </div>
    </div>
  );
}

export function PostingDetailPage() {
  const { id } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [detail, setDetail] = useState<PostingDetail | null>(null);
  const [openVersion, setOpenVersion] = useState<PostingVersion | null>(null);
  const [shortlisting, setShortlisting] = useState(false);
  const [unflagging, setUnflagging] = useState(false);
  const [reading, setReading] = useState(false);
  const [expanded, setExpanded] = useState(false);

  const postingId = Number(id);

  const backTo = (location.state as { from?: string } | null)?.from ?? "/postings";
  const goBack = () => navigate(backTo);

  // A silent reload keeps the current detail on screen (used when facts land
  // in the background); a normal one shows the skeleton.
  const load = useCallback(
    async (opts?: { silent?: boolean }) => {
      if (!Number.isInteger(postingId) || postingId <= 0) {
        setLoadState({ status: "error" });
        return;
      }
      const silent = opts?.silent ?? false;
      if (!silent) setLoadState({ status: "loading" });
      try {
        const result = await PostingService.GetPosting(postingId);
        if (result?.summary?.id !== postingId) return;
        setDetail(result);
        setLoadState({ status: "ready" });
      } catch {
        if (silent) {
          toast.error("Couldn't refresh this posting.");
        } else {
          setLoadState({ status: "error" });
        }
      }
    },
    [postingId],
  );

  useEffect(() => {
    void load();
  }, [load]);

  // Facts landed in the background: re-read the open posting in place.
  useEffect(() => {
    const off = Events.On(PostingsFacts, () => {
      void load({ silent: true });
    });
    return () => off();
  }, [load]);

  const handleShortlist = async () => {
    setShortlisting(true);
    try {
      const updated = await PostingService.Shortlist(postingId);
      if (updated?.id !== postingId) return;
      setDetail((prev) => (prev ? { ...prev, summary: updated } : prev));
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setShortlisting(false);
    }
  };

  const handleReadAgain = async () => {
    setReading(true);
    try {
      const updated = await PostingService.ReadPostingAgain(postingId);
      if (updated?.summary?.id !== postingId) return;
      setDetail(updated);
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setReading(false);
    }
  };

  const handleUnflag = async () => {
    setUnflagging(true);
    try {
      const updated = await GhostService.Unflag(postingId);
      if (updated?.summary?.id !== postingId) return;
      setDetail((prev) =>
        prev
          ? { ...prev, summary: updated.summary, ghost: updated.ghost }
          : prev,
      );
      toast.success(`${updated.summary.title} is back in Postings.`);
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setUnflagging(false);
    }
  };

  const summary = detail?.summary;
  const canShortlist = summary?.canShortlist ?? false;
  const hiddenByRules =
    summary?.status === PostingStatus.StatusFilteredOut && Boolean(summary.filterReason);
  const hasApplyPage =
    Boolean(detail?.applyUrl) && detail?.applyUrl !== summary?.url;

  return (
    <div className="p-6 md:p-8">
      <button
        type="button"
        onClick={goBack}
        className="mb-6 inline-flex items-center gap-1.5 rounded-md text-sm font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
      >
        <ArrowLeft className="size-4" aria-hidden="true" />
        Back to postings
      </button>

      {loadState.status === "loading" ? (
        <DetailSkeleton />
      ) : loadState.status === "error" || !detail ? (
        <ErrorState
          title="Couldn't open this posting"
          message="It may have been removed, or the link is wrong."
          onRetry={() => void load()}
        />
      ) : (
        <div className="max-w-3xl space-y-8">
          <header className="space-y-3">
            <h1 className="text-xl font-semibold leading-tight tracking-tight text-foreground md:text-2xl">
              {summary?.title}
            </h1>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-sm text-muted-foreground">
                {summary?.company}
              </span>
              <StatusChip status={summary?.status ?? PostingStatus.StatusFound} />
              {summary?.closed ? <Badge variant="muted">Closed</Badge> : null}
            </div>
            <div className="flex flex-wrap gap-x-6 gap-y-2 text-sm text-muted-foreground">
              <div className="flex items-center gap-1.5">
                <MapPin className="size-4" aria-hidden="true" />
                <span>{(summary?.locations ?? []).join(", ") || "—"}</span>
              </div>
              <div className="flex items-center gap-1.5">
                <Briefcase className="size-4" aria-hidden="true" />
                <span>
                  {(summary?.workModes ?? []).map(workModeLabel).join(", ") || "—"}
                </span>
              </div>
              <div className="flex items-center gap-1.5">
                <CalendarPlus className="size-4" aria-hidden="true" />
                <span>Posted {formatDate(summary?.postedAt ?? "") || "—"}</span>
              </div>
              <div className="flex items-center gap-1.5">
                <Calendar className="size-4" aria-hidden="true" />
                <span>Found {formatDate(summary?.foundAt ?? "") || "—"}</span>
              </div>
            </div>
            {hiddenByRules && summary ? (
              <HiddenByRulesNotice
                settings={summary.filterSettings}
                reason={summary.filterReason}
              />
            ) : null}
          </header>

          <div className="flex flex-wrap items-center gap-3">
            {summary?.url ? (
              <ExternalLink href={summary.url} className="text-sm">
                Open posting
              </ExternalLink>
            ) : null}
            {hasApplyPage ? (
              <ExternalLink href={detail.applyUrl} className="text-sm">
                Open apply page
              </ExternalLink>
            ) : null}
            {canShortlist ? (
              <Button
                onClick={() => void handleShortlist()}
                disabled={shortlisting}
              >
                {shortlisting ? (
                  <Loader2 className="animate-spin" aria-hidden="true" />
                ) : (
                  <BookmarkPlus aria-hidden="true" />
                )}
                Shortlist
              </Button>
            ) : null}
          </div>

          <CopyPanel />

          <section className="space-y-3 rounded-lg border border-border p-4">
            <h2 className="text-base font-semibold text-foreground">Facts</h2>
            <FactsPanel
              facts={detail.facts}
              skills={detail.skills}
              reading={reading}
              onReadAgain={() => void handleReadAgain()}
            />
          </section>

          {detail.ghost.score > 0 ? (
            <section className="space-y-3 rounded-lg border border-border p-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-base font-semibold text-foreground">
                  Ghost score
                </h2>
                <GhostLabel score={detail.ghost.score} />
              </div>
              <p className="text-sm text-muted-foreground">
                {detail.ghost.flagged
                  ? detail.ghost.flaggedAt
                    ? `Flagged as a possible ghost job on ${formatDate(detail.ghost.flaggedAt)}.`
                    : "Flagged as a possible ghost job."
                  : detail.ghost.unflagged
                    ? "Not flagged — you un-flagged this posting."
                    : "Not flagged."}
              </p>
              <GhostSignals signals={detail.ghost.signals} />
              {detail.ghost.flagged ? (
                <Button
                  variant="outline"
                  size="sm"
                  disabled={unflagging}
                  onClick={() => void handleUnflag()}
                >
                  {unflagging ? (
                    <Loader2 className="animate-spin" aria-hidden="true" />
                  ) : null}
                  Un-flag
                </Button>
              ) : null}
            </section>
          ) : null}

          {detail.evergreen.evergreen ? (
            <section className="space-y-3 rounded-lg border border-border p-4">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="text-base font-semibold text-foreground">
                  Evergreen
                </h2>
                <EvergreenLabel />
              </div>
              {(detail.evergreen.phrases ?? []).length === 0 ? (
                <p className="text-sm text-muted-foreground">
                  No matched phrases recorded.
                </p>
              ) : (
                <div className="space-y-1.5">
                  <p className="text-sm text-muted-foreground">
                    Phrases found in the posting:
                  </p>
                  <ul className="flex flex-wrap gap-1.5">
                    {(detail.evergreen.phrases ?? []).map((phrase) => (
                      <li key={phrase}>
                        <span className="inline-block rounded-md bg-muted px-2 py-0.5 text-xs text-foreground">
                          {phrase}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </section>
          ) : null}

          <PostingText
            description={detail.description}
            expanded={expanded}
            onToggle={() => setExpanded((value) => !value)}
          />

          <HistorySection versions={detail.versions} onSelect={setOpenVersion} />
        </div>
      )}

      <Dialog
        open={openVersion !== null}
        onOpenChange={(open) => {
          if (!open) setOpenVersion(null);
        }}
      >
        <DialogContent className="max-h-[80vh] overflow-y-auto">
          <DialogHeader>
            <DialogTitle>{openVersion?.title}</DialogTitle>
            <DialogDescription>
              {openVersion
                ? `${versionKindLabel(openVersion.kind)} · ${formatDate(openVersion.seenAt)}`
                : ""}
            </DialogDescription>
          </DialogHeader>
          {openVersion ? (
            <div className="max-w-[75ch] whitespace-pre-wrap text-sm text-foreground">
              {openVersion.description || "No text for this version."}
            </div>
          ) : null}
        </DialogContent>
      </Dialog>
    </div>
  );
}

function PostingText({
  description,
  expanded,
  onToggle,
}: {
  description: string;
  expanded: boolean;
  onToggle: () => void;
}) {
  const lines = description.split("\n");
  const isLong = description.length > 1200 || lines.length > 12;
  const collapsedText =
    lines.length > 12
      ? `${lines.slice(0, 12).join("\n")}\n…`
      : `${description.slice(0, 1200)}…`;
  const visible = !isLong || expanded ? description : collapsedText;

  return (
    <section className="space-y-3">
      <h2 className="text-base font-semibold text-foreground">Posting text</h2>
      <div className="max-w-[75ch] whitespace-pre-wrap text-sm leading-relaxed text-foreground">
        {visible || "No text for this posting."}
      </div>
      {isLong ? (
        <Button variant="ghost" size="sm" onClick={onToggle}>
          {expanded ? "Show less" : "Show more"}
        </Button>
      ) : null}
    </section>
  );
}

function HistorySection({
  versions,
  onSelect,
}: {
  versions: PostingVersion[] | null;
  onSelect: (version: PostingVersion) => void;
}) {
  return (
    <section className="space-y-3">
      <h2 className="flex items-center gap-2 text-base font-semibold text-foreground">
        <History className="size-4 text-muted-foreground" aria-hidden="true" />
        History
      </h2>
      {(versions ?? []).length === 0 ? (
        <p className="text-sm text-muted-foreground">No history yet.</p>
      ) : (
        <ul className="divide-y divide-border rounded-lg border border-border">
          {(versions ?? []).map((version) => (
            <li key={version.id}>
              <button
                type="button"
                onClick={() => onSelect(version)}
                className="flex w-full items-center justify-between gap-4 px-4 py-3 text-left text-sm hover:bg-muted/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
              >
                <span className="font-medium text-foreground">
                  {versionKindLabel(version.kind)}
                </span>
                <span className="text-muted-foreground">
                  {formatDate(version.seenAt)}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
