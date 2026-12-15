import { Link } from "react-router";
import { EyeOff } from "lucide-react";

import { FilterSettings } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";

interface HiddenByRulesNoticeProps {
  /** The backend's settings screen for this reason; "" means no link. */
  settings: FilterSettings;
  /** The backend's plain-words reason; the notice shows nothing when empty. */
  reason: string;
}

const SETTINGS_LINKS: Partial<Record<FilterSettings, { to: string; label: string }>> = {
  [FilterSettings.FilterSettingsRules]: { to: "/settings/rules", label: "Edit rules" },
  [FilterSettings.FilterSettingsCompanies]: {
    to: "/settings/companies",
    label: "Edit companies",
  },
};

/**
 * Says near the top of Posting detail why the user's rules hide this posting,
 * linking to the settings screen the backend names for it.
 */
export function HiddenByRulesNotice({ settings, reason }: HiddenByRulesNoticeProps) {
  if (!reason) return null;
  const link = SETTINGS_LINKS[settings];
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
        {link ? (
          <Link
            to={link.to}
            className="rounded-sm font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
          >
            {link.label}
          </Link>
        ) : null}
      </div>
    </div>
  );
}
