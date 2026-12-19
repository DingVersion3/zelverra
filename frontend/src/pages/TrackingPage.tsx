import { useCallback, useEffect, useId, useState } from "react";

import {
  SettingsService,
  type GhostAgeSetting,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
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
const GHOST_AGE_OPTIONS = [30, 60, 90] as const;

/**
 * The Tracking and data settings screen (/settings/tracking): the no-response
 * window, the ghost age threshold, the personal data erase action and the
 * "Remove all my data" action.
 */
export function TrackingPage() {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [days, setDays] = useState(21);
  const [savingDays, setSavingDays] = useState(false);
  const [daysError, setDaysError] = useState<string | null>(null);
  const [ghostAge, setGhostAge] = useState<GhostAgeSetting>({
    days: 60,
    chosen: false,
    tunedDays: 60,
    tuned: false,
  });
  const [savingGhostAge, setSavingGhostAge] = useState(false);
  const [ghostAgeError, setGhostAgeError] = useState<string | null>(null);
  const [removing, setRemoving] = useState(false);

  const noResponseHeadingId = useId();
  const daysInputId = useId();
  const daysHelpId = useId();
  const daysErrorId = useId();
  const ghostAgeHeadingId = useId();
  const ghostAgeInputId = useId();
  const ghostAgeHelpId = useId();
  const ghostAgeErrorId = useId();
  const personalHeadingId = useId();
  const removeHeadingId = useId();

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      const [savedDays, savedGhostAge] = await Promise.all([
        SettingsService.GetNoResponseDays(),
        SettingsService.GetGhostAgeDays(),
      ]);
      setDays(savedDays);
      setDaysError(null);
      setGhostAge(savedGhostAge);
      setGhostAgeError(null);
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

  const handleGhostAgeChange = async (value: string) => {
    const next = value === "auto" ? 0 : Number.parseInt(value, 10);
    if (next !== 0 && !GHOST_AGE_OPTIONS.includes(next as 30 | 60 | 90)) return;
    const current = ghostAge.chosen ? ghostAge.days : 0;
    if (next === current || savingGhostAge) return;
    const previous = ghostAge;
    setGhostAge({
      ...previous,
      days: next === 0 ? previous.tunedDays : next,
      chosen: next !== 0,
    });
    setGhostAgeError(null);
    setSavingGhostAge(true);
    try {
      await SettingsService.SetGhostAgeDays(next);
    } catch (err) {
      setGhostAge(previous);
      setGhostAgeError(cleanError(err));
    } finally {
      setSavingGhostAge(false);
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

      <div className="grid gap-4 md:grid-cols-2">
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
          aria-labelledby={ghostAgeHeadingId}
          className="rounded-lg border border-border p-5"
        >
          <h2
            id={ghostAgeHeadingId}
            className="text-base font-semibold text-foreground"
          >
            Ghost age threshold
          </h2>
          <div className="mt-4 max-w-xs">
            <Label htmlFor={ghostAgeInputId} className="mb-2">
              Threshold
            </Label>
            <Select
              value={ghostAge.chosen ? String(ghostAge.days) : "auto"}
              onValueChange={(value) => void handleGhostAgeChange(value)}
              disabled={savingGhostAge}
            >
              <SelectTrigger
                id={ghostAgeInputId}
                aria-invalid={ghostAgeError ? true : undefined}
                aria-describedby={
                  ghostAgeError
                    ? `${ghostAgeHelpId} ${ghostAgeErrorId}`
                    : ghostAgeHelpId
                }
                aria-busy={savingGhostAge || undefined}
              >
                <SelectValue>
                  {ghostAge.chosen
                    ? `${ghostAge.days} days`
                    : "Let Zelverra choose"}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="auto">
                  Let Zelverra choose ({ghostAge.tunedDays} days)
                </SelectItem>
                {GHOST_AGE_OPTIONS.map((option) => (
                  <SelectItem key={option} value={String(option)}>
                    {option} days
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <p id={ghostAgeHelpId} className="mt-2 text-sm text-muted-foreground">
              {ghostAge.tuned
                ? "Tuned from how long your closed postings stayed open."
                : "60 days until 30 postings have closed; then Zelverra tunes it."}
            </p>
            {ghostAgeError ? (
              <p
                id={ghostAgeErrorId}
                role="alert"
                className="mt-2 text-sm text-destructive-text"
              >
                {ghostAgeError}
              </p>
            ) : null}
          </div>
        </section>
      </div>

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
