import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router";
import { Ghost, Leaf, Loader2 } from "lucide-react";
import { toast } from "sonner";

import {
  GhostService,
  type EvergreenPosting,
  type GhostLists,
  type GhostPosting,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { EvergreenLabel, GhostLabel } from "@/components/GhostEvergreenLabels";
import { GhostSignals } from "@/components/GhostSignals";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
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

const titleLinkClass =
  "break-words rounded-sm font-medium text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

function GhostPageSkeleton() {
  return (
    <div
      aria-busy="true"
      aria-label="Loading ghost and evergreen postings"
      className="space-y-8"
    >
      <div className="rounded-lg border border-border p-4">
        <LoadingSkeleton lines={5} />
      </div>
      <div className="rounded-lg border border-border p-4">
        <LoadingSkeleton lines={4} />
      </div>
    </div>
  );
}

function CapNote({ shown, total }: { shown: number; total: number }) {
  if (total <= shown) return null;
  return (
    <p className="text-sm text-muted-foreground tabular-nums">
      Showing {shown} of {total}
    </p>
  );
}

function GhostListTable({
  ghosts,
  unflagging,
  onUnflag,
}: {
  ghosts: GhostPosting[];
  unflagging: Set<number>;
  onUnflag: (posting: GhostPosting) => void;
}) {
  return (
    <div className="rounded-lg border border-border">
      <Table>
        <TableHeader>
          <TableRow className="hover:bg-transparent">
            <TableHead className="w-[28%] whitespace-normal">Posting</TableHead>
            <TableHead className="w-[14%] whitespace-normal">Score</TableHead>
            <TableHead className="w-[42%] whitespace-normal">Signals</TableHead>
            <TableHead className="w-[16%] whitespace-normal">Action</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {ghosts.map((posting) => {
            const busy = unflagging.has(posting.summary.id);
            return (
              <TableRow key={posting.summary.id} className="align-top">
                <TableCell className="whitespace-normal">
                  <Link
                    to={`/postings/${posting.summary.id}`}
                    className={titleLinkClass}
                  >
                    {posting.summary.title}
                  </Link>
                  <p className="mt-0.5 break-words text-sm text-muted-foreground">
                    {posting.summary.company}
                  </p>
                </TableCell>
                <TableCell className="whitespace-normal">
                  <GhostLabel score={posting.ghost.score} />
                </TableCell>
                <TableCell className="whitespace-normal">
                  <GhostSignals signals={posting.ghost.signals} />
                </TableCell>
                <TableCell className="whitespace-normal">
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={busy}
                    onClick={() => onUnflag(posting)}
                  >
                    {busy ? (
                      <Loader2 className="animate-spin" aria-hidden="true" />
                    ) : null}
                    Un-flag
                  </Button>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </div>
  );
}

function EvergreenListTable({
  evergreen,
}: {
  evergreen: EvergreenPosting[];
}) {
  return (
    <div className="rounded-lg border border-border">
      <Table>
        <TableHeader>
          <TableRow className="hover:bg-transparent">
            <TableHead className="w-[34%] whitespace-normal">Posting</TableHead>
            <TableHead className="w-[16%] whitespace-normal">Label</TableHead>
            <TableHead className="w-[50%] whitespace-normal">
              Matched phrases
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {evergreen.map((posting) => (
            <TableRow key={posting.summary.id} className="align-top">
              <TableCell className="whitespace-normal">
                <Link
                  to={`/postings/${posting.summary.id}`}
                  className={titleLinkClass}
                >
                  {posting.summary.title}
                </Link>
                <p className="mt-0.5 break-words text-sm text-muted-foreground">
                  {posting.summary.company}
                </p>
              </TableCell>
              <TableCell className="whitespace-normal">
                <EvergreenLabel />
              </TableCell>
              <TableCell className="whitespace-normal">
                {(posting.evergreen.phrases ?? []).length === 0 ? (
                  <span className="text-sm text-muted-foreground">
                    No phrases recorded.
                  </span>
                ) : (
                  <ul className="flex flex-wrap gap-1.5">
                    {(posting.evergreen.phrases ?? []).map((phrase) => (
                      <li key={phrase}>
                        <span className="inline-block rounded-md bg-muted px-2 py-0.5 text-xs text-foreground">
                          {phrase}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}

export function GhostPage() {
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [lists, setLists] = useState<GhostLists | null>(null);
  const [unflagging, setUnflagging] = useState<Set<number>>(() => new Set());

  const load = useCallback(async (opts?: { silent?: boolean }) => {
    const silent = opts?.silent ?? false;
    if (!silent) setLoadState({ status: "loading" });
    try {
      const result = await GhostService.GetGhostLists();
      setLists({
        ghosts: result.ghosts ?? [],
        ghostTotal: result.ghostTotal,
        evergreen: result.evergreen ?? [],
        evergreenTotal: result.evergreenTotal,
        ageDays: result.ageDays,
      });
      setLoadState({ status: "ready" });
    } catch {
      if (silent) {
        toast.error("Couldn't refresh ghost and evergreen postings.");
      } else {
        setLoadState({ status: "error" });
      }
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const handleUnflag = async (posting: GhostPosting) => {
    const id = posting.summary.id;
    setUnflagging((prev) => new Set(prev).add(id));
    try {
      const updated = await GhostService.Unflag(id);
      setLists((prev) =>
        prev
          ? {
              ...prev,
              ghosts: (prev.ghosts ?? []).filter(
                (item) => item.summary.id !== id,
              ),
            }
          : prev,
      );
      toast.success(`${updated.summary.title} is back in Postings.`);
      void load({ silent: true });
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setUnflagging((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }
  };

  const ghosts = lists?.ghosts ?? [];
  const ghostTotal = lists?.ghostTotal ?? 0;
  const evergreen = lists?.evergreen ?? [];
  const evergreenTotal = lists?.evergreenTotal ?? 0;
  const ageDays = lists?.ageDays ?? 0;

  return (
    <div className="p-6 md:p-8">
      <PageHeader
        title="Ghost and evergreen"
        description="Postings flagged as possible ghost jobs, and evergreen postings that stay listed."
      />

      {loadState.status === "loading" && lists === null ? (
        <GhostPageSkeleton />
      ) : loadState.status === "error" && lists === null ? (
        <ErrorState
          title="Couldn't load ghost and evergreen postings"
          message="Something went wrong reading the ghost and evergreen lists. Try again."
          onRetry={() => void load()}
        />
      ) : (
        <div className="space-y-8">
          <section aria-labelledby="ghost-list-heading" className="space-y-3">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <h2
                id="ghost-list-heading"
                className="text-base font-semibold text-foreground"
              >
                Ghost jobs
              </h2>
              <p className="text-sm text-muted-foreground">
                Current age threshold:{" "}
                <span className="font-medium tabular-nums text-foreground">
                  {ageDays} {ageDays === 1 ? "day" : "days"}
                </span>
              </p>
            </div>
            {ghosts.length === 0 ? (
              <EmptyState
                icon={Ghost}
                title="Nothing has been flagged as a ghost job"
              />
            ) : (
              <>
                <GhostListTable
                  ghosts={ghosts}
                  unflagging={unflagging}
                  onUnflag={(posting) => void handleUnflag(posting)}
                />
                <CapNote shown={ghosts.length} total={ghostTotal} />
              </>
            )}
          </section>

          <section aria-labelledby="evergreen-list-heading" className="space-y-3">
            <h2
              id="evergreen-list-heading"
              className="text-base font-semibold text-foreground"
            >
              Evergreen postings
            </h2>
            {evergreen.length === 0 ? (
              <EmptyState
                icon={Leaf}
                title="No evergreen postings found"
              />
            ) : (
              <>
                <EvergreenListTable evergreen={evergreen} />
                <CapNote shown={evergreen.length} total={evergreenTotal} />
              </>
            )}
          </section>
        </div>
      )}
    </div>
  );
}
