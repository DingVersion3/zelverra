import type { FilterSummary } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { postingCount } from "@/lib/rules";

interface RulesSummaryProps {
  summary: FilterSummary;
}

/**
 * How many postings the rules show and hide, and why. Every number comes
 * straight from the backend's FilterSummary.
 */
export function RulesSummary({ summary }: RulesSummaryProps) {
  const reasons: { label: string; count: number }[] = [
    { label: "Company lists", count: summary.byCompany },
    { label: "Title words", count: summary.byTitle },
    { label: "Seniority", count: summary.bySeniority },
    { label: "Work mode and location", count: summary.byWhere },
    { label: "Keywords", count: summary.byKeyword },
    { label: "Review answers", count: summary.byAnswer },
  ];

  return (
    <section
      aria-labelledby="rules-summary-heading"
      className="rounded-lg border border-border p-5"
    >
      <h2 id="rules-summary-heading" className="sr-only">
        Summary
      </h2>
      <p className="text-sm text-foreground" aria-live="polite">
        Your rules show{" "}
        <span className="font-semibold tabular-nums">
          {postingCount(summary.shown)}
        </span>{" "}
        and hide{" "}
        <span className="font-semibold tabular-nums">
          {postingCount(summary.filteredOut)}
        </span>
        .
      </p>
      <dl className="mt-4 grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
        {reasons.map((reason) => (
          <div
            key={reason.label}
            className="rounded-md border border-border px-3 py-2"
          >
            <dt className="text-[13px] text-muted-foreground">{reason.label}</dt>
            <dd className="mt-0.5 text-base font-semibold text-foreground tabular-nums">
              {reason.count}
              <span className="sr-only"> hidden</span>
            </dd>
          </div>
        ))}
      </dl>
      <p className="mt-3 text-[13px] text-muted-foreground">
        Each hidden posting is counted once, under the first rule it fails.
      </p>
    </section>
  );
}
