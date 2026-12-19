import { useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";

interface ConfirmDialogProps {
  /** The text on the button that opens the dialog. */
  triggerLabel: string;
  /**
   * The button's accessible name when its text alone doesn't say what it
   * acts on, for example "Remove Acme Robotics" for a button showing "Remove".
   */
  triggerAriaLabel?: string;
  /** The trigger button's visual style; a primary action can override the ghost default. */
  triggerVariant?: "default" | "destructive" | "outline" | "secondary" | "ghost" | "link";
  /** The trigger button's size. */
  triggerSize?: "default" | "sm" | "lg" | "icon";
  /** Disables the trigger while another action on the same item is saving. */
  triggerDisabled?: boolean;
  /** The dialog heading, usually an action like "Remove source". */
  title: string;
  /** Names what will be removed, in plain words. */
  description: React.ReactNode;
  /** Text on the confirm button. */
  confirmLabel?: string;
  /** Called when the user confirms. */
  onConfirm: () => void | Promise<void>;
  /** Whether the confirm button is busy; disables it while true. */
  busy?: boolean;
  /** Visually destructive confirm button. */
  destructive?: boolean;
}

/**
 * A shared confirmation that names what will be removed before it goes.
 * Reused for removing a source and clearing a source's saved key. If the
 * action fails, the error is shown inline and the dialog stays open.
 */
export function ConfirmDialog({
  triggerLabel,
  triggerAriaLabel,
  triggerVariant = "ghost",
  triggerSize = "sm",
  triggerDisabled = false,
  title,
  description,
  confirmLabel = "Remove",
  onConfirm,
  busy = false,
  destructive = true,
}: ConfirmDialogProps) {
  const [open, setOpen] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const cancelRef = useRef<HTMLButtonElement | null>(null);

  const handleOpenChange = (next: boolean) => {
    if (!next && busy) return;
    setOpen(next);
    if (!next) setError(null);
  };

  const handleConfirm = async () => {
    setError(null);
    try {
      await onConfirm();
      setOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={handleOpenChange}>
      <AlertDialogTrigger asChild>
        <Button
          variant={triggerVariant}
          size={triggerSize}
          aria-label={triggerAriaLabel}
          disabled={triggerDisabled}
          className={
            destructive && triggerVariant !== "destructive"
              ? "text-destructive-text hover:bg-destructive/10 hover:text-destructive-text"
              : undefined
          }
        >
          {triggerLabel}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          cancelRef.current?.focus();
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        {error ? (
          <p
            role="alert"
            className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
          >
            {error}
          </p>
        ) : null}
        <AlertDialogFooter>
          <AlertDialogCancel ref={cancelRef} disabled={busy}>
            Cancel
          </AlertDialogCancel>
          <AlertDialogAction
            variant={destructive ? "destructive" : "default"}
            disabled={busy}
            onClick={(event) => {
              event.preventDefault();
              void handleConfirm();
            }}
          >
            {confirmLabel}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
