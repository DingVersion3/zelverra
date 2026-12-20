import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Loader2 } from "lucide-react";

import {
  RouterService,
  SlotAdapter,
  type ModelListInput,
  type ProviderPreset,
  type Slot,
  type SlotInput,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { cn } from "@/lib/utils";
import { ExternalLink } from "@/components/ExternalLink";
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

type PresetsState = "idle" | "loading" | "error" | "ready";
type ModelListState = "idle" | "loading" | "ready" | "failed";

interface SlotFormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The slot being edited, or null when adding a new one. */
  editing: Slot | null;
  /** Called after a successful add or edit so the list can refresh. */
  onSaved: () => void;
}

function sameBaseUrl(a: string, b: string): boolean {
  const normalize = (value: string) =>
    value.trim().replace(/\/+$/, "").toLowerCase();
  return normalize(a) === normalize(b);
}

function findPreset(
  presets: ProviderPreset[],
  adapter: SlotAdapter,
  baseUrl: string,
): ProviderPreset | null {
  return (
    presets.find(
      (preset) =>
        preset.adapter === adapter &&
        (adapter === SlotAdapter.SlotAdapterAnthropic ||
          sameBaseUrl(preset.baseUrl, baseUrl)),
    ) ?? null
  );
}

/**
 * The Add provider / Edit provider dialog. When adding, the provider is
 * picked first from the presets list, which fills in the adapter and base
 * URL. Once a key is entered (or none is needed), the model list is loaded
 * from the provider and can be filtered or typed by hand. On edit, a blank
 * key keeps the saved one, and the model list uses it through slotId.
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

  const [presets, setPresets] = useState<ProviderPreset[]>([]);
  const [presetsState, setPresetsState] = useState<PresetsState>("idle");
  const [presetsError, setPresetsError] = useState<string | null>(null);
  const [presetId, setPresetId] = useState<string | null>(null);

  const [models, setModels] = useState<string[] | null>(null);
  const [modelListState, setModelListState] = useState<ModelListState>("idle");
  const [modelListError, setModelListError] = useState<string | null>(null);
  const [modelFilter, setModelFilter] = useState("");
  const modelRequest = useRef(0);

  const loadPresets = useCallback(async () => {
    setPresetsState("loading");
    setPresetsError(null);
    try {
      const list = await RouterService.ListProviderPresets();
      setPresets(list ?? []);
      setPresetsState("ready");
    } catch (err) {
      setPresetsState("error");
      setPresetsError(cleanError(err));
    }
  }, []);

  // Reset the form each time the dialog opens.
  useEffect(() => {
    if (!open) {
      // Don't keep a typed key in memory once the dialog is closed.
      setApiKey("");
      return;
    }
    setError(null);
    setSubmitting(false);
    setPresetId(null);
    setPresetsError(null);
    setModelFilter("");
    setModels(null);
    setModelListState("idle");
    setModelListError(null);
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
    void loadPresets();
  }, [open, editing, loadPresets]);

  const showBaseUrl = adapter === SlotAdapter.SlotAdapterOpenAI;
  const selectedPreset = useMemo(
    () => presets.find((preset) => preset.id === presetId) ?? null,
    [presets, presetId],
  );
  const activePreset = useMemo(() => {
    if (!isEdit) return selectedPreset;
    if (!adapter) return null;
    return findPreset(presets, adapter, showBaseUrl ? baseUrl : "");
  }, [isEdit, selectedPreset, presets, adapter, showBaseUrl, baseUrl]);

  // A saved key stays only while the slot keeps its adapter and address
  // (scheme, host and port); the backend removes it otherwise, so it is
  // never sent to a server it wasn't given for.
  const moved =
    editing !== null &&
    (adapter !== editing.adapter ||
      (showBaseUrl && originOf(baseUrl) !== originOf(editing.baseUrl)));
  const keepsKey = (editing?.hasKey ?? false) && !moved;
  const dropsKey = (editing?.hasKey ?? false) && moved;
  const providerNeedsKey = activePreset?.needsKey ?? false;
  const keyRequired =
    !keepsKey &&
    (adapter === SlotAdapter.SlotAdapterAnthropic || providerNeedsKey);
  const keyNotNeeded = Boolean(
    activePreset && !activePreset.needsKey && activePreset.local,
  );
  const keyPlaceholder = keepsKey
    ? "Saved — leave blank to keep"
    : keyRequired
      ? "Required"
      : keyNotNeeded
        ? "Not needed"
        : "Optional";

  // Once a key is entered (or none is needed), the model list can be
  // fetched. It loads automatically only when the address is exactly the
  // selected preset's own address (or Anthropic, which has no address
  // field); otherwise the user asks for it with the button, so a partial
  // address typed on the way to another one never receives the key.
  const addressReady =
    adapter !== null && (!showBaseUrl || baseUrl.trim() !== "");
  const needsKeyForModels =
    adapter === SlotAdapter.SlotAdapterAnthropic || providerNeedsKey;
  const hasKeyForModels = keepsKey || apiKey.trim() !== "";
  const canLoadModels =
    adapter !== null &&
    addressReady &&
    (!needsKeyForModels || hasKeyForModels);
  const autoLoads =
    !isEdit &&
    adapter !== null &&
    (adapter === SlotAdapter.SlotAdapterAnthropic ||
      (selectedPreset !== null &&
        selectedPreset.baseUrl.trim() !== "" &&
        sameBaseUrl(selectedPreset.baseUrl, baseUrl)));

  // Drop a list (and cancel any pending request) as soon as the address
  // or key changes, so a loaded list never belongs to another provider.
  useEffect(() => {
    modelRequest.current += 1;
    if (!open) return;
    setModels(null);
    setModelListState("idle");
    setModelListError(null);
  }, [open, adapter, showBaseUrl, baseUrl, apiKey, editing?.id]);

  const loadModels = useCallback(async () => {
    if (!open || !adapter || !canLoadModels) return;
    const seq = ++modelRequest.current;
    setModelListState("loading");
    setModelListError(null);
    try {
      const input: ModelListInput = {
        adapter,
        baseUrl: showBaseUrl ? baseUrl.trim() : "",
        apiKey: apiKey.trim(),
        slotId: moved ? 0 : (editing?.id ?? 0),
      };
      const list = await RouterService.ListProviderModels(input);
      if (modelRequest.current !== seq) return;
      setModels(list ?? []);
      setModelFilter("");
      setModelListState("ready");
    } catch (err) {
      if (modelRequest.current !== seq) return;
      setModels(null);
      setModelListError(cleanError(err));
      setModelListState("failed");
    }
  }, [
    open,
    adapter,
    canLoadModels,
    showBaseUrl,
    baseUrl,
    apiKey,
    editing?.id,
  ]);

  useEffect(() => {
    if (!open || !autoLoads || !canLoadModels || !adapter) return;
    const timer = window.setTimeout(() => {
      void loadModels();
    }, 400);
    return () => window.clearTimeout(timer);
  }, [open, autoLoads, canLoadModels, adapter, loadModels]);

  const filteredModels = useMemo(() => {
    if (!models) return [];
    const needle = modelFilter.trim().toLowerCase();
    if (!needle) return models;
    return models.filter((name) => name.toLowerCase().includes(needle));
  }, [models, modelFilter]);

  const pickPreset = (preset: ProviderPreset) => {
    setPresetId(preset.id);
    setAdapter(preset.adapter);
    setBaseUrl(preset.baseUrl);
    setApiKey("");
    setModel("");
    setModelFilter("");
    setError(null);
  };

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
  const showDetails = isEdit || selectedPreset !== null;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[calc(100vh-2rem)] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {isEdit
              ? "Change this provider. It runs the check set again."
              : "Pick a provider, then fill in how to reach it."}
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          {!isEdit ? (
            <div className="space-y-2">
              <Label id="slot-provider-label">Provider</Label>
              {presetsState === "loading" || presetsState === "idle" ? (
                <div
                  role="status"
                  className="flex items-center gap-2 rounded-md border border-border px-3 py-2 text-sm text-muted-foreground"
                >
                  <Loader2 className="size-4 animate-spin" aria-hidden="true" />
                  Loading providers…
                </div>
              ) : presetsState === "error" ? (
                <div
                  role="alert"
                  className="space-y-2 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
                >
                  <p>{presetsError ?? "Couldn't load providers. Try again."}</p>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => void loadPresets()}
                  >
                    Try again
                  </Button>
                </div>
              ) : presets.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                  No providers are available.
                </p>
              ) : (
                <div
                  role="radiogroup"
                  aria-labelledby="slot-provider-label"
                  className="max-h-56 space-y-0.5 overflow-y-auto rounded-md border border-border p-1"
                >
                  {presets.map((preset) => {
                    const selected = preset.id === presetId;
                    return (
                      <label
                        key={preset.id}
                        className={cn(
                          "relative flex cursor-pointer items-center gap-2.5 rounded-sm px-2 py-1.5 text-sm transition-colors hover:bg-accent",
                          selected && "bg-accent",
                        )}
                      >
                        <input
                          type="radio"
                          name="slot-provider-preset"
                          value={preset.id}
                          checked={selected}
                          onChange={() => pickPreset(preset)}
                          className="peer sr-only"
                        />
                        <span
                          aria-hidden="true"
                          className={cn(
                            "flex size-4 shrink-0 items-center justify-center rounded-full border transition-colors",
                            selected ? "border-primary" : "border-input",
                          )}
                        >
                          {selected ? (
                            <span className="size-2 rounded-full bg-primary" />
                          ) : null}
                        </span>
                        <span className="min-w-0 flex-1 truncate">
                          {preset.name}
                        </span>
                        {preset.freeTier ? (
                          <span className="shrink-0 text-xs font-normal text-muted-foreground">
                            Free tier
                          </span>
                        ) : null}
                        <span
                          aria-hidden="true"
                          className="pointer-events-none absolute inset-0 rounded-sm peer-focus-visible:ring-2 peer-focus-visible:ring-ring"
                        />
                      </label>
                    );
                  })}
                </div>
              )}
            </div>
          ) : (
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
          )}

          {showDetails && showBaseUrl ? (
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

          {showDetails ? (
            <>
              <div className="space-y-2">
                <Label htmlFor="slot-api-key">
                  API key
                  {keyRequired ? (
                    <span className="text-destructive" aria-hidden="true">
                      *
                    </span>
                  ) : null}
                </Label>
                <Input
                  id="slot-api-key"
                  type="password"
                  autoComplete="off"
                  aria-required={keyRequired || undefined}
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
                    The saved key was for the old address, so it will be
                    removed. Enter the key for this address if it needs one.
                  </p>
                ) : null}
                {activePreset?.needsKey && activePreset.keyUrl ? (
                  <p className="text-xs">
                    <ExternalLink href={activePreset.keyUrl}>
                      Get an API key
                    </ExternalLink>
                  </p>
                ) : null}
              </div>

              <div className="space-y-2">
                <Label htmlFor="slot-model">Model</Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="slot-model"
                    value={model}
                    placeholder="Model name"
                    aria-describedby={
                      modelListState === "failed"
                        ? "slot-model-error"
                        : undefined
                    }
                    onChange={(event) => setModel(event.target.value)}
                  />
                  {!autoLoads ? (
                    <Button
                      type="button"
                      variant="outline"
                      onClick={() => void loadModels()}
                      disabled={
                        !canLoadModels || modelListState === "loading"
                      }
                    >
                      Load models
                    </Button>
                  ) : null}
                </div>
                {modelListState === "loading" ? (
                  <p
                    role="status"
                    className="flex items-center gap-1.5 text-xs text-muted-foreground"
                  >
                    <Loader2
                      className="size-3 animate-spin"
                      aria-hidden="true"
                    />
                    Loading models…
                  </p>
                ) : null}
                {modelListState === "failed" ? (
                  <p
                    id="slot-model-error"
                    role="alert"
                    className="text-xs text-destructive-text"
                  >
                    {modelListError ??
                      "Couldn't get the model list from this provider. Type the model name."}
                  </p>
                ) : null}
                {modelListState === "ready" && models !== null ? (
                  models.length > 0 ? (
                    <div className="space-y-2">
                      <Label
                        htmlFor="slot-model-filter"
                        className="text-xs font-normal text-muted-foreground"
                      >
                        Filter models
                      </Label>
                      <Input
                        id="slot-model-filter"
                        value={modelFilter}
                        placeholder="Filter models"
                        onChange={(event) =>
                          setModelFilter(event.target.value)
                        }
                      />
                      {filteredModels.length > 0 ? (
                        <ul className="max-h-40 overflow-y-auto rounded-md border border-border p-1">
                          {filteredModels.map((name) => {
                            const selected = model === name;
                            return (
                              <li key={name}>
                                <button
                                  type="button"
                                  aria-pressed={selected}
                                  onClick={() => setModel(name)}
                                  className={cn(
                                    "flex w-full items-center justify-between gap-2 rounded-sm px-2 py-1.5 text-left text-sm transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 focus-visible:ring-offset-background",
                                    selected && "bg-accent font-medium",
                                  )}
                                >
                                  <span className="truncate">{name}</span>
                                  {selected ? (
                                    <Check
                                      className="size-4 shrink-0"
                                      aria-hidden="true"
                                    />
                                  ) : null}
                                </button>
                              </li>
                            );
                          })}
                        </ul>
                      ) : (
                        <p className="text-xs text-muted-foreground">
                          No models match.
                        </p>
                      )}
                    </div>
                  ) : (
                    <p className="text-xs text-muted-foreground">
                      No models listed. Type the model name.
                    </p>
                  )
                ) : null}
              </div>
            </>
          ) : null}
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
