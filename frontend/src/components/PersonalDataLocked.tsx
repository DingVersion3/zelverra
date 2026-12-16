import { useRef, useState } from "react";
import { Link } from "react-router";
import { Loader2, TriangleAlert } from "lucide-react";
import { toast } from "sonner";

import { FactBankService } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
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

interface ErasePersonalDataButtonProps {
  /** Called after the erase succeeds, to reload the page's data. */
  onErased?: () => void | Promise<void>;
  triggerSize?: "default" | "sm";
}

/**
 * The destructive "Erase personal data" button and its confirmation dialog.
 * Cancel is focused by default; erasing cannot be undone. A failed erase is
 * shown in a toast and leaves the dialog open so the user can try again.
 */
export function ErasePersonalDataButton({
  onErased,
  triggerSize = "default",
}: ErasePersonalDataButtonProps) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const cancelRef = useRef<HTMLButtonElement | null>(null);

  const erase = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await FactBankService.ErasePersonalData();
      setOpen(false);
      toast.success("Personal data erased.");
      await onErased?.();
    } catch (err) {
      toast.error(cleanError(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AlertDialog open={open} onOpenChange={(next) => !busy && setOpen(next)}>
      <AlertDialogTrigger asChild>
        <Button variant="destructive" size={triggerSize}>
          Erase personal data
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          cancelRef.current?.focus();
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>Erase your personal data?</AlertDialogTitle>
          <AlertDialogDescription>
            This deletes your fact bank, imported resumes and cover letters, any
            unsaved draft and your cloud opt-in. It cannot be undone.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel ref={cancelRef} disabled={busy}>
            Cancel
          </AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={busy}
            onClick={(event) => {
              event.preventDefault();
              void erase();
            }}
          >
            {busy ? <Loader2 className="animate-spin" aria-hidden="true" /> : null}
            Erase
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

interface PersonalDataLockedProps {
  /** Show the destructive erase button; otherwise link to the Fact bank. */
  showErase?: boolean;
  /** Called after a successful erase, to reload the page's data. */
  onErased?: () => void | Promise<void>;
  className?: string;
}

/**
 * Shown instead of personal-data content when the saved data can't be
 * unlocked. The copy panel only links to the Fact bank; screens that own the
 * data can also offer to erase it and start again.
 */
export function PersonalDataLocked({
  showErase = false,
  onErased,
  className,
}: PersonalDataLockedProps) {
  return (
    <div
      role="alert"
      className={
        "rounded-lg border border-destructive/30 bg-destructive/10 p-5 " +
        (className ?? "")
      }
    >
      <div className="flex items-start gap-3">
        <TriangleAlert
          className="mt-0.5 size-5 shrink-0 text-destructive-text"
          aria-hidden="true"
        />
        <div className="min-w-0 space-y-2">
          <h2 className="text-base font-semibold text-foreground">
            Your saved details are locked
          </h2>
          <p className="text-sm leading-relaxed text-foreground">
            Zelverra can&apos;t unlock your fact bank and imported files: their key
            is missing from your system&apos;s credential store or is a different
            one. If your system keyring is locked, unlock it and restart Zelverra.
            Otherwise you can erase your personal data and start again.
          </p>
          {showErase ? (
            <div className="pt-1">
              <ErasePersonalDataButton onErased={onErased} />
            </div>
          ) : (
            <div className="pt-1">
              <Button asChild variant="outline" size="sm">
                <Link to="/fact-bank">Go to Fact bank</Link>
              </Button>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
