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

import {
  PostingService,
  ExtractionState,
  PostingStatus,
  type PostingDetail,
  type PostingVersion,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import {
  formatDate,
  versionKindLabel,
  workModeLabel,
} from "@/lib/postings";
import { cleanError } from "@/lib/errors";
import { ExternalLink } from "@/components/ExternalLink";
import { ErrorState } from "@/components/ErrorState";
import { StatusChip } from "@/components/StatusChip";
import { HiddenByRulesNotice } from "@/components/postings/HiddenByRulesNotice";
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

const factRows = [
  "Seniority",
  "Years required",
  "Stack",
  "Work modes",
  "Locations",
  "Salary",
];

export function PostingDetailPage() {
  const { id } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [detail, setDetail] = useState<PostingDetail | null>(null);
  const [openVersion, setOpenVersion] = useState<PostingVersion | null>(null);
  const [shortlisting, setShortlisting] = useState(false);
  const [expanded, setExpanded] = useState(false);

  const postingId = Number(id);

  const backTo = (location.state as { from?: string } | null)?.from ?? "/postings";
  const goBack = () => navigate(backTo);

  const load = useCallback(async () => {
    if (!Number.isInteger(postingId) || postingId <= 0) {
      setLoadState({ status: "error" });
      return;
    }
    setLoadState({ status: "loading" });
    try {
      const result = await PostingService.GetPosting(postingId);
      setDetail(result);
      setLoadState({ status: "ready" });
    } catch {
      setLoadState({ status: "error" });
    }
  }, [postingId]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleShortlist = async () => {
    setShortlisting(true);
    try {
      const updated = await PostingService.Shortlist(postingId);
      setDetail((prev) => (prev ? { ...prev, summary: updated } : prev));
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setShortlisting(false);
    }
  };

  const summary = detail?.summary;
  const canShortlist = summary?.canShortlist ?? false;
  const factsPending = detail?.facts.state === ExtractionState.ExtractionPending;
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

          <section className="space-y-3 rounded-lg border border-border p-4">
            <h2 className="text-base font-semibold text-foreground">Facts</h2>
            {factsPending ? (
              <>
                <p className="text-sm text-muted-foreground">
                  Facts appear once AI extraction is set up.
                </p>
                <dl className="grid grid-cols-1 gap-x-8 gap-y-2 sm:grid-cols-2">
                  {factRows.map((label) => (
                    <div
                      key={label}
                      className="flex items-center justify-between border-b border-border py-1.5"
                    >
                      <dt className="text-sm text-muted-foreground">{label}</dt>
                      <dd className="text-sm text-muted-foreground">Pending</dd>
                    </div>
                  ))}
                </dl>
              </>
            ) : (
              <dl className="grid grid-cols-1 gap-x-8 gap-y-2 sm:grid-cols-2">
                <div className="flex items-center justify-between border-b border-border py-1.5">
                  <dt className="text-sm text-muted-foreground">Seniority</dt>
                  <dd className="text-sm">{detail.facts.seniority || "—"}</dd>
                </div>
                <div className="flex items-center justify-between border-b border-border py-1.5">
                  <dt className="text-sm text-muted-foreground">Years required</dt>
                  <dd className="text-sm">
                    {detail.facts.yearsRequired ?? "—"}
                  </dd>
                </div>
                <div className="flex items-center justify-between border-b border-border py-1.5">
                  <dt className="text-sm text-muted-foreground">Stack</dt>
                  <dd className="text-sm">
                    {(detail.facts.stack ?? []).join(", ") || "—"}
                  </dd>
                </div>
                <div className="flex items-center justify-between border-b border-border py-1.5">
                  <dt className="text-sm text-muted-foreground">Work modes</dt>
                  <dd className="text-sm">
                    {(detail.facts.workModes ?? []).map(workModeLabel).join(", ") ||
                      "—"}
                  </dd>
                </div>
                <div className="flex items-center justify-between border-b border-border py-1.5">
                  <dt className="text-sm text-muted-foreground">Locations</dt>
                  <dd className="text-sm">
                    {(detail.facts.locations ?? []).join(", ") || "—"}
                  </dd>
                </div>
                <div className="flex items-center justify-between border-b border-border py-1.5">
                  <dt className="text-sm text-muted-foreground">Salary</dt>
                  <dd className="text-sm">{detail.facts.salary?.text || "—"}</dd>
                </div>
              </dl>
            )}
          </section>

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
