import { useEffect, useState } from "react";
import { Loader2 } from "lucide-react";

import {
  RouterService,
  SlotAdapter,
  type Slot,
  type SlotInput,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

interface SlotFormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The slot being edited, or null when adding a new one. */
  editing: Slot | null;
  /** Called after a successful add or edit so the list can refresh. */
  onSaved: () => void;
}

/**
 * The Add provider / Edit provider dialog. The provider is picked first;
 * OpenAI-compatible asks for a base URL, model and optional key, while
 * Anthropic asks only for a model and key. The key is always masked, never
 * shown again, and left blank on edit to keep the saved key.
 */
export function SlotFormDialog({
  open,
  onOpenChange,
  editing,
  onSaved,
}: SlotFormDialogProps) {
  const isEdit = editing !== null;
  const [adapter, setAdapter] = useState<SlotAdapter | null>(null);
  const [baseUrl, setBaseUrl] = useState("");
  const [model, setModel] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Reset the form each time the dialog opens.
  useEffect(() => {
    if (!open) {
      // Don't keep a typed key in memory once the dialog is closed.
      setApiKey("");
      return;
    }
    setError(null);
    setSubmitting(false);
    if (editing) {
      setAdapter(editing.adapter);
      setBaseUrl(editing.baseUrl);
      setModel(editing.model);
      setApiKey("");
    } else {
      setAdapter(null);
      setBaseUrl("");
      setModel("");
      setApiKey("");
    }
  }, [open, editing]);

  const showBaseUrl = adapter === SlotAdapter.SlotAdapterOpenAI;
  // A saved key stays only while the slot keeps its adapter and address
  // (scheme, host and port); the backend removes it otherwise, so it is
  // never sent to a server it wasn't given for.
  const moved =
    editing !== null &&
    editing !== undefined &&
    (adapter !== editing.adapter ||
      (showBaseUrl && originOf(baseUrl) !== originOf(editing.baseUrl)));
  const keepsKey = (editing?.hasKey ?? false) && !moved;
  const dropsKey = (editing?.hasKey ?? false) && moved;
  // Anthropic always needs a key, except when keeping a saved one.
  const anthropicNeedsKey =
    adapter === SlotAdapter.SlotAdapterAnthropic && !keepsKey;
  const keyPlaceholder = keepsKey
    ? "Saved — leave blank to keep"
    : anthropicNeedsKey
      ? "Required"
      : "Optional";

  const submit = async () => {
    if (!adapter) return;
    setSubmitting(true);
    setError(null);
    const input: SlotInput = {
      adapter,
      baseUrl: showBaseUrl ? baseUrl.trim() : "",
      model: model.trim(),
      apiKey: apiKey.trim(),
    };
    try {
      if (editing) {
        await RouterService.UpdateSlot(editing.id, input);
      } else {
        await RouterService.AddSlot(input);
      }
      onOpenChange(false);
      onSaved();
    } catch (err) {
      setError(cleanError(err));
    } finally {
      setSubmitting(false);
    }
  };

  const title = isEdit
    ? `Edit ${editing?.model ?? "provider"}`
    : "Add provider";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {isEdit
              ? "Change this provider. It runs the check set again."
              : "Pick a provider, then fill in how to reach it."}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="slot-adapter">Provider</Label>
            <Select
              value={adapter ?? undefined}
              onValueChange={(value) => setAdapter(value as SlotAdapter)}
            >
              <SelectTrigger id="slot-adapter">
                <SelectValue placeholder="Choose a provider" />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={SlotAdapter.SlotAdapterOpenAI}>
                  OpenAI-compatible
                </SelectItem>
                <SelectItem value={SlotAdapter.SlotAdapterAnthropic}>
                  Anthropic
                </SelectItem>
              </SelectContent>
            </Select>
          </div>

          {showBaseUrl ? (
            <div className="space-y-2">
              <Label htmlFor="slot-base-url">Base URL</Label>
              <Input
                id="slot-base-url"
                value={baseUrl}
                placeholder="https://…"
                onChange={(event) => setBaseUrl(event.target.value)}
              />
              <p className="text-xs text-muted-foreground">
                Must be https, or http only to localhost for a model on this
                computer.
              </p>
            </div>
          ) : null}

          <div className="space-y-2">
            <Label htmlFor="slot-model">Model</Label>
            <Input
              id="slot-model"
              value={model}
              placeholder="Model name"
              onChange={(event) => setModel(event.target.value)}
            />
          </div>

          <div className="space-y-2">
            <Label htmlFor="slot-api-key">
              API key
              {anthropicNeedsKey ? (
                <span className="text-destructive" aria-hidden="true">
                  *
                </span>
              ) : null}
            </Label>
            <Input
              id="slot-api-key"
              type="password"
              autoComplete="off"
              value={apiKey}
              placeholder={keyPlaceholder}
              onChange={(event) => setApiKey(event.target.value)}
            />
            {keepsKey ? (
              <p className="text-xs text-muted-foreground">
                A key is saved. Leave blank to keep it.
              </p>
            ) : null}
            {dropsKey ? (
              <p className="text-xs text-muted-foreground">
                The saved key was for the old address, so it will be removed.
                Enter the key for this address if it needs one.
              </p>
            ) : null}
          </div>
        </div>

        {error ? (
          <p
            role="alert"
            className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
          >
            {error}
          </p>
        ) : null}

        <DialogFooter>
          <Button
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={submitting}
          >
            Cancel
          </Button>
          <Button
            onClick={() => void submit()}
            disabled={submitting || !adapter}
          >
            {submitting ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : null}
            {isEdit ? "Save changes" : "Add provider"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

// originOf is a base URL's scheme, host and port, which decide who
// receives the key. It mirrors origin in internal/services/router.go.
function originOf(raw: string): string {
  try {
    const u = new URL(raw.trim());
    return `${u.protocol}//${u.host.toLowerCase()}`;
  } catch {
    return raw.trim();
  }
}
