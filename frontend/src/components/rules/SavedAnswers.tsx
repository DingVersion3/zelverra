import { useRef, useState } from "react";
import { MessageSquareText } from "lucide-react";

import {
  RulesService,
  type RulesView,
  type SavedAnswer,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { Badge } from "@/components/ui/badge";
import { postingCount, ruleError, type RulesRequest } from "@/lib/rules";

interface SavedAnswersProps {
  view: RulesView;
  /** Sends a RulesService call through the screen, which shows its result. */
  request: RulesRequest;
}

/**
 * Rules saved from review queue answers. They are listed and can be removed,
 * but never added or edited here.
 */
export function SavedAnswers({ view, request }: SavedAnswersProps) {
  const answers = view.savedAnswers ?? [];
  const [removingId, setRemovingId] = useState<number | null>(null);
  const listRef = useRef<HTMLDivElement>(null);

  const handleRemove = async (answer: SavedAnswer) => {
    setRemovingId(answer.id);
    try {
      await request(() => RulesService.DeleteRule(answer.id));
      // The row and its dialog are gone, so keep focus inside this section.
      requestAnimationFrame(() => listRef.current?.focus());
    } catch (err) {
      throw new Error(ruleError(err));
    } finally {
      setRemovingId(null);
    }
  };

  return (
    <div
      ref={listRef}
      tabIndex={-1}
      className="rounded-md focus-visible:outline-none"
    >
      {answers.length === 0 ? (
        <EmptyState
          icon={MessageSquareText}
          title="No saved answers yet: answers from the review queue appear here."
        />
      ) : (
        <ul className="divide-y divide-border rounded-md border border-border">
          {answers.map((answer) => (
            <li
              key={answer.id}
              className="flex min-h-11 items-center gap-2 py-1 pr-1 pl-3"
            >
              <span className="min-w-0 flex-1 text-sm break-words text-foreground">
                {answer.summary}
              </span>
              {answer.filteredOut > 0 ? (
                <Badge variant="muted" className="shrink-0 tabular-nums">
                  {postingCount(answer.filteredOut)} hidden
                </Badge>
              ) : null}
              <ConfirmDialog
                triggerLabel="Remove"
                triggerAriaLabel={`Remove ${answer.summary}`}
                title="Remove this saved answer?"
                description={
                  <>
                    <span className="font-semibold text-foreground">
                      {answer.summary}
                    </span>{" "}
                    will be removed. Zelverra may ask you about it again.
                  </>
                }
                onConfirm={() => handleRemove(answer)}
                busy={removingId === answer.id}
              />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
