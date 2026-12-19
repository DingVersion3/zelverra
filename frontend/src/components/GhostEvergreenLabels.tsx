import { Ghost, Leaf } from "lucide-react";

import { cn } from "@/lib/utils";

const labelBase =
  "inline-flex w-fit items-center gap-1 whitespace-nowrap rounded-full border px-2 py-0.5 text-xs font-medium [&>svg]:size-3.5 [&>svg]:shrink-0";

interface GhostLabelProps {
  score: number;
  className?: string;
}

/**
 * A ghost flag with its score, for example "Ghost · 70". Uses a rounded
 * outlined pill with an icon so it never reads as a status chip, and meets
 * WCAG AA contrast in both themes.
 */
export function GhostLabel({ score, className }: GhostLabelProps) {
  return (
    <span
      className={cn(
        labelBase,
        "border-rose-300 bg-rose-50 text-rose-800 dark:border-rose-800 dark:bg-rose-950/50 dark:text-rose-200",
        className,
      )}
    >
      <Ghost aria-hidden="true" />
      <span>Ghost · {score}</span>
    </span>
  );
}

interface EvergreenLabelProps {
  className?: string;
}

/**
 * An evergreen label, visually distinct from status chips: a rounded
 * outlined pill with a leaf icon, and AA contrast in both themes.
 */
export function EvergreenLabel({ className }: EvergreenLabelProps) {
  return (
    <span
      className={cn(
        labelBase,
        "border-emerald-300 bg-emerald-50 text-emerald-800 dark:border-emerald-800 dark:bg-emerald-950/50 dark:text-emerald-300",
        className,
      )}
    >
      <Leaf aria-hidden="true" />
      <span>Evergreen</span>
    </span>
  );
}
