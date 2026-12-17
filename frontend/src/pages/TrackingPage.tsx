import { useId } from "react";

import { ErasePersonalDataButton } from "@/components/PersonalDataLocked";
import { PageHeader } from "@/components/PageHeader";

/**
 * The Tracking and data settings screen (/settings/tracking). The Personal
 * data section stays reachable when the fact bank is not locked so the user
 * can erase their personal data at any time.
 */
export function TrackingPage() {
  const headingId = useId();
  return (
    <div className="max-w-3xl p-6 md:p-8">
      <PageHeader title="Tracking and data" />
      <section
        aria-labelledby={headingId}
        className="rounded-lg border border-border p-5"
      >
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <h2 id={headingId} className="text-base font-semibold text-foreground">
              Personal data
            </h2>
            <p className="mt-1 text-sm text-muted-foreground">
              Erase your fact bank, imported resumes and cover letters, any
              unsaved draft and your cloud opt-in.
            </p>
          </div>
          <ErasePersonalDataButton triggerSize="sm" />
        </div>
      </section>
    </div>
  );
}
