import { History } from "lucide-react";

import type { TrackedJobDetail } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { formatDate } from "@/lib/postings";
import { CopyPanel } from "@/components/postings/CopyPanel";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { GhostLabel } from "@/components/GhostEvergreenLabels";
import { StatusChip } from "@/components/StatusChip";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

export type TrackedJobSheetState =
  | { status: "closed" }
  | { status: "loading"; postingId: number }
  | { status: "error"; postingId: number }
  | { status: "ready"; detail: TrackedJobDetail };

interface TrackedJobSheetProps {
  state: TrackedJobSheetState;
  onClose: () => void;
  onRetry: () => void;
}

/**
 * The tracker's job detail side sheet: the posting snapshot as it was when
 * shortlisted, the status history oldest first, and the shared copy panel
 * beside it. Loaded from GetTrackedJob when a row is opened.
 */
export function TrackedJobSheet({
  state,
  onClose,
  onRetry,
}: TrackedJobSheetProps) {
  const open = state.status !== "closed";
  const detail = state.status === "ready" ? state.detail : null;

  const title = detail?.job.title ?? "Job details";
  const description =
    detail !== null
      ? detail.job.company
      : state.status === "loading"
        ? "Loading job details…"
        : state.status === "error"
          ? "This job could not be loaded."
          : "";

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent className="fixed inset-y-0 right-0 left-auto top-0 h-full w-full max-w-[calc(100%-1rem)] translate-x-0 translate-y-0 content-start gap-4 overflow-y-auto rounded-none rounded-l-lg border-y-0 border-r-0 border-l border-border p-6 shadow-lg sm:max-w-4xl">
        <DialogHeader className="pr-8">
          <DialogTitle className="flex flex-wrap items-center gap-2">
            <span className="break-words">{title}</span>
            {detail ? <StatusChip status={detail.job.status} /> : null}
            {detail?.job.ghostFlagged ? (
              <GhostLabel score={detail.job.ghostScore} />
            ) : null}
            {detail?.job.closed ? <Badge variant="muted">Closed</Badge> : null}
          </DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>

        {state.status === "loading" ? (
          <LoadingSkeleton lines={6} />
        ) : state.status === "error" ? (
          <ErrorState
            title="Couldn't open this job"
            message="It may have been removed from the tracker."
            onRetry={onRetry}
          />
        ) : state.status === "ready" ? (
          <div className="grid gap-6 md:grid-cols-[minmax(0,1fr)_18rem]">
            <div className="min-w-0 space-y-6">
              <section className="space-y-3">
                <h2 className="text-base font-semibold text-foreground">
                  Snapshot
                </h2>
                <div className="space-y-3 rounded-lg border border-border p-4">
                  <div className="space-y-1">
                    <h3 className="break-words text-sm font-semibold text-foreground">
                      {state.detail.snapshot.title}
                    </h3>
                    <p className="text-xs text-muted-foreground">
                      Saved when shortlisted ·{" "}
                      {formatDate(state.detail.snapshot.seenAt) ||
                        "date unknown"}
                    </p>
                  </div>
                  <div className="max-h-[50vh] overflow-y-auto rounded-md border border-border bg-muted/30 p-3">
                    <div className="whitespace-pre-wrap text-sm leading-relaxed text-foreground">
                      {state.detail.snapshot.description ||
                        "No text was saved with this job."}
                    </div>
                  </div>
                </div>
              </section>

              <section className="space-y-3">
                <h2 className="flex items-center gap-2 text-base font-semibold text-foreground">
                  <History
                    className="size-4 text-muted-foreground"
                    aria-hidden="true"
                  />
                  Status history
                </h2>
                {(state.detail.history ?? []).length === 0 ? (
                  <p className="text-sm text-muted-foreground">
                    No status changes yet.
                  </p>
                ) : (
                  <ol className="divide-y divide-border rounded-lg border border-border">
                    {(state.detail.history ?? []).map((change, index) => (
                      <li
                        key={`${change.status}-${change.at}-${index}`}
                        className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-sm"
                      >
                        <StatusChip status={change.status} />
                        <span className="text-muted-foreground tabular-nums">
                          {formatDate(change.at) || "—"}
                        </span>
                      </li>
                    ))}
                  </ol>
                )}
              </section>
            </div>

            <aside
              aria-label="Copy panel"
              className="min-w-0 md:sticky md:top-0 md:self-start"
            >
              <CopyPanel />
            </aside>
          </div>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}
