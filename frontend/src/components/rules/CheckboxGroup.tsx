import { useId, type ReactNode } from "react";

import { cn } from "@/lib/utils";

export interface CheckboxOption<T extends string> {
  value: T;
  label: string;
  /** Small text under the label. */
  hint?: string;
}

interface CheckboxGroupProps<T extends string> {
  legend: string;
  /** Short help under the legend. */
  note?: ReactNode;
  options: CheckboxOption<T>[];
  checked: readonly T[];
  /** While true the boxes ignore changes and show as disabled. */
  busy?: boolean;
  /** A backend error from the last save, shown under the boxes. */
  error?: string | null;
  onToggle: (value: T, checked: boolean) => void;
}

/**
 * A row of native checkboxes in a fieldset. While a save is in flight the
 * boxes are marked aria-disabled and ignore changes instead of becoming
 * disabled, so keyboard focus stays where it was.
 */
export function CheckboxGroup<T extends string>({
  legend,
  note,
  options,
  checked,
  busy = false,
  error,
  onToggle,
}: CheckboxGroupProps<T>) {
  const baseId = useId();
  const noteId = `${baseId}-note`;
  const errorId = `${baseId}-error`;
  const describedBy =
    [note ? noteId : null, error ? errorId : null].filter(Boolean).join(" ") ||
    undefined;

  return (
    <fieldset aria-describedby={describedBy} aria-busy={busy || undefined}>
      <legend className="text-sm font-semibold text-foreground">{legend}</legend>
      {note ? (
        <p id={noteId} className="mt-1 text-sm text-muted-foreground">
          {note}
        </p>
      ) : null}
      <div className="mt-3 flex flex-wrap gap-x-6 gap-y-3">
        {options.map((option) => {
          const id = `${baseId}-${option.value}`;
          const isChecked = checked.includes(option.value);
          return (
            <div key={option.value} className="flex items-start gap-2">
              <input
                id={id}
                type="checkbox"
                checked={isChecked}
                aria-disabled={busy || undefined}
                aria-describedby={option.hint ? `${id}-hint` : undefined}
                onChange={(event) => {
                  if (busy) return;
                  onToggle(option.value, event.target.checked);
                }}
                className={cn(
                  "mt-0.5 size-4 shrink-0 cursor-pointer accent-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background",
                  busy && "cursor-wait opacity-50",
                )}
              />
              <div className="text-sm leading-5">
                <label
                  htmlFor={id}
                  className={cn(
                    "cursor-pointer text-foreground",
                    busy && "cursor-wait opacity-50",
                  )}
                >
                  {option.label}
                </label>
                {option.hint ? (
                  <span
                    id={`${id}-hint`}
                    className="block text-[13px] text-muted-foreground"
                  >
                    {option.hint}
                  </span>
                ) : null}
              </div>
            </div>
          );
        })}
      </div>
      {error ? (
        <p id={errorId} role="alert" className="mt-2 text-sm text-destructive-text">
          {error}
        </p>
      ) : null}
    </fieldset>
  );
}
