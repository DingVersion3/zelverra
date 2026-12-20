import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { Link } from "react-router";
import {
  Check,
  Cpu,
  Download,
  HardDrive,
  Loader2,
  Power,
  RotateCcw,
  TriangleAlert,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  LocalModelService,
  LocalModelState,
  LocalTier,
  OllamaSource,
  type Hardware,
  type LocalModelView,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { LocalmodelChanged } from "../../../bindings/events";
import { cleanError } from "@/lib/errors";
import {
  formatBytes,
  gpuKindLabel,
  ollamaSourceLabel,
  progressPercent,
  tierDescription,
  tierLabel,
} from "@/lib/localmodel";
import { formatDate } from "@/lib/postings";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Progress } from "@/components/ui/progress";

type LoadState = "loading" | "error" | "ready";

type Action =
  | "turn-on"
  | "approve"
  | "cancel"
  | "recheck"
  | "remove"
  | "turn-off"
  | null;

const linkClass =
  "rounded-sm font-medium text-primary underline underline-offset-4 hover:opacity-80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

function Section({
  title,
  action,
  children,
  headingRef,
}: {
  title: string;
  action?: ReactNode;
  children: ReactNode;
  headingRef?: RefObject<HTMLHeadingElement | null>;
}) {
  const headingId = useId();
  return (
    <section
      aria-labelledby={headingId}
      className="rounded-lg border border-border p-5"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <h2
          id={headingId}
          ref={headingRef}
          tabIndex={headingRef ? -1 : undefined}
          className="text-base font-semibold text-foreground focus:outline-none"
        >
          {title}
        </h2>
        {action}
      </div>
      <div className="mt-4">{children}</div>
    </section>
  );
}

