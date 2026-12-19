import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import { CircleHelp, Loader2 } from "lucide-react";
import { toast } from "sonner";

import {
  ReviewAnswer,
  ReviewService,
  type ReviewQuestion,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { PageHeader } from "@/components/PageHeader";
import { Button } from "@/components/ui/button";
import { cleanError } from "@/lib/errors";
import { useReviewCount } from "@/lib/review-count";

type LoadState = "loading" | "error" | "ready";

const ANSWER_ACTIONS: {
  answer: ReviewAnswer;
  label: string;
  variant: "outline" | "ghost";
}[] = [
  { answer: ReviewAnswer.AnswerFine, label: "Fine with me", variant: "outline" },
  { answer: ReviewAnswer.AnswerRulesOut, label: "Rules it out", variant: "outline" },
  { answer: ReviewAnswer.AnswerSkip, label: "Skip", variant: "ghost" },
];

function waitingLabel(count: number): string {
  return `${count} ${count === 1 ? "question" : "questions"} waiting`;
}

/**
 * The Review queue screen (/review): one card per unclear phrase, quoting the
 * exact phrase and showing the backend's plain-words question beside it. Fine
 * and Rules it out save a rule; Skip drops the question. After an answer the
 * card leaves and the count comes from the backend's AnswerResult.
 */
export function ReviewPage() {
  const navigate = useNavigate();
  const { count, setCount, refresh } = useReviewCount();
  const [loadState, setLoadState] = useState<LoadState>("loading");
  const [questions, setQuestions] = useState<ReviewQuestion[]>([]);
  const [saving, setSaving] = useState<{
    key: string;
    answer: ReviewAnswer;
  } | null>(null);
  const titleRef = useRef<HTMLHeadingElement>(null);
  const firstButtonRefs = useRef(new Map<string, HTMLButtonElement>());
  const pendingFocusRef = useRef<string | "heading" | null>(null);

  useEffect(() => {
    if (saving !== null) return;
    const target = pendingFocusRef.current;
    if (target === null) return;
    pendingFocusRef.current = null;
    if (target === "heading") {
      titleRef.current?.focus();
    } else {
      firstButtonRefs.current.get(target)?.focus();
    }
  }, [questions, saving]);

  const focusAfterChange = (
    previousIndex: number,
    next: ReviewQuestion[],
  ) => {
    if (next.length === 0) {
      pendingFocusRef.current = "heading";
    } else {
      const index = Math.min(
        Math.max(previousIndex, 0),
        next.length - 1,
      );
      pendingFocusRef.current = next[index].key;
    }
  };

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      const result = await ReviewService.ListQuestions();
      const list = result ?? [];
      setQuestions(list);
      setCount(list.length);
      setLoadState("ready");
      void refresh();
    } catch {
      setLoadState("error");
    }
  }, [refresh, setCount]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleAnswer = async (question: ReviewQuestion, answer: ReviewAnswer) => {
    if (saving) return;
    const index = questions.findIndex((item) => item.key === question.key);
    setSaving({ key: question.key, answer });
    try {
      const result = await ReviewService.AnswerQuestion(question.key, answer);
      const nextQuestions = result.questions ?? [];
      focusAfterChange(index, nextQuestions);
      setQuestions(nextQuestions);
      setCount(result.remaining);
      if (answer === ReviewAnswer.AnswerSkip) {
        toast("Skipped");
      } else if (result.saved) {
        toast.success(result.saved.summary, {
          action: {
            label: "View rules",
            onClick: () => navigate("/settings/rules"),
          },
        });
      } else {
        toast.success("Saved.");
      }
      void refresh();
    } catch (err) {
      try {
        const fresh = (await ReviewService.ListQuestions()) ?? [];
        if (fresh.some((item) => item.key === question.key)) {
          setQuestions(fresh);
          setCount(fresh.length);
          void refresh();
          toast.error(cleanError(err));
        } else {
          focusAfterChange(index, fresh);
          setQuestions(fresh);
          setCount(fresh.length);
          void refresh();
          toast("That question was already settled.");
        }
      } catch {
        toast.error(cleanError(err));
      }
    } finally {
      setSaving(null);
    }
  };

  const waiting = count ?? questions.length;
  const header = (
    <PageHeader
      title="Review queue"
      description={loadState === "ready" ? waitingLabel(waiting) : undefined}
      titleRef={titleRef}
    />
  );

  if (loadState === "loading") {
    return (
      <div className="max-w-4xl p-6 md:p-8">
        {header}
        <LoadingSkeleton lines={6} />
      </div>
    );
  }

  if (loadState === "error") {
    return (
      <div className="max-w-4xl p-6 md:p-8">
        {header}
        <ErrorState
          title="Couldn't load the review queue"
          message="Something went wrong reading your questions. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  return (
    <div className="max-w-4xl p-6 md:p-8">
      {header}

      {questions.length === 0 ? (
        <EmptyState icon={CircleHelp} title="No questions waiting" />
      ) : (
        <ul className="space-y-4">
          {questions.map((question) => {
            const savingHere = saving?.key === question.key;
            return (
              <li
                key={question.key}
                className="rounded-lg border border-border bg-card p-5"
              >
                <article className="space-y-4">
                  <div className="space-y-1.5">
                    <p className="text-[13px] font-medium text-muted-foreground">
                      {question.fieldLabel}
                    </p>
                    <p className="text-sm leading-relaxed text-foreground">
                      <span className="font-semibold">
                        &ldquo;{question.phrase}&rdquo;
                      </span>{" "}
                      <span>{question.question}</span>
                    </p>
                  </div>

                  {(question.postings ?? []).length > 0 ? (
                    <div className="space-y-1.5">
                      <p className="text-[13px] text-muted-foreground">
                        Postings using this phrase
                      </p>
                      <ul className="space-y-1">
                        {(question.postings ?? []).map((posting) => (
                          <li key={posting.id} className="text-sm">
                            <Link
                              to={`/postings/${posting.id}`}
                              state={{ from: "/review" }}
                              className="rounded-sm font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
                            >
                              {posting.title}
                              <span className="font-normal text-muted-foreground">
                                {" "}
                                · {posting.company}
                              </span>
                            </Link>
                          </li>
                        ))}
                      </ul>
                    </div>
                  ) : null}

                  <div className="flex flex-wrap items-center gap-2">
                    {ANSWER_ACTIONS.map((action, actionIndex) => {
                      const busy =
                        savingHere && saving?.answer === action.answer;
                      return (
                        <Button
                          key={action.answer}
                          ref={
                            actionIndex === 0
                              ? (node) => {
                                  if (node) {
                                    firstButtonRefs.current.set(
                                      question.key,
                                      node,
                                    );
                                  } else {
                                    firstButtonRefs.current.delete(question.key);
                                  }
                                }
                              : undefined
                          }
                          variant={action.variant}
                          size="sm"
                          disabled={saving !== null}
                          onClick={() => void handleAnswer(question, action.answer)}
                        >
                          {busy ? (
                            <Loader2 className="animate-spin" aria-hidden="true" />
                          ) : null}
                          {action.label}
                        </Button>
                      );
                    })}
                  </div>
                </article>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
