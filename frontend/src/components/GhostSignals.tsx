import { Link } from "react-router";

import type { GhostSignal } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

interface GhostSignalsProps {
  signals: GhostSignal[] | null;
  className?: string;
}

/**
 * The signals behind a ghost score: each signal's points and the backend's
 * plain-words detail, plus a link to the earlier posting when one is named.
 */
export function GhostSignals({ signals, className }: GhostSignalsProps) {
  const list = signals ?? [];
  if (list.length === 0) {
    return <p className="text-sm text-muted-foreground">No signals recorded.</p>;
  }

  return (
    <ul className={className ?? "space-y-2"}>
      {list.map((signal, index) => (
        <li
          key={`${signal.kind}-${signal.points}-${signal.at}-${index}`}
          className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm"
        >
          <span className="shrink-0 font-medium tabular-nums text-foreground">
            {signal.points} points
          </span>
          <span className="text-muted-foreground">{signal.detail}</span>
          {signal.relatedPostingId !== 0 ? (
            <Link
              to={`/postings/${signal.relatedPostingId}`}
              className="rounded-sm text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
            >
              View earlier posting
            </Link>
          ) : null}
        </li>
      ))}
    </ul>
  );
}
