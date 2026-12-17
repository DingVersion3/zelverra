import { useCallback, useState } from "react";
import { Link } from "react-router";
import { ChevronDown, Copy, Loader2, UserRound } from "lucide-react";
import { Clipboard } from "@wailsio/runtime";
import { toast } from "sonner";

import {
  CopyPanelService,
  CopySource,
  FactBankService,
  type CopyPanel as CopyPanelData,
  type CopyGroup,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { PersonalDataLocked } from "@/components/PersonalDataLocked";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

type PanelState =
  | { status: "idle" }
  | { status: "loading" }
  | { status: "locked" }
  | { status: "error" }
  | { status: "ready"; panel: CopyPanelData };

/**
 * The "Your details" panel on Posting detail. It is collapsible and closed by
 * default so personal details stay off screen until asked for, and it fetches
 * the copy panel data on first open. It only copies values to the clipboard:
 * it never fills a form and never puts values in URLs or logs.
 */
export function CopyPanel() {
  const [open, setOpen] = useState(false);
  const [state, setState] = useState<PanelState>({ status: "idle" });

  const load = useCallback(() => {
    setState({ status: "loading" });
    void (async () => {
      try {
        if (await FactBankService.IsLocked()) {
          setState({ status: "locked" });
          return;
        }
        const panel = await CopyPanelService.GetCopyPanel();
        setState({ status: "ready", panel });
      } catch {
        setState({ status: "error" });
      }
    })();
  }, []);

  const toggle = () => {
    const next = !open;
    setOpen(next);
    if (next && state.status === "idle") load();
  };

  const copyText = (text: string, label: string) => {
    Clipboard.SetText(text)
      .then(() => toast.success(`Copied ${label}`))
      .catch(() => toast.error(`Couldn't copy ${label}.`));
  };

  return (
    <section className="rounded-lg border border-border">
      <button
        type="button"
        onClick={toggle}
        aria-expanded={open}
        aria-controls="copy-panel-content"
        className="flex w-full items-center justify-between gap-2 rounded-lg px-4 py-3 text-sm font-medium text-foreground hover:bg-muted/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <span className="inline-flex items-center gap-2">
          <UserRound className="size-4 text-muted-foreground" aria-hidden="true" />
          Your details
        </span>
        <ChevronDown
          className={cn(
            "size-4 text-muted-foreground transition-transform",
            open && "rotate-180",
          )}
          aria-hidden="true"
        />
      </button>

      {open ? (
        <div id="copy-panel-content" className="border-t border-border px-4 py-3">
          <PanelBody state={state} onRetry={load} copyText={copyText} />
        </div>
      ) : null}
    </section>
  );
}

function PanelBody({
  state,
  onRetry,
  copyText,
}: {
  state: PanelState;
  onRetry: () => void;
  copyText: (text: string, label: string) => void;
}) {
  if (state.status === "idle" || state.status === "loading") {
    return (
      <div className="flex items-center gap-2 py-2 text-sm text-muted-foreground">
        <Loader2 className="size-4 animate-spin" aria-hidden="true" />
        Loading your details…
      </div>
    );
  }

  if (state.status === "locked") {
    return <PersonalDataLocked className="my-1" />;
  }

  if (state.status === "error") {
    return (
      <div className="flex flex-wrap items-center justify-between gap-3 py-1 text-sm">
        <span className="text-muted-foreground">Couldn&apos;t load your details.</span>
        <Button variant="outline" size="sm" onClick={onRetry}>
          Retry
        </Button>
      </div>
    );
  }

  const panel = state.panel;
  if (panel.source === CopySource.CopyEmpty) {
    return <EmptyDetails />;
  }
  if (panel.source === CopySource.CopyFromPlainText) {
    return (
      <PlainTextDetails
        text={panel.plainText}
        onCopyAll={() => copyText(panel.plainText, "resume text")}
      />
    );
  }
  return <FactBankDetails groups={panel.groups} copyText={copyText} />;
}

function FactBankDetails({
  groups,
  copyText,
}: {
  groups: CopyGroup[] | null;
  copyText: (text: string, label: string) => void;
}) {
  return (
    <div className="space-y-4">
      {(groups ?? []).map((group, groupIndex) => (
        <div key={`${group.title}-${groupIndex}`} className="space-y-2">
          <h3 className="text-sm font-semibold text-foreground">{group.title}</h3>
          <div className="divide-y divide-border rounded-md border border-border">
            {(group.fields ?? []).map((field, fieldIndex) => (
              <div
                key={`${field.label}-${fieldIndex}`}
                className="flex items-center justify-between gap-3 px-3 py-2"
              >
                <div className="min-w-0">
                  <p className="text-xs text-muted-foreground">{field.label}</p>
                  <p className="break-words text-sm text-foreground">{field.value}</p>
                </div>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => copyText(field.value, field.label)}
                  className="shrink-0 text-muted-foreground hover:text-foreground"
                >
                  <Copy aria-hidden="true" />
                  Copy
                </Button>
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}

function PlainTextDetails({
  text,
  onCopyAll,
}: {
  text: string;
  onCopyAll: () => void;
}) {
  return (
    <div className="space-y-3">
      <div className="max-h-64 overflow-y-auto rounded-md border border-border bg-muted/30 p-3">
        <pre className="whitespace-pre-wrap font-sans text-sm leading-relaxed text-foreground">
          {text || "No resume text yet."}
        </pre>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="text-sm text-muted-foreground">
          The Fact bank gives one-click fields.
        </p>
        <Button variant="outline" size="sm" onClick={onCopyAll}>
          <Copy aria-hidden="true" />
          Copy all
        </Button>
      </div>
    </div>
  );
}

function EmptyDetails() {
  return (
    <div className="space-y-3 py-1">
      <p className="text-sm text-muted-foreground">No details yet.</p>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" size="sm" asChild>
          <Link to="/fact-bank">Go to Fact bank</Link>
        </Button>
        <Button variant="outline" size="sm" asChild>
          <Link to="/import">Import a resume</Link>
        </Button>
      </div>
    </div>
  );
}
