import { useEffect, useState, type ReactNode } from "react";
import { Loader2 } from "lucide-react";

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

interface EntryFormDialogProps<T> {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The entry being edited, or null when adding a new one. */
  editing: T | null;
  /** A factory for a fresh, empty entry (ID 0). */
  empty: () => T;
  title: string;
  description: string;
  submitLabel: string;
  /** Saves the draft; rejects with the backend error when it can't. */
  onSave: (draft: T) => Promise<void>;
  children: (draft: T, setDraft: (draft: T) => void) => ReactNode;
}

/**
 * The add/edit dialog shared by Experience, Education and Projects. It owns a
 * draft of the entry, resets it each time the dialog opens, and calls onSave
 * with the draft when the user confirms.
 */
export function EntryFormDialog<T>({
  open,
  onOpenChange,
  editing,
  empty,
  title,
  description,
  submitLabel,
  onSave,
  children,
}: EntryFormDialogProps<T>) {
  const [draft, setDraft] = useState<T>(empty);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setDraft(editing ?? empty());
    setError(null);
    setSubmitting(false);
  }, [open, editing, empty]);

  const submit = async () => {
    if (submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      await onSave(draft);
      onOpenChange(false);
    } catch (err) {
      setError(cleanError(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>

        {children(draft, setDraft)}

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
          <Button onClick={() => void submit()} disabled={submitting}>
            {submitting ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : null}
            {submitLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
