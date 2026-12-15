import { EyeOff } from "lucide-react";

import { Button } from "@/components/ui/button";

interface HiddenByRulesLineProps {
  /** How many open postings the rules hide, from PostingPage.filteredOut. */
  count: number;
  /** Adds the Filtered out status to the list's status filter. */
  onShow: () => void;
}

/**
 * The quiet line above the postings table saying how many postings the
 * user's rules hide, with a way to show them. The count comes straight from
 * the backend; the screen never decides what the rules hide.
 */
export function HiddenByRulesLine({ count, onShow }: HiddenByRulesLineProps) {
  return (
    <div className="mb-3 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground">
      <EyeOff className="size-4 shrink-0" aria-hidden="true" />
      <p>
        Your rules hide {count} {count === 1 ? "posting" : "postings"}.
      </p>
      <Button
        variant="link"
        size="sm"
        onClick={onShow}
        className="h-auto px-1 py-0.5 text-sm"
      >
        Show them
      </Button>
    </div>
  );
}
