import type { ComponentProps } from "react";

import { cn } from "@/lib/utils";

interface ProgressProps extends Omit<ComponentProps<"div">, "role"> {
  /** How full the bar is, from 0 to 100; omit for an indeterminate bar. */
  value?: number;
}

/** A simple accessible progress bar, full at 100. */
export function Progress({ value, className, ...props }: ProgressProps) {
  const indeterminate = value === undefined || !Number.isFinite(value);
  const clamped = indeterminate
    ? 0
    : Math.min(100, Math.max(0, value));
  return (
    <div
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={indeterminate ? undefined : Math.round(clamped)}
      className={cn(
        "h-2 w-full overflow-hidden rounded-full bg-muted",
        className,
      )}
      {...props}
    >
      {indeterminate ? (
        <div className="h-full w-1/3 animate-pulse rounded-full bg-primary" />
      ) : (
        <div
          className="h-full rounded-full bg-primary transition-[width] duration-200"
          style={{ width: `${clamped}%` }}
        />
      )}
    </div>
  );
}
