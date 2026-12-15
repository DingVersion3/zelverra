import { Link } from "react-router";
import { EyeOff } from "lucide-react";

import { CompanyTier } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { filterReasonTarget } from "@/lib/postings";

interface HiddenByRulesNoticeProps {
  tier: CompanyTier;
  /** The backend's plain-words reason; the notice shows nothing when empty. */
  reason: string;
}

/**
 * Says near the top of Posting detail why the user's rules hide this posting,
 * linking to the screen where that rule lives: Companies for a company
 * choice, Rules for everything else.
 */
export function HiddenByRulesNotice({ tier, reason }: HiddenByRulesNoticeProps) {
  if (!reason) return null;
  const target = filterReasonTarget(tier, reason);
  const linkLabel =
    target === "/settings/companies" ? "Edit companies" : "Edit rules";
  return (
    <div className="flex items-start gap-3 rounded-lg border border-border bg-muted/50 px-4 py-3 text-sm">
      <EyeOff
        className="mt-0.5 size-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <div className="flex flex-1 flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <p className="text-foreground">
          <span className="font-medium">Hidden by your rules:</span> {reason}
        </p>
        <Link
          to={target}
          className="rounded-sm font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
        >
          {linkLabel}
        </Link>
      </div>
    </div>
  );
}
