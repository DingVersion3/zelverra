import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link } from "react-router";
import {
  ArrowDown,
  ArrowUp,
  Loader2,
  PanelRightOpen,
  Target,
} from "lucide-react";
import { toast } from "sonner";

import {
  PostingStatus,
  TrackerService,
  TrackerSort,
  type TrackedJob,
  type TrackedJobDetail,
  type TrackerCount,
  type TrackerQuery,
  type TrackerView,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { formatDate, statusLabel } from "@/lib/postings";
import { cn } from "@/lib/utils";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { ExternalLink } from "@/components/ExternalLink";
import { GhostLabel } from "@/components/GhostEvergreenLabels";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import {
  TrackedJobSheet,
  type TrackedJobSheetState,
} from "@/components/tracker/TrackedJobSheet";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

type LoadState =
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready" };

type BusyAction = "status" | "mark" | "dismiss" | "remove";

const CELL_X = "px-2 xl:px-3";

const sortButtonClass =
  "inline-flex items-center gap-1 rounded-md font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

function ariaSortFor(
  sort: TrackerSort,
  desc: boolean,
  key: TrackerSort,
): "ascending" | "descending" | undefined {
  if (sort !== key) return undefined;
  return desc ? "descending" : "ascending";
}

function SortHeaderButton({
  label,
  sortKey,
  sort,
  desc,
  onSort,
}: {
  label: string;
  sortKey: TrackerSort;
  sort: TrackerSort;
  desc: boolean;
  onSort: (key: TrackerSort) => void;
}) {
  const active = sort === sortKey;
  const Arrow = desc ? ArrowDown : ArrowUp;
  return (
    <button
      type="button"
      onClick={() => onSort(sortKey)}
      className={sortButtonClass}
    >
      {label}
      {active ? <Arrow className="size-3.5" aria-hidden="true" /> : null}
    </button>
  );
}

function daysAgoLabel(days: number): string {
  const count = Number.isFinite(days) ? Math.max(0, Math.trunc(days)) : 0;
  return `${count} ${count === 1 ? "day" : "days"} ago`;
}

function FilterTab({
  label,
  count,
  active,
  onSelect,
}: {
  label: string;
  count: number;
  active: boolean;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      role="tab"
      aria-selected={active}
      onClick={onSelect}
      className={cn(
        "-mb-px inline-flex items-center gap-1.5 rounded-t-md border-b-2 px-3 py-2 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
        active
          ? "border-primary text-foreground"
          : "border-transparent text-muted-foreground hover:text-foreground",
      )}
    >
      {label}
      <span
        className={cn(
          "text-xs font-normal tabular-nums",
          active ? "text-primary" : "text-muted-foreground",
        )}
      >
        {count}
      </span>
    </button>
  );
}

function TrackerTabs({
  statusFilter,
  total,
  counts,
  onSelect,
}: {
  statusFilter: PostingStatus;
  total: number;
  counts: TrackerCount[];
  onSelect: (status: PostingStatus) => void;
}) {
  return (
    <div
      role="tablist"
      aria-label="Filter jobs by status"
      className="mb-4 flex flex-wrap gap-1 border-b border-border"
    >
      <FilterTab
        label="All"
        count={total}
        active={statusFilter === PostingStatus.$zero}
        onSelect={() => onSelect(PostingStatus.$zero)}
      />
      {counts.map((entry) => (
        <FilterTab
          key={entry.status}
          label={statusLabel(entry.status)}
          count={entry.count}
          active={statusFilter === entry.status}
          onSelect={() => onSelect(entry.status)}
        />
      ))}
    </div>
  );
}

function TrackerSkeleton() {
  return (
    <div
      aria-busy="true"
      aria-label="Loading tracker"
      className="rounded-lg border border-border p-4"
    >
      <LoadingSkeleton lines={6} />
    </div>
  );
}

export function TrackerPage() {
  const [statusFilter, setStatusFilter] = useState<PostingStatus>(
    PostingStatus.$zero,
  );
  const [sort, setSort] = useState<TrackerSort>(TrackerSort.TrackerSortUpdated);
  const [desc, setDesc] = useState(true);
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [view, setView] = useState<TrackerView | null>(null);
  const [busyActions, setBusyActions] = useState<Map<number, BusyAction>>(
    () => new Map(),
  );
  const [detailState, setDetailState] = useState<TrackedJobSheetState>({
    status: "closed",
  });

  const requestRef = useRef(0);
  const detailRequestRef = useRef(0);

  const query = useMemo<TrackerQuery>(
    () => ({ status: statusFilter, sort, desc }),
    [statusFilter, sort, desc],
  );
  const queryRef = useRef(query);
  queryRef.current = query;

  const setBusy = useCallback(
    (postingId: number, action: BusyAction | null) => {
      setBusyActions((prev) => {
        const next = new Map(prev);
        if (action) next.set(postingId, action);
        else next.delete(postingId);
        return next;
      });
    },
    [],
  );

  const load = useCallback(async (opts?: { silent?: boolean }) => {
    const requestId = ++requestRef.current;
    const silent = opts?.silent ?? false;
    if (!silent) setLoadState({ status: "loading" });
    try {
      const result = await TrackerService.GetTracker(queryRef.current);
      if (requestId !== requestRef.current) return;
      setView({
        jobs: result.jobs ?? [],
        counts: result.counts ?? [],
        total: result.total,
        noResponseDays: result.noResponseDays,
      });
      setLoadState({ status: "ready" });
    } catch {
      if (requestId !== requestRef.current) return;
      if (silent) {
        toast.error("Couldn't refresh the tracker.");
      } else {
        setLoadState({ status: "error" });
      }
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load, query]);

  const openDetail = useCallback((postingId: number) => {
    const requestId = ++detailRequestRef.current;
    setDetailState({ status: "loading", postingId });
    TrackerService.GetTrackedJob(postingId)
      .then((detail) => {
        if (requestId !== detailRequestRef.current) return;
        setDetailState({ status: "ready", detail });
      })
      .catch(() => {
        if (requestId !== detailRequestRef.current) return;
        setDetailState({ status: "error", postingId });
      });
  }, []);

  const closeDetail = useCallback(() => {
    detailRequestRef.current += 1;
    setDetailState({ status: "closed" });
  }, []);

  const syncDetail = useCallback((updated: TrackedJobDetail) => {
    setDetailState((prev) =>
      prev.status === "ready" &&
      prev.detail.job.postingId === updated.job.postingId
        ? { status: "ready", detail: updated }
        : prev,
    );
  }, []);

  const handleSort = (key: TrackerSort) => {
    if (sort === key) {
      setDesc((value) => !value);
    } else {
      setSort(key);
      setDesc(key === TrackerSort.TrackerSortUpdated);
    }
  };

  const changeStatus = async (job: TrackedJob, nextStatus: PostingStatus) => {
    if (nextStatus === job.status) return;
    setBusy(job.postingId, "status");
    try {
      const updated = await TrackerService.SetJobStatus(
        job.postingId,
        nextStatus,
      );
      syncDetail(updated);
      await load({ silent: true });
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setBusy(job.postingId, null);
    }
  };

  const markNoResponse = async (job: TrackedJob) => {
    setBusy(job.postingId, "mark");
    try {
      const updated = await TrackerService.SetJobStatus(
        job.postingId,
        PostingStatus.StatusNoResponse,
      );
      syncDetail(updated);
      await load({ silent: true });
      toast.success("Marked as no response.");
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setBusy(job.postingId, null);
    }
  };

  const dismissNoResponse = async (job: TrackedJob) => {
    setBusy(job.postingId, "dismiss");
    try {
      const updated = await TrackerService.DismissNoResponse(job.postingId);
      syncDetail(updated);
      await load({ silent: true });
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setBusy(job.postingId, null);
    }
  };

  const removeFromTracker = async (job: TrackedJob) => {
    setBusy(job.postingId, "remove");
    try {
      await TrackerService.RemoveFromTracker(job.postingId);
      setDetailState((prev) => {
        if (prev.status === "closed") return prev;
        const currentDetailId =
          prev.status === "ready"
            ? prev.detail.job.postingId
            : prev.postingId;
        if (currentDetailId !== job.postingId) return prev;
        detailRequestRef.current += 1;
        return { status: "closed" };
      });
      await load({ silent: true });
      toast.success(`Removed ${job.title} from the tracker.`);
    } catch (err) {
      throw new Error(cleanError(err));
    } finally {
      setBusy(job.postingId, null);
    }
  };

  const jobs = view?.jobs ?? [];
  const counts = view?.counts ?? [];
  const total = view?.total ?? 0;
  const noResponseDays = view?.noResponseDays ?? 0;

  const retry = () => void load();

  return (
    <div className="p-6 md:p-8">
      <PageHeader
        title="Tracker"
        description="Every shortlisted job and where it stands."
      />

      {view === null && loadState.status === "loading" ? (
        <TrackerSkeleton />
      ) : view === null && loadState.status === "error" ? (
        <ErrorState
          title="Couldn't load the tracker"
          message="Something went wrong reading your tracked jobs. Try again."
          onRetry={retry}
        />
      ) : (
        <>
          <TrackerTabs
            statusFilter={statusFilter}
            total={total}
            counts={counts}
            onSelect={setStatusFilter}
          />

          {loadState.status === "loading" ? (
            <TrackerSkeleton />
          ) : loadState.status === "error" ? (
            <ErrorState
              title="Couldn't load the tracker"
              message="Something went wrong reading your tracked jobs. Try again."
              onRetry={retry}
            />
          ) : total === 0 ? (
            <EmptyState
              icon={Target}
              title="Nothing tracked yet: shortlist a posting to track it"
              action={
                <Button asChild>
                  <Link to="/postings">Go to Postings</Link>
                </Button>
              }
            />
          ) : jobs.length === 0 ? (
            <EmptyState
              icon={Target}
              title={`No jobs with status “${statusLabel(statusFilter)}” yet.`}
              action={
                <Button
                  variant="outline"
                  onClick={() => setStatusFilter(PostingStatus.$zero)}
                >
                  Show all jobs
                </Button>
              }
            />
          ) : (
            <div className="rounded-lg border border-border">
              <Table className="table-fixed">
                <TableHeader>
                  <TableRow className="hover:bg-transparent">
                    <TableHead
                      className={`${CELL_X} w-[21%] whitespace-normal`}
                      aria-sort={ariaSortFor(
                        sort,
                        desc,
                        TrackerSort.TrackerSortTitle,
                      )}
                    >
                      <SortHeaderButton
                        label="Title"
                        sortKey={TrackerSort.TrackerSortTitle}
                        sort={sort}
                        desc={desc}
                        onSort={handleSort}
                      />
                    </TableHead>
                    <TableHead
                      className={`${CELL_X} w-[14%] whitespace-normal`}
                      aria-sort={ariaSortFor(
                        sort,
                        desc,
                        TrackerSort.TrackerSortCompany,
                      )}
                    >
                      <SortHeaderButton
                        label="Company"
                        sortKey={TrackerSort.TrackerSortCompany}
                        sort={sort}
                        desc={desc}
                        onSort={handleSort}
                      />
                    </TableHead>
                    <TableHead
                      className={`${CELL_X} w-[18%] whitespace-normal`}
                      aria-sort={ariaSortFor(
                        sort,
                        desc,
                        TrackerSort.TrackerSortStatus,
                      )}
                    >
                      <SortHeaderButton
                        label="Status"
                        sortKey={TrackerSort.TrackerSortStatus}
                        sort={sort}
                        desc={desc}
                        onSort={handleSort}
                      />
                    </TableHead>
                    <TableHead
                      className={`${CELL_X} w-[14%] whitespace-normal`}
                      aria-sort={ariaSortFor(
                        sort,
                        desc,
                        TrackerSort.TrackerSortUpdated,
                      )}
                    >
                      <SortHeaderButton
                        label="Last change"
                        sortKey={TrackerSort.TrackerSortUpdated}
                        sort={sort}
                        desc={desc}
                        onSort={handleSort}
                      />
                    </TableHead>
                    <TableHead
                      className={`${CELL_X} w-[13%] whitespace-normal`}
                    >
                      Shortlisted
                    </TableHead>
                    <TableHead
                      className={`${CELL_X} w-[20%] whitespace-normal`}
                    >
                      Actions
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {jobs.map((job) => {
                    const action = busyActions.get(job.postingId);
                    const isBusy = action !== undefined;
                    return (
                      <Fragment key={job.postingId}>
                        <TableRow
                          onClick={() => openDetail(job.postingId)}
                          className="cursor-pointer align-top"
                        >
                          <TableCell className={`${CELL_X} whitespace-normal`}>
                            <Link
                              to={`/postings/${job.postingId}`}
                              onClick={(event) => event.stopPropagation()}
                              className="break-words rounded-sm font-medium text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
                            >
                              {job.title}
                            </Link>
                            {job.ghostFlagged ? (
                              <div className="mt-1">
                                <GhostLabel score={job.ghostScore} />
                              </div>
                            ) : null}
                          </TableCell>
                          <TableCell
                            className={`${CELL_X} whitespace-normal break-words text-foreground`}
                          >
                            {job.company}
                          </TableCell>
                          <TableCell
                            className={`${CELL_X} whitespace-normal`}
                            onClick={(event) => event.stopPropagation()}
                          >
                            <Select
                              value={job.status}
                              onValueChange={(value) =>
                                void changeStatus(job, value as PostingStatus)
                              }
                              disabled={isBusy}
                            >
                              <SelectTrigger
                                className="h-8 w-full min-w-0 text-xs"
                                aria-label={`Status for ${job.title} at ${job.company}`}
                              >
                                <SelectValue />
                              </SelectTrigger>
                              <SelectContent>
                                {counts.map((entry) => (
                                  <SelectItem
                                    key={entry.status}
                                    value={entry.status}
                                  >
                                    {statusLabel(entry.status)}
                                  </SelectItem>
                                ))}
                              </SelectContent>
                            </Select>
                          </TableCell>
                          <TableCell
                            className={`${CELL_X} whitespace-normal text-muted-foreground tabular-nums`}
                          >
                            <span className="block">
                              {formatDate(job.statusChangedAt) || "—"}
                            </span>
                            <span className="block text-xs">
                              {daysAgoLabel(job.daysSinceChange)}
                            </span>
                          </TableCell>
                          <TableCell
                            className={`${CELL_X} whitespace-normal text-muted-foreground tabular-nums`}
                          >
                            {formatDate(job.shortlistedAt) || "—"}
                          </TableCell>
                          <TableCell
                            className={`${CELL_X} whitespace-normal`}
                            onClick={(event) => event.stopPropagation()}
                          >
                            <div className="flex flex-col gap-2">
                              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                                {job.url ? (
                                  <ExternalLink
                                    href={job.url}
                                    className="text-xs"
                                  >
                                    Posting
                                  </ExternalLink>
                                ) : null}
                                {job.applyUrl ? (
                                  <ExternalLink
                                    href={job.applyUrl}
                                    className="text-xs"
                                  >
                                    Apply
                                  </ExternalLink>
                                ) : null}
                              </div>
                              <div className="flex flex-wrap items-center gap-1">
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  onClick={() =>
                                    openDetail(job.postingId)
                                  }
                                  className="text-muted-foreground hover:text-foreground"
                                >
                                  <PanelRightOpen aria-hidden="true" />
                                  Details
                                </Button>
                                <ConfirmDialog
                                  triggerLabel="Remove from tracker"
                                  triggerAriaLabel={`Remove ${job.title} from tracker`}
                                  triggerDisabled={isBusy}
                                  title={`Remove ${job.title} from the tracker?`}
                                  description="The posting goes back to the postings list, and its tracker history is deleted."
                                  confirmLabel="Remove from tracker"
                                  busy={action === "remove"}
                                  onConfirm={() => removeFromTracker(job)}
                                />
                              </div>
                            </div>
                          </TableCell>
                        </TableRow>
                        {job.suggestNoResponse ? (
                          <TableRow className="hover:bg-transparent">
                            <TableCell
                              colSpan={6}
                              className="whitespace-normal bg-muted/40 px-3 py-2"
                            >
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <p className="text-sm text-foreground">
                                  No response after{" "}
                                  <span className="tabular-nums">
                                    {noResponseDays}
                                  </span>{" "}
                                  days?
                                </p>
                                <div className="flex flex-wrap items-center gap-2">
                                  <Button
                                    variant="secondary"
                                    size="sm"
                                    disabled={isBusy}
                                    onClick={() => void markNoResponse(job)}
                                  >
                                    {action === "mark" ? (
                                      <Loader2
                                        className="animate-spin"
                                        aria-hidden="true"
                                      />
                                    ) : null}
                                    Mark no response
                                  </Button>
                                  <Button
                                    variant="ghost"
                                    size="sm"
                                    disabled={isBusy}
                                    onClick={() =>
                                      void dismissNoResponse(job)
                                    }
                                  >
                                    {action === "dismiss" ? (
                                      <Loader2
                                        className="animate-spin"
                                        aria-hidden="true"
                                      />
                                    ) : null}
                                    Dismiss
                                  </Button>
                                </div>
                              </div>
                            </TableCell>
                          </TableRow>
                        ) : null}
                      </Fragment>
                    );
                  })}
                </TableBody>
              </Table>
            </div>
          )}
        </>
      )}

      <TrackedJobSheet
        state={detailState}
        onClose={closeDetail}
        onRetry={() => {
          if (detailState.status === "loading" || detailState.status === "error") {
            openDetail(detailState.postingId);
          }
        }}
      />
    </div>
  );
}
