import { useRef, useState } from "react";
import { MessageSquareText } from "lucide-react";

import {
  RuleKind,
  RulesService,
  type Rule,
  type RulesView,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { rulesOfKind, ruleError, type RulesRequest } from "@/lib/rules";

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
  const answers = rulesOfKind(view, RuleKind.RuleAnswer);
  const [removingId, setRemovingId] = useState<number | null>(null);
  const listRef = useRef<HTMLDivElement>(null);

  const handleRemove = async (rule: Rule) => {
    setRemovingId(rule.id);
    try {
      await request(() => RulesService.DeleteRule(rule.id));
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
        <div className="flex items-center gap-3 rounded-md border border-dashed border-border px-4 py-4">
          <MessageSquareText
            className="size-4 shrink-0 text-muted-foreground"
            aria-hidden="true"
          />
          <p className="text-sm text-muted-foreground">
            No saved answers yet. They arrive with the review queue, when you
            answer a question about a posting.
          </p>
        </div>
      ) : (
        <ul className="divide-y divide-border rounded-md border border-border">
          {answers.map((rule) => (
            <li
              key={rule.id}
              className="flex min-h-11 items-center gap-2 py-1 pr-1 pl-3"
            >
              <span className="min-w-0 flex-1 text-sm break-words text-foreground">
                {rule.value}
              </span>
              <ConfirmDialog
                triggerLabel="Remove"
                triggerAriaLabel={`Remove ${rule.value}`}
                title="Remove this saved answer?"
                description={
                  <>
                    <span className="font-semibold text-foreground">
                      {rule.value}
                    </span>{" "}
                    will be removed. Zelverra may ask you about it again.
                  </>
                }
                onConfirm={() => handleRemove(rule)}
                busy={removingId === rule.id}
              />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
