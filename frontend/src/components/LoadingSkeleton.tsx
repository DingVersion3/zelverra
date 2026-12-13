import { cn } from "@/lib/utils";

interface LoadingSkeletonProps {
  /** Number of body lines to render under the heading. */
  lines?: number;
  className?: string;
}

/** A skeleton of a screen's layout, shown while data loads. */
export function LoadingSkeleton({ lines = 3, className }: LoadingSkeletonProps) {
  return (
    <div
      className={cn("animate-pulse space-y-4", className)}
      aria-busy="true"
      aria-label="Loading"
    >
      <div className="h-6 w-1/3 rounded-md bg-muted" />
      {Array.from({ length: lines }).map((_, index) => (
        <div
          key={index}
          className="h-4 rounded-md bg-muted"
          style={{ width: `${100 - index * 12}%` }}
        />
      ))}
    </div>
  );
}
