import { useCallback, useEffect, useId, useState } from "react";

import { SettingsService } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErasePersonalDataButton } from "@/components/PersonalDataLocked";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { cleanError } from "@/lib/errors";

type LoadState = "loading" | "error" | "ready";

const MIN_NO_RESPONSE_DAYS = 14;
const MAX_NO_RESPONSE_DAYS = 30;
const DAY_OPTIONS = Array.from(
  { length: MAX_NO_RESPONSE_DAYS - MIN_NO_RESPONSE_DAYS + 1 },
  (_, index) => MIN_NO_RESPONSE_DAYS + index,
);

/**
 * The Tracking and data settings screen (/settings/tracking): the no-response
 * window, the personal data erase action and the "Remove all my data" action.
 */
export function TrackingPage() {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [days, setDays] = useState(21);
  const [savingDays, setSavingDays] = useState(false);
  const [daysError, setDaysError] = useState<string | null>(null);
  const [removing, setRemoving] = useState(false);

  const noResponseHeadingId = useId();
  const daysInputId = useId();
  const daysHelpId = useId();
  const daysErrorId = useId();
  const personalHeadingId = useId();
  const removeHeadingId = useId();

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      const saved = await SettingsService.GetNoResponseDays();
      setDays(saved);
      setDaysError(null);
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const handleDaysChange = async (value: string) => {
    const next = Number.parseInt(value, 10);
    if (!Number.isFinite(next) || next === days || savingDays) return;
    const previous = days;
    setDays(next);
    setDaysError(null);
    setSavingDays(true);
    try {
      await SettingsService.SetNoResponseDays(next);
    } catch (err) {
      setDays(previous);
      setDaysError(cleanError(err));
    } finally {
      setSavingDays(false);
    }
  };

  const handleRemoveAll = async () => {
    if (removing) return;
    setRemoving(true);
    try {
      await SettingsService.RemoveAllData();
      window.history.replaceState(null, "", "#/");
      window.location.reload();
    } finally {
      setRemoving(false);
    }
  };

  const header = <PageHeader title="Tracking and data" />;

  if (loadState === "loading") {
    return (
      <div className="max-w-3xl p-6 md:p-8">
        {header}
        <LoadingSkeleton lines={4} />
      </div>
    );
  }

  if (loadState === "error") {
    return (
      <div className="max-w-3xl p-6 md:p-8">
        {header}
        <ErrorState
          title="Couldn't load tracking settings"
          message="Something went wrong reading your settings. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  return (
    <div className="max-w-3xl space-y-8 p-6 md:p-8">
      {header}

      <section
        aria-labelledby={noResponseHeadingId}
        className="rounded-lg border border-border p-5"
      >
        <h2
          id={noResponseHeadingId}
          className="text-base font-semibold text-foreground"
        >
          No-response window
        </h2>
        <div className="mt-4 max-w-xs">
          <Label htmlFor={daysInputId} className="mb-2">
            Days
          </Label>
          <Select
            value={String(days)}
            onValueChange={(value) => void handleDaysChange(value)}
            disabled={savingDays}
          >
            <SelectTrigger
              id={daysInputId}
              aria-invalid={daysError ? true : undefined}
              aria-describedby={daysError ? `${daysHelpId} ${daysErrorId}` : daysHelpId}
              aria-busy={savingDays || undefined}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {DAY_OPTIONS.map((option) => (
                <SelectItem key={option} value={String(option)}>
                  {option} days
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <p id={daysHelpId} className="mt-2 text-sm text-muted-foreground">
            The tracker suggests no response after this many days with nothing
            logged.
          </p>
          {daysError ? (
            <p id={daysErrorId} role="alert" className="mt-2 text-sm text-destructive-text">
              {daysError}
            </p>
          ) : null}
        </div>
      </section>

      <section
        aria-labelledby={personalHeadingId}
        className="rounded-lg border border-border p-5"
      >
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <h2
              id={personalHeadingId}
              className="text-base font-semibold text-foreground"
            >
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

      <section
        aria-labelledby={removeHeadingId}
        className="rounded-lg border border-destructive/30 p-5"
      >
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0">
            <h2 id={removeHeadingId} className="text-base font-semibold text-foreground">
              Remove all my data
            </h2>
            <p className="mt-1 text-sm text-muted-foreground">
              Delete everything Zelverra stores on this computer: every posting,
              rule, source, AI provider and key, setting, and personal file. This
              cannot be undone.
            </p>
          </div>
          <ConfirmDialog
            triggerLabel="Remove all my data"
            triggerVariant="destructive"
            triggerSize="default"
            triggerDisabled={removing}
            title="Remove all my data?"
            description="This deletes every posting, rule, source, AI provider and key, setting, and personal file on this computer. It cannot be undone."
            confirmLabel="Remove all my data"
            busy={removing}
            onConfirm={handleRemoveAll}
          />
        </div>
      </section>
    </div>
  );
}
