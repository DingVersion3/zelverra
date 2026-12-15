import { useEffect, useId, useState } from "react";

import { Input } from "@/components/ui/input";

interface YearsFieldProps {
  /**
   * The value to show: the saved one, or the one being saved. Null means no
   * limit.
   */
  value: number | null;
  /** True while a change to this field is still saving. */
  busy: boolean;
  /** A backend error from the last save of this field. */
  error: string | null;
  onSave: (next: number | null) => void;
}

/**
 * "Most years of experience": saved on Enter or when focus leaves the field.
 * Escape puts back the saved value. Empty means no limit. The screen queues
 * the save behind any other settings change, so nothing is dropped.
 */
export function YearsField({ value, busy, error, onSave }: YearsFieldProps) {
  const id = useId();
  const noteId = `${id}-note`;
  const errorId = `${id}-error`;
  const saved = value === null ? "" : String(value);
  const [text, setText] = useState(saved);
  const [localError, setLocalError] = useState<string | null>(null);

  // Follow the saved value whenever the backend returns a new one.
  useEffect(() => {
    setText(saved);
  }, [saved]);

  const commit = () => {
    const trimmed = text.trim();
    if (trimmed === saved) {
      setLocalError(null);
      return;
    }
    if (trimmed === "") {
      setLocalError(null);
      onSave(null);
      return;
    }
    if (!/^\d+$/.test(trimmed)) {
      setLocalError("Enter a whole number from 0 to 50, or leave it empty.");
      return;
    }
    setLocalError(null);
    onSave(Number(trimmed));
  };

  const shownError = localError ?? error;

  return (
    <div>
      <label htmlFor={id} className="text-sm font-semibold text-foreground">
        Most years of experience
      </label>
      <p id={noteId} className="mt-1 text-sm text-muted-foreground">
        Hide jobs that ask for more years than this. Leave it empty for no
        limit. It's saved now and used once AI reads postings.
      </p>
      <div className="mt-3 flex items-center gap-2">
        <Input
          id={id}
          type="text"
          inputMode="numeric"
          autoComplete="off"
          value={text}
          placeholder="No limit"
          onChange={(event) => {
            setText(event.target.value);
            setLocalError(null);
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter") {
              event.preventDefault();
              commit();
            } else if (event.key === "Escape") {
              event.preventDefault();
              setText(saved);
              setLocalError(null);
            }
          }}
          onBlur={commit}
          aria-busy={busy || undefined}
          aria-invalid={shownError ? true : undefined}
          aria-describedby={shownError ? `${noteId} ${errorId}` : noteId}
          className="w-28 tabular-nums"
        />
        <span className="text-sm text-muted-foreground">years</span>
      </div>
      {shownError ? (
        <p id={errorId} role="alert" className="mt-1.5 text-sm text-destructive-text">
          {shownError}
        </p>
      ) : null}
    </div>
  );
}
