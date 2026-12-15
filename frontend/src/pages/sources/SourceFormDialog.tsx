import { useEffect, useMemo, useState } from "react";
import { Loader2, Lock } from "lucide-react";

import {
  SourceService,
  SourceKind,
  type Source,
  type SourceType,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { typeIndex } from "@/lib/sources";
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

interface SourceFormDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The source being edited, or null when adding a new source. */
  editing: Source | null;
  types: SourceType[] | null;
  sources: Source[] | null;
  /** Called after a successful add or edit so the list can refresh. */
  onSaved: () => void;
}

function emptyValues(type: SourceType): Record<string, string> {
  const values: Record<string, string> = {};
  for (const field of type.configFields ?? []) {
    values[field.key] = "";
  }
  return values;
}

/**
 * The Add source / Edit source dialog. When adding, it first asks which type
 * to add (types whose `multiple` is false are disabled once added), then asks
 * for that type's `configFields`. Editing asks only for the config fields.
 */
export function SourceFormDialog({
  open,
  onOpenChange,
  editing,
  types,
  sources,
  onSaved,
}: SourceFormDialogProps) {
  const index = useMemo(() => typeIndex(types), [types]);
  const editingType = editing ? index.get(editing.kind) : undefined;
  const isEdit = editing !== null;

  const [kind, setKind] = useState<SourceKind | null>(null);
  const [values, setValues] = useState<Record<string, string>>({});
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const selectedType = kind ? index.get(kind) : undefined;

  // Reset the form each time the dialog opens.
  useEffect(() => {
    if (!open) return;
    setError(null);
    setSubmitting(false);
    if (editing) {
      setKind(editing.kind);
      const initial = emptyValues(index.get(editing.kind) ?? ({} as SourceType));
      for (const key of Object.keys(initial)) {
        initial[key] = editing.config?.[key] ?? "";
      }
      setValues(initial);
    } else {
      setKind(null);
      setValues({});
    }
  }, [open, editing, index]);

  const pickType = (next: SourceKind) => {
    setKind(next);
    const type = index.get(next);
    setValues(type ? emptyValues(type) : {});
    setError(null);
  };

  const submit = async () => {
    const type = selectedType ?? editingType;
    if (!type) return;
    setSubmitting(true);
    setError(null);
    try {
      const config: { [key: string]: string } = {};
      for (const field of type.configFields ?? []) {
        const value = values[field.key]?.trim() ?? "";
        if (value) config[field.key] = value;
      }
      if (editing) {
        await SourceService.UpdateSource(editing.id, config);
      } else {
        await SourceService.AddSource(type.kind, config);
      }
      onOpenChange(false);
      onSaved();
    } catch (err) {
      setError(cleanError(err));
    } finally {
      setSubmitting(false);
    }
  };

  const title = isEdit ? `Edit ${editing?.name ?? "source"}` : "Add source";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>
            {isEdit
              ? "Change this source's settings. It will be checked again."
              : "Pick a type, then fill in the details it needs."}
          </DialogDescription>
        </DialogHeader>

        {!isEdit && (
          <div className="space-y-2">
            <Label htmlFor="source-type">Type</Label>
            <Select
              value={kind ?? undefined}
              onValueChange={(value) => pickType(value as SourceKind)}
            >
              <SelectTrigger id="source-type">
                <SelectValue placeholder="Choose a type" />
              </SelectTrigger>
              <SelectContent>
                {(types ?? []).map((type) => {
                  const alreadyAdded =
                    !type.multiple &&
                    (sources ?? []).some((source) => source.kind === type.kind);
                  return (
                    <SelectItem
                      key={type.kind}
                      value={type.kind}
                      disabled={alreadyAdded}
                    >
                      {type.label}
                    </SelectItem>
                  );
                })}
              </SelectContent>
            </Select>
            {selectedType?.description ? (
              <p className="text-xs text-muted-foreground">
                {selectedType.description}
              </p>
            ) : null}
          </div>
        )}

        {selectedType || editingType ? (
          <div className="space-y-4">
            {((selectedType ?? editingType)?.configFields ?? []).map((field) => {
              const isPrivate = Boolean(editing?.privateParts?.includes(field.key));
              return (
                <div key={field.key} className="space-y-2">
                  <Label htmlFor={`field-${field.key}`}>
                    {field.label}
                    {field.required ? (
                      <span className="text-destructive" aria-hidden="true">
                        *
                      </span>
                    ) : null}
                  </Label>
                  <Input
                    id={`field-${field.key}`}
                    value={values[field.key] ?? ""}
                    placeholder={field.placeholder}
                    aria-describedby={isPrivate ? `field-${field.key}-private` : undefined}
                    onChange={(event) =>
                      setValues((prev) => ({
                        ...prev,
                        [field.key]: event.target.value,
                      }))
                    }
                  />
                  {field.help ? (
                    <p className="text-xs text-muted-foreground">{field.help}</p>
                  ) : null}
                  {isPrivate ? (
                    <p
                      id={`field-${field.key}-private`}
                      className="flex items-start gap-1.5 text-xs text-muted-foreground"
                    >
                      <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      <span>
                        The private part of this address (after ?) is saved in
                        your system's credential store. Keep the address as shown
                        to keep it, or paste a full address to replace it.
                      </span>
                    </p>
                  ) : null}
                </div>
              );
            })}
          </div>
        ) : null}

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
            disabled={submitting || (!isEdit && !selectedType)}
          >
            {submitting ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : null}
            {isEdit ? "Save changes" : "Add source"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