function HardwareDetails({ hardware }: { hardware: Hardware }) {
  const gpus = hardware.gpus ?? [];
  const checkedAt = formatDate(hardware.checkedAt) || hardware.checkedAt;
  return (
    <dl className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
      <div>
        <dt className="text-muted-foreground">Memory</dt>
        <dd className="mt-0.5 font-medium text-foreground">
          {formatBytes(hardware.ramBytes)}
        </dd>
      </div>
      <div>
        <dt className="text-muted-foreground">Processor</dt>
        <dd className="mt-0.5 break-words font-medium text-foreground">
          {hardware.cpuName || "Unknown"}
        </dd>
      </div>
      <div>
        <dt className="text-muted-foreground">Cores</dt>
        <dd className="mt-0.5 font-medium text-foreground tabular-nums">
          {hardware.cpuCores > 0 ? hardware.cpuCores : "Unknown"}
        </dd>
      </div>
      <div>
        <dt className="text-muted-foreground">Free disk space</dt>
        <dd className="mt-0.5 font-medium text-foreground">
          {formatBytes(hardware.freeDiskBytes)}
        </dd>
      </div>
      <div className="sm:col-span-2">
        <dt className="text-muted-foreground">GPU memory</dt>
        <dd className="mt-1 font-medium text-foreground">
          {gpus.length === 0 ? (
            <span className="font-normal text-muted-foreground">
              None found
            </span>
          ) : (
            <ul className="space-y-1 font-normal">
              {gpus.map((gpu, index) => (
                <li key={`${gpu.name}-${index}`} className="break-words">
                  <span className="font-medium text-foreground">
                    {gpu.name || "GPU"}
                  </span>{" "}
                  <span className="text-muted-foreground">
                    ({gpuKindLabel(gpu.kind)})
                  </span>
                  {" · "}
                  <span className="tabular-nums">
                    {gpu.memoryBytes > 0
                      ? formatBytes(gpu.memoryBytes)
                      : "Memory unknown"}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </dd>
      </div>
      {checkedAt ? (
        <div className="sm:col-span-2">
          <dt className="sr-only">Last checked</dt>
          <dd className="text-xs text-muted-foreground">
            Checked{" "}
            <time dateTime={hardware.checkedAt || undefined}>{checkedAt}</time>
          </dd>
        </div>
      ) : null}
    </dl>
  );
}

function TierAndModel({ view }: { view: LocalModelView }) {
  const displayLabel = view.model.label || view.model.name;
  const hasModel = Boolean(displayLabel);
  const modelName =
    view.model.name && view.model.name !== displayLabel
      ? view.model.name
      : "";
  const variant =
    view.tier === LocalTier.LocalTierBelowMinimum
      ? "destructive"
      : view.tier === LocalTier.LocalTierStandard
        ? "success"
        : "secondary";

  return (
    <div>
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant={variant}>{tierLabel(view.tier)}</Badge>
      </div>
      <p className="mt-2 text-sm text-muted-foreground">
        {tierDescription(view.tier)}
      </p>
      {hasModel ? (
        <dl className="mt-4 space-y-3 text-sm">
          <div>
            <dt className="text-muted-foreground">Model</dt>
            <dd className="mt-0.5 font-medium text-foreground">
              {displayLabel}
              {modelName ? (
                <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                  ({modelName})
                </span>
              ) : null}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">Download size</dt>
            <dd className="mt-0.5 font-medium text-foreground tabular-nums">
              {formatBytes(view.model.sizeBytes)}
            </dd>
          </div>
          <div>
            <dt className="text-muted-foreground">Runs on</dt>
            <dd className="mt-0.5 font-medium text-foreground">
              {view.model.onGpu ? "GPU" : "Processor"}
            </dd>
          </div>
        </dl>
      ) : (
        <p className="mt-4 text-sm text-muted-foreground">
          No model is matched to this computer.
        </p>
      )}
    </div>
  );
}

function OllamaDetails({ view }: { view: LocalModelView }) {
  const { ollama } = view;
  let note: string;
  if (ollama.source === OllamaSource.OllamaSourceExisting) {
    note = "Zelverra only adds and removes its own model in your Ollama.";
  } else if (ollama.source === OllamaSource.OllamaSourcePrivate) {
    note =
      "Zelverra's private copy runs only while Zelverra runs. Removing the local model deletes it.";
  } else {
    note =
      ollama.downloadBytes > 0
        ? `Ollama isn't installed or running yet. Zelverra can download its own private copy (${formatBytes(ollama.downloadBytes)}).`
        : "Ollama isn't installed or running yet.";
  }

  return (
    <div>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-medium text-foreground">
          {ollamaSourceLabel(ollama.source)}
        </span>
        {ollama.source !== OllamaSource.OllamaSourceNone && ollama.version ? (
          <Badge
            variant="muted"
            className="max-w-full truncate"
            title={`Version ${ollama.version}`}
          >
            Version {ollama.version}
          </Badge>
        ) : null}
        {ollama.source !== OllamaSource.OllamaSourceNone ? (
          <Badge variant={ollama.running ? "success" : "muted"}>
            {ollama.running ? "Running" : "Not running"}
          </Badge>
        ) : null}
      </div>
      <p className="mt-2 text-sm text-muted-foreground">{note}</p>
    </div>
  );
}

function DownloadProgress({
  label,
  description,
  doneBytes,
  totalBytes,
  ariaLabel,
  cancelling,
  onCancel,
}: {
  label: string;
  description: string;
  doneBytes: number;
  totalBytes: number;
  ariaLabel: string;
  cancelling: boolean;
  onCancel: () => void;
}) {
  const hasTotal = Number.isFinite(totalBytes) && totalBytes > 0;
  const percent = hasTotal ? progressPercent(doneBytes, totalBytes) : null;
  const doneText = formatBytes(doneBytes);
  const totalText = hasTotal ? formatBytes(totalBytes) : null;
  return (
    <div>
      <p className="flex items-center gap-2 text-sm font-medium text-foreground">
        <Download className="size-4" aria-hidden="true" />
        {label}
      </p>
      <p className="mt-1 text-sm text-muted-foreground">{description}</p>
      <div className="mt-4 max-w-md space-y-2">
        <Progress
          value={hasTotal ? (percent ?? undefined) : undefined}
          aria-label={ariaLabel}
          aria-valuetext={
            hasTotal && totalText ? `${doneText} of ${totalText}` : doneText
          }
        />
        <div className="flex items-center justify-between gap-4 text-sm text-muted-foreground">
          <span className="tabular-nums">
            {hasTotal && totalText ? `${doneText} of ${totalText}` : doneText}
          </span>
          {percent !== null ? (
            <span className="tabular-nums">{percent}%</span>
          ) : null}
        </div>
      </div>
      <div className="mt-4">
        <Button
          variant="outline"
          onClick={onCancel}
          disabled={cancelling}
          aria-busy={cancelling || undefined}
        >
          {cancelling ? (
            <Loader2 className="animate-spin" aria-hidden="true" />
          ) : (
            <X aria-hidden="true" />
          )}
          Cancel
        </Button>
      </div>
    </div>
  );
}

/**
 * The Local model settings content: the hardware check, the tier and matched
 * model, where Ollama comes from, and turning the model on, approving Ollama,
 * watching downloads, cancelling and removing it. Used on the Local model
 * screen and in first-run setup. Pass `header` to wrap it as a full page.
 * `hideProviderLinks` hides links to the AI providers settings screen, which
 * first-run setup replaces with its own cloud-provider path.
 */
export function LocalModelSettings({
  header,
  hideProviderLinks = false,
}: {
  header?: ReactNode;
  hideProviderLinks?: boolean;
}) {
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [view, setView] = useState<LocalModelView | null>(null);
  const [action, setAction] = useState<Action>(null);
  const [approvalError, setApprovalError] = useState<string | null>(null);
  const approvalCancelRef = useRef<HTMLButtonElement | null>(null);
  const statusHeadingRef = useRef<HTMLHeadingElement | null>(null);

  // Every event is newer than any in-flight initial load or action reply.
  const eventVersion = useRef(0);

  const load = useCallback(async () => {
    setLoadState("loading");
    const version = eventVersion.current;
    try {
      const result = await LocalModelService.GetLocalModel();
      if (eventVersion.current === version) setView(result);
      setLoadState("ready");
    } catch {
      if (eventVersion.current === version) {
        setLoadState("error");
      } else {
        setLoadState("ready");
      }
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // The backend sends the whole view on every state or progress change.
  useEffect(() => {
    const off = Events.On(LocalmodelChanged, (event) => {
      const data = event.data as LocalModelView | undefined;
      if (!data || !data.hardware) return;
      eventVersion.current += 1;
      setView(data);
      setLoadState("ready");
    });
    return off;
  }, []);

  const handleTurnOn = async (approveOllama: boolean) => {
    const version = eventVersion.current;
    setApprovalError(null);
    setAction(approveOllama ? "approve" : "turn-on");
    let succeeded = false;
    try {
      const updated = await LocalModelService.TurnOn(approveOllama);
      if (eventVersion.current === version) setView(updated);
      succeeded = true;
    } catch (err) {
      const message = cleanError(err);
      if (approveOllama) {
        setApprovalError(message);
      } else {
        toast.error(message);
      }
    } finally {
      setAction(null);
      if (succeeded) statusHeadingRef.current?.focus();
    }
  };

  const handleCancel = async () => {
    const version = eventVersion.current;
    setAction("cancel");
    let succeeded = false;
    try {
      const updated = await LocalModelService.CancelInstall();
      setApprovalError(null);
      if (eventVersion.current === version) setView(updated);
      succeeded = true;
    } catch (err) {
      const message = cleanError(err);
      setApprovalError(message);
      toast.error(message);
    } finally {
      setAction(null);
      if (succeeded) statusHeadingRef.current?.focus();
    }
  };

  const handleTurnOff = async () => {
    const version = eventVersion.current;
    setAction("turn-off");
    try {
      const updated = await LocalModelService.CancelInstall();
      setApprovalError(null);
      if (eventVersion.current === version) setView(updated);
    } catch (err) {
      const message = cleanError(err);
      setApprovalError(message);
      toast.error(message);
    } finally {
      setAction(null);
      statusHeadingRef.current?.focus();
    }
  };

  const handleRecheck = async () => {
    const version = eventVersion.current;
    setAction("recheck");
    try {
      const updated = await LocalModelService.RecheckHardware();
      if (eventVersion.current === version) setView(updated);
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setAction(null);
    }
  };

  const handleRemove = async () => {
    if (!view) return;
    const version = eventVersion.current;
    const label = view.model.label || view.model.name;
    setAction("remove");
    try {
      const updated = await LocalModelService.Remove();
      if (eventVersion.current === version) setView(updated);
      toast.success(`${label} removed.`);
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setAction(null);
      statusHeadingRef.current?.focus();
    }
  };

  if (loadState === "loading") {
    const content = <LoadingSkeleton lines={6} className="max-w-3xl" />;
    return header ? (
      <div className="p-6 md:p-8">
        {header}
        {content}
      </div>
    ) : (
      content
    );
  }

  if (loadState === "error" || !view) {
    const content = (
      <ErrorState
        title="Couldn't load the local model"
        message="Something went wrong reading your local model status. Try again."
        onRetry={() => void load()}
      />
    );
    return header ? (
      <div className="p-6 md:p-8">
        {header}
        {content}
      </div>
    ) : (
      content
    );
  }

  const belowMinimum = view.tier === LocalTier.LocalTierBelowMinimum;
  const modelLabel = view.model.label || view.model.name || "the local model";
  const modelName =
    view.model.name && view.model.name !== modelLabel ? view.model.name : "";
  const shortfalls = view.shortfalls ?? [];
  const shortfallList =
    shortfalls.length > 0 ? (
      <ul className="mt-2 list-disc space-y-1 pl-5">
        {shortfalls.map((shortfall, index) => (
          <li key={`${shortfall.part}-${index}`}>{shortfall.message}</li>
        ))}
      </ul>
    ) : null;
  const busy = action !== null;
  const approvalOpen =
    view.state === LocalModelState.LocalModelNeedsApproval;
  const recheckDisabled =
    busy ||
    view.state === LocalModelState.LocalModelDownloadingOllama ||
    view.state === LocalModelState.LocalModelDownloadingModel ||
    view.state === LocalModelState.LocalModelRemoving;

  const handleApprovalOpenChange = (open: boolean) => {
    if (
      !open &&
      approvalOpen &&
      action === null &&
      view.state === LocalModelState.LocalModelNeedsApproval
    ) {
      void handleCancel();
    }
  };

  let status: ReactNode;

  if (view.state === LocalModelState.LocalModelOff) {
    status = belowMinimum ? (
      <div>
        <Alert variant="destructive">
          <TriangleAlert aria-hidden="true" />
          <AlertTitle>Local models are off</AlertTitle>
          <AlertDescription>
            <p>This computer is below the minimum for local models.</p>
            {shortfallList}
            <p className="mt-2">
              Zelverra uses free cloud models instead.
              {!hideProviderLinks ? (
                <>
                  {" "}
                  <Link to="/settings/ai-providers" className={linkClass}>
                    Go to AI providers
                  </Link>
                </>
              ) : null}
            </p>
          </AlertDescription>
        </Alert>
        <div className="mt-4">
          <Button disabled>
            <Power aria-hidden="true" />
            Turn on local models
          </Button>
        </div>
      </div>
    ) : (
      <div>
        <p className="text-sm text-muted-foreground">
          {view.ollama.source === OllamaSource.OllamaSourceExisting
            ? `Turn on local models to download ${modelLabel} into your own Ollama.`
            : `Turn on local models to download ${modelLabel}.${
                view.ollama.source === OllamaSource.OllamaSourceNone
                  ? " Zelverra will ask before downloading Ollama."
                  : ""
              }`}
        </p>
        <div className="mt-4">
          <Button
            onClick={() => void handleTurnOn(false)}
            disabled={busy}
            aria-busy={action === "turn-on" || undefined}
          >
            {action === "turn-on" ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : (
              <Power aria-hidden="true" />
            )}
            Turn on local models
          </Button>
        </div>
      </div>
    );
  } else if (view.state === LocalModelState.LocalModelNeedsApproval) {
    status = (
      <p className="text-sm text-muted-foreground">
        Waiting for your approval to install Ollama.
      </p>
    );
  } else if (view.state === LocalModelState.LocalModelDownloadingOllama) {
    const totalBytes = view.progress.totalBytes || view.ollama.downloadBytes;
    status = (
      <DownloadProgress
        label="Downloading Ollama…"
        description="Downloading and checking Zelverra's private copy of Ollama."
        doneBytes={view.progress.doneBytes}
        totalBytes={totalBytes}
        ariaLabel="Ollama download progress"
        cancelling={action === "cancel"}
        onCancel={() => void handleCancel()}
      />
    );
  } else if (view.state === LocalModelState.LocalModelDownloadingModel) {
    const totalBytes = view.progress.totalBytes || view.model.sizeBytes;
    const into =
      view.ollama.source === OllamaSource.OllamaSourcePrivate
        ? "Zelverra's private Ollama"
        : "your Ollama";
    status = (
      <DownloadProgress
        label={`Downloading ${modelLabel}…`}
        description={`Downloading the model into ${into}.`}
        doneBytes={view.progress.doneBytes}
        totalBytes={totalBytes}
        ariaLabel={`${modelLabel} download progress`}
        cancelling={action === "cancel"}
        onCancel={() => void handleCancel()}
      />
    );
  } else if (view.state === LocalModelState.LocalModelReady) {
    const privateCopy =
      view.ollama.source === OllamaSource.OllamaSourcePrivate;
    status = (
      <div>
        <div className="flex items-start gap-2">
          <Check
            className="mt-0.5 size-5 shrink-0 text-emerald-700 dark:text-emerald-400"
            aria-hidden="true"
          />
          <div>
            <p className="text-sm font-medium text-foreground">
              Local models are on.
            </p>
            <p className="mt-1 text-sm text-muted-foreground">
              {modelLabel} fills an AI slot in{" "}
              {hideProviderLinks ? (
                "AI providers and router"
              ) : (
                <Link to="/settings/ai-providers" className={linkClass}>
                  AI providers and router
                </Link>
              )}
              .
            </p>
          </div>
        </div>
        <div className="mt-4 flex flex-wrap items-center gap-2">
          {!hideProviderLinks ? (
            <Button asChild variant="outline" size="sm">
              <Link to="/settings/ai-providers">
                <Cpu aria-hidden="true" />
                Open AI providers
              </Link>
            </Button>
          ) : null}
          <ConfirmDialog
            triggerLabel="Remove model"
            triggerAriaLabel={`Remove ${modelLabel}`}
            triggerVariant="outline"
            triggerSize="sm"
            triggerDisabled={busy}
            title="Remove the local model?"
            description={
              <>
                This removes{" "}
                <span className="font-semibold text-foreground">
                  {modelLabel}
                </span>
                {modelName ? ` (${modelName})` : ""} and drops its AI slot.
                {privateCopy
                  ? " Zelverra's private copy of Ollama is removed too."
                  : view.ollama.source === OllamaSource.OllamaSourceExisting
                    ? " Your own Ollama stays."
                    : ""}
              </>
            }
            confirmLabel="Remove model"
            busy={action === "remove"}
            onConfirm={handleRemove}
          />
        </div>
      </div>
    );
  } else if (view.state === LocalModelState.LocalModelFailed) {
    const privateCopy =
      view.ollama.source === OllamaSource.OllamaSourcePrivate;
    status = (
      <div>
        <Alert variant="destructive">
          <TriangleAlert aria-hidden="true" />
          <AlertTitle>Couldn't set up the local model</AlertTitle>
          <AlertDescription>
            <p className="whitespace-pre-wrap">
              {view.error || "The install failed. Try again."}
            </p>
          </AlertDescription>
        </Alert>
        <div className="mt-4 flex flex-wrap items-center gap-2">
          <Button
            onClick={() => void handleTurnOn(false)}
            disabled={busy}
            aria-busy={action === "turn-on" || undefined}
          >
            {action === "turn-on" ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : (
              <RotateCcw aria-hidden="true" />
            )}
            Try again
          </Button>
          <ConfirmDialog
            triggerLabel="Turn off and delete"
            triggerAriaLabel={`Turn off and delete ${modelLabel}`}
            triggerVariant="outline"
            triggerSize="default"
            triggerDisabled={busy}
            title="Turn off and delete the local model?"
            description={
              <>
                This deletes{" "}
                <span className="font-semibold text-foreground">
                  {modelLabel}
                </span>
                {modelName ? ` (${modelName})` : ""} and drops its AI slot.
                {privateCopy
                  ? " Zelverra's private copy of Ollama is removed too."
                  : view.ollama.source === OllamaSource.OllamaSourceExisting
                    ? " Your own Ollama stays."
                    : ""}
              </>
            }
            confirmLabel="Turn off and delete"
            busy={action === "turn-off"}
            onConfirm={handleTurnOff}
          />
        </div>
      </div>
    );
  } else {
    status = (
      <div>
        <p className="flex items-center gap-2 text-sm font-medium text-foreground">
          <Loader2 className="size-4 animate-spin" aria-hidden="true" />
          Removing the local model…
        </p>
        <p className="mt-1 text-sm text-muted-foreground">
          Deleting {modelLabel}
          {view.ollama.source === OllamaSource.OllamaSourcePrivate
            ? " and Zelverra's private copy of Ollama"
            : ""}
          .
        </p>
      </div>
    );
  }

  if (belowMinimum && view.state !== LocalModelState.LocalModelOff) {
    status = (
      <div className="space-y-4">
        <Alert>
          <TriangleAlert aria-hidden="true" />
          <AlertTitle>
            This computer is below the minimum for local models
          </AlertTitle>
          <AlertDescription>{shortfallList}</AlertDescription>
        </Alert>
        {status}
      </div>
    );
  }

  let announcement: string;
  switch (view.state) {
    case LocalModelState.LocalModelDownloadingOllama:
      announcement = "Download started: Ollama.";
      break;
    case LocalModelState.LocalModelDownloadingModel:
      announcement = `Download started: ${modelLabel}.`;
      break;
    case LocalModelState.LocalModelReady:
      announcement = `${modelLabel} is ready. Local models are on.`;
      break;
    case LocalModelState.LocalModelFailed:
      announcement = `Couldn't set up the local model. ${
        view.error || "The install failed. Try again."
      }`;
      break;
    case LocalModelState.LocalModelRemoving:
      announcement = "Removing the local model.";
      break;
    case LocalModelState.LocalModelNeedsApproval:
      announcement = "Waiting for your approval to install Ollama.";
      break;
    default:
      announcement = "Local models are off.";
      break;
  }

  const content = (
    <>
      <div aria-live="polite" aria-atomic="true" className="sr-only">
        {announcement}
      </div>
      <div className="max-w-3xl space-y-6">
        <Section
          title="Local models"
          headingRef={statusHeadingRef}
          action={
            <Badge variant="muted">
              <HardDrive aria-hidden="true" />
              Local
            </Badge>
          }
        >
          {status}
        </Section>

        <Section
          title="Hardware check"
          action={
            <Button
              variant="outline"
              size="sm"
              onClick={() => void handleRecheck()}
              disabled={recheckDisabled}
              aria-busy={action === "recheck" || undefined}
            >
              {action === "recheck" ? (
                <Loader2 className="animate-spin" aria-hidden="true" />
              ) : (
                <RotateCcw aria-hidden="true" />
              )}
              Recheck hardware
            </Button>
          }
        >
          <HardwareDetails hardware={view.hardware} />
        </Section>

        <div className="grid gap-6 md:grid-cols-2">
          <Section title="Tier and model">
            <TierAndModel view={view} />
          </Section>
          <Section title="Ollama">
            <OllamaDetails view={view} />
          </Section>
        </div>
      </div>

      <Dialog open={approvalOpen} onOpenChange={handleApprovalOpenChange}>
        <DialogContent
          showCloseButton={false}
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            approvalCancelRef.current?.focus();
          }}
        >
          <DialogHeader>
            <DialogTitle>Install Ollama for local models?</DialogTitle>
            <DialogDescription>
              Ollama is needed to run {modelLabel} on this computer. Zelverra
              will download its own private copy of Ollama
              {view.ollama.downloadBytes > 0
                ? ` (${formatBytes(view.ollama.downloadBytes)}).`
                : "."}
            </DialogDescription>
          </DialogHeader>
          <ul className="list-disc space-y-1 pl-5 text-sm text-muted-foreground">
            <li>It installs only inside Zelverra's folder.</li>
            <li>It needs no admin rights.</li>
            <li>It runs only while Zelverra runs.</li>
          </ul>
          {approvalError ? (
            <p
              role="alert"
              className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
            >
              {approvalError}
            </p>
          ) : null}
          <DialogFooter>
            <Button
              ref={approvalCancelRef}
              variant="outline"
              disabled={busy}
              onClick={() => void handleCancel()}
            >
              Not now
            </Button>
            <Button
              onClick={() => void handleTurnOn(true)}
              disabled={busy}
              aria-busy={action === "approve" || undefined}
            >
              {action === "approve" ? (
                <Loader2 className="animate-spin" aria-hidden="true" />
              ) : (
                <Download aria-hidden="true" />
              )}
              Install Ollama
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );

  return header ? (
    <div className="p-6 md:p-8">
      {header}
      {content}
    </div>
  ) : (
    content
  );
}
