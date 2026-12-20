import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router";
import {
  ArrowLeft,
  ArrowRight,
  Check,
  Cloud,
  Loader2,
  SkipForward,
} from "lucide-react";
import { toast } from "sonner";

import {
  FirstRunService,
  FirstRunStep,
  type FirstRunView,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { cn } from "@/lib/utils";
import { ErrorState } from "@/components/ErrorState";
import { PageHeader } from "@/components/PageHeader";
import { SourceFailureBanner } from "@/components/SourceFailureBanner";
import { AlertsSettings } from "@/components/alerts/AlertsSettings";
import { ImportSettings } from "@/components/import/ImportSettings";
import { LocalModelSettings } from "@/components/localmodel/LocalModelSettings";
import { SlotFormDialog } from "@/components/router/SlotFormDialog";
import { RulesSettings } from "@/components/rules/RulesSettings";
import { SourcesSettings } from "@/components/sources/SourcesSettings";
import { Button } from "@/components/ui/button";

interface StepMeta {
  label: string;
  title: string;
  sentence: string;
}

const STEP_META: Partial<Record<FirstRunStep, StepMeta>> = {
  [FirstRunStep.FirstRunRules]: {
    label: "Rules",
    title: "Rules",
    sentence:
      "Choose the job you want; you can change these rules later in Settings under Rules.",
  },
  [FirstRunStep.FirstRunSources]: {
    label: "Sources",
    title: "Sources",
    sentence:
      "Turn on built-in sources and paste any keys they need; you can change them later in Settings under Sources.",
  },
  [FirstRunStep.FirstRunAI]: {
    label: "AI",
    title: "AI",
    sentence:
      "Check what this computer can run and set up a local model or a cloud provider; you can change this later in Settings under Local model and AI providers.",
  },
  [FirstRunStep.FirstRunResume]: {
    label: "Resume import",
    title: "Resume import",
    sentence:
      "Import your resume so Zelverra can read your details; you can import or change files later on the Resume import screen, opened from Fact bank.",
  },
  [FirstRunStep.FirstRunAlerts]: {
    label: "Alerts",
    title: "Alerts",
    sentence:
      "Optionally set up email alerts for new matches; skipping leaves every alert off, and you can change these later in Settings under Alerts.",
  },
};

function stepMeta(step: FirstRunStep): StepMeta {
  return (
    STEP_META[step] ?? {
      label: step || "Setup",
      title: step || "Setup",
      sentence: "Continue setting up Zelverra.",
    }
  );
}

/** The five setup steps in order, with finished and skipped ones marked. */
function ProgressIndicator({ view }: { view: FirstRunView }) {
  const steps = view.steps ?? [];
  const finished = new Set(view.finished ?? []);
  const skipped = new Set(view.skipped ?? []);

  return (
    <nav aria-label="Setup progress">
      <ol className="grid gap-3 sm:grid-cols-5">
        {steps.map((step, index) => {
          const isCurrent = step === view.step;
          const isFinished = finished.has(step);
          const isSkipped = skipped.has(step);
          const meta = stepMeta(step);
          const status = isFinished
            ? "Finished"
            : isSkipped
              ? "Skipped"
              : isCurrent
                ? "In progress"
                : "Not started";
          return (
            <li
              key={step}
              aria-current={isCurrent ? "step" : undefined}
              className={cn(
                "rounded-md border px-3 py-2",
                isCurrent
                  ? "border-primary/50 bg-primary/5"
                  : "border-border bg-card",
              )}
            >
              <div className="flex items-center gap-2">
                <span
                  aria-hidden="true"
                  className={cn(
                    "flex size-6 shrink-0 items-center justify-center rounded-full border text-xs font-semibold tabular-nums",
                    isCurrent
                      ? "border-primary text-primary"
                      : isFinished
                        ? "border-foreground/30 bg-muted text-foreground"
                        : isSkipped
                          ? "border-dashed border-border text-muted-foreground"
                          : "border-border text-muted-foreground",
                  )}
                >
                  {isFinished ? (
                    <Check className="size-3.5" />
                  ) : isSkipped ? (
                    <SkipForward className="size-3.5" />
                  ) : (
                    index + 1
                  )}
                </span>
                <span
                  className={cn(
                    "truncate text-sm font-medium",
                    isCurrent || isFinished
                      ? "text-foreground"
                      : "text-muted-foreground",
                  )}
                >
                  {meta.label}
                </span>
              </div>
              <p className="mt-1 pl-8 text-xs text-muted-foreground">{status}</p>
            </li>
          );
        })}
      </ol>
    </nav>
  );
}

/** The AI step: the local model parts plus a path to add a cloud provider. */
function FirstRunAIStep() {
  const [providerOpen, setProviderOpen] = useState(false);

  return (
    <div className="space-y-6">
      <div className="flex flex-col gap-3 rounded-lg border border-border p-4 sm:flex-row sm:items-center sm:justify-between">
        <div>
          <h3 className="text-sm font-semibold text-foreground">
            Prefer a cloud model?
          </h3>
          <p className="mt-1 text-sm text-muted-foreground">
            Add a cloud provider instead of running a model on this computer.
          </p>
        </div>
        <Button variant="outline" onClick={() => setProviderOpen(true)}>
          <Cloud aria-hidden="true" />
          Use a cloud provider instead
        </Button>
      </div>

      <LocalModelSettings hideProviderLinks />

      <SlotFormDialog
        open={providerOpen}
        onOpenChange={setProviderOpen}
        editing={null}
        onSaved={() => {
          toast.success("Cloud provider added.");
        }}
      />
    </div>
  );
}

function StepBody({ step }: { step: FirstRunStep }) {
  switch (step) {
    case FirstRunStep.FirstRunRules:
      return <RulesSettings />;
    case FirstRunStep.FirstRunSources:
      return <SourcesSettings />;
    case FirstRunStep.FirstRunAI:
      return <FirstRunAIStep />;
    case FirstRunStep.FirstRunResume:
      return <ImportSettings hideProviderLink />;
    case FirstRunStep.FirstRunAlerts:
      return <AlertsSettings />;
    default:
      return (
        <ErrorState
          title="Couldn't show this step"
          message="This setup step isn't available."
        />
      );
  }
}

type PendingAction = "back" | "skip" | "next" | null;

export interface FirstRunSetupProps {
  view: FirstRunView;
  onViewChange: (view: FirstRunView) => void;
  onReload: () => void;
}

/**
 * First-run setup: five steps in order with a progress indicator, shown in
 * place of Home and the sidebar until setup is done. Each step reuses its
 * screen's settings component and its own service.
 */
export function FirstRunSetup({
  view,
  onViewChange,
  onReload,
}: FirstRunSetupProps) {
  const navigate = useNavigate();
  const [action, setAction] = useState<PendingAction>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    setAction(null);
    setActionError(null);
    headingRef.current?.focus();
  }, [view.step]);

  const steps = view.steps ?? [];
  const stepIndex = steps.indexOf(view.step);
  const previousStep = stepIndex > 0 ? steps[stepIndex - 1] : null;
  const meta = stepMeta(view.step);
  const busy = action !== null;
  const stepNumber = stepIndex >= 0 ? stepIndex + 1 : 1;
  const totalSteps = steps.length > 0 ? steps.length : 1;

  const runAction = async (
    kind: Exclude<PendingAction, null>,
    call: () => Promise<FirstRunView>,
  ) => {
    if (busy) return;
    setAction(kind);
    setActionError(null);
    try {
      const next = await call();
      if (next.done) {
        navigate("/", { replace: true });
      }
      onViewChange(next);
    } catch (err) {
      const message = cleanError(err).trim();
      setActionError(message || "Something went wrong. Try again.");
    } finally {
      setAction(null);
    }
  };

  const handleBack = () => {
    if (!previousStep) return;
    void runAction("back", () => FirstRunService.GoBack(previousStep));
  };

  const handleSkip = () => {
    void runAction("skip", () => FirstRunService.SkipStep(view.step));
  };

  const handleNext = () => {
    void runAction("next", () => FirstRunService.FinishStep(view.step));
  };

  if (!view.step || steps.length === 0) {
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-background p-6 text-foreground">
        <ErrorState
          className="w-full max-w-md"
          title="Couldn't show setup"
          message="The setup steps could not be loaded."
          onRetry={onReload}
        />
      </div>
    );
  }

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-background text-foreground">
      <SourceFailureBanner showSourcesLink={false} />
      <div className="flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-5xl px-6 py-8 md:px-8">
          <PageHeader
            title="Set up Zelverra"
            description="Five short steps to get your job search ready. You can skip every step except Rules and change them later in Settings."
          />

          <ProgressIndicator view={view} />

          <section
            aria-labelledby="first-run-step-title"
            className="mt-8"
          >
            <div className="mb-6">
              <p className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                Step {stepNumber} of {totalSteps}
              </p>
              <h2
                id="first-run-step-title"
                ref={headingRef}
                tabIndex={-1}
                className="mt-1 rounded-sm text-base font-semibold text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
              >
                {meta.title}
              </h2>
              <p className="mt-1 text-sm text-muted-foreground">
                {meta.sentence}
              </p>
            </div>

            <StepBody key={view.step} step={view.step} />

            <div className="mt-8 border-t border-border pt-6">
              {actionError ? (
                <p
                  role="alert"
                  className="mb-4 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
                >
                  {actionError}
                </p>
              ) : null}
              <div className="flex flex-wrap items-center justify-between gap-3">
                <Button
                  variant="outline"
                  onClick={handleBack}
                  disabled={busy || !previousStep}
                  aria-busy={action === "back" || undefined}
                >
                  {action === "back" ? (
                    <Loader2 className="animate-spin" aria-hidden="true" />
                  ) : (
                    <ArrowLeft aria-hidden="true" />
                  )}
                  Back
                </Button>

                <div className="flex flex-wrap items-center gap-2">
                  {view.step !== FirstRunStep.FirstRunRules ? (
                    <Button
                      variant="outline"
                      onClick={handleSkip}
                      disabled={busy}
                      aria-busy={action === "skip" || undefined}
                    >
                      {action === "skip" ? (
                        <Loader2 className="animate-spin" aria-hidden="true" />
                      ) : (
                        <SkipForward aria-hidden="true" />
                      )}
                      Skip
                    </Button>
                  ) : null}
                  <Button
                    onClick={handleNext}
                    disabled={busy}
                    aria-busy={action === "next" || undefined}
                  >
                    {action === "next" ? (
                      <Loader2 className="animate-spin" aria-hidden="true" />
                    ) : null}
                    Next
                    <ArrowRight aria-hidden="true" />
                  </Button>
                </div>
              </div>
            </div>
          </section>
        </div>
      </div>
    </div>
  );
}
