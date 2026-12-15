import type { FilterSummary } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";

function Count({ value }: { value: number }) {
  return (
    <span className="font-semibold text-foreground tabular-nums">
      {value.toLocaleString()}
    </span>
  );
}

/**
 * How many open postings show, and how many the company choices hide. The
 * numbers come straight from the backend's FilterSummary; it is a live
 * region so screen readers hear the new counts after each change.
 */
export function CompanySummary({ summary }: { summary: FilterSummary }) {
  return (
    <p
      role="status"
      className="rounded-lg border border-border px-4 py-3 text-sm text-muted-foreground"
    >
      <Count value={summary.shown} />{" "}
      {summary.shown === 1 ? "posting shows" : "postings show"}.{" "}
      <Count value={summary.byCompany} />{" "}
      {summary.byCompany === 1 ? "is" : "are"} hidden by your company choices.
    </p>
  );
}
