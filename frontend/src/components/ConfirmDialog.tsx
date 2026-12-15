import { useState } from "react";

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
 * Reused for removing a source and clearing a source's saved key.
 */
export function ConfirmDialog({
  triggerLabel,
  title,
  description,
  confirmLabel = "Remove",
  onConfirm,
  busy = false,
  destructive = true,
}: ConfirmDialogProps) {
  const [open, setOpen] = useState(false);

  const handleConfirm = async () => {
    try {
      await onConfirm();
      setOpen(false);
    } catch {
      // The caller surfaces errors; keep the dialog open so the user can retry.
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={setOpen}>
      <AlertDialogTrigger asChild>
        <Button
          variant="ghost"
          size="sm"
          className={
            destructive
              ? "text-destructive hover:bg-destructive/10 hover:text-destructive"
              : undefined
          }
        >
          {triggerLabel}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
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
