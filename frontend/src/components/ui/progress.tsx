import type { ComponentProps } from "react";

import { cn } from "@/lib/utils";

interface ProgressProps extends Omit<ComponentProps<"div">, "role"> {
  /** How full the bar is, from 0 to 100. */
  value: number;
}

/** A simple accessible progress bar, full at 100. */
export function Progress({ value, className, ...props }: ProgressProps) {
  const clamped = Math.min(
    100,
    Math.max(0, Number.isFinite(value) ? value : 0),
  );
  return (
    <div
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(clamped)}
      className={cn(
        "h-2 w-full overflow-hidden rounded-full bg-muted",
        className,
      )}
      {...props}
    >
      <div
        className="h-full rounded-full bg-primary transition-[width] duration-200"
        style={{ width: `${clamped}%` }}
      />
    </div>
  );
}
