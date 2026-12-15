import { PostingStatus } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { statusChipClass, statusLabel } from "@/lib/postings";
import { cn } from "@/lib/utils";

interface StatusChipProps {
  status: PostingStatus;
  className?: string;
}

/**
 * One of the ten posting statuses as a soft tint with the word always
 * visible, so colour is never the only signal. Reused on the postings list,
 * detail and (later) the tracker and home.
 */
export function StatusChip({ status, className }: StatusChipProps) {
  return (
    <span
      className={cn(
        "inline-flex w-fit items-center whitespace-nowrap rounded-md px-2 py-0.5 text-xs font-medium",
        statusChipClass(status),
        className,
      )}
    >
      {statusLabel(status)}
    </span>
  );
}
