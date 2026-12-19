import type { ReactNode } from "react";
import { Link } from "react-router";
import { Clock3, Cpu, Loader2, SkipForward, TriangleAlert } from "lucide-react";

import {
  ExtractionState,
  FactField,
  type Ambiguity,
  type PostingFacts,
  ReviewAnswer,
  SeniorityLevel,
  type SkillCompare,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { formatDate, workModeLabel } from "@/lib/postings";
import { levelLabel } from "@/lib/rules";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";

interface FactsPanelProps {
  facts: PostingFacts;
  skills: SkillCompare;
  /** True while ReadPostingAgain is in flight. */
  reading: boolean;
  onReadAgain: () => void;
}

const FACT_LABELS: Partial<Record<FactField, string>> = {
  [FactField.FactSeniority]: "Seniority",
  [FactField.FactYears]: "Years required",
  [FactField.FactStack]: "Stack",
  [FactField.FactWorkModes]: "Work modes",
  [FactField.FactLocations]: "Locations",
  [FactField.FactSalary]: "Salary",
};

/** Split ambiguities into the ones about a named fact and the "other" ones. */
function splitAmbiguities(ambiguities: Ambiguity[] | null): {
  byField: Map<FactField, Ambiguity[]>;
  other: Ambiguity[];
} {
  const byField = new Map<FactField, Ambiguity[]>();
  const other: Ambiguity[] = [];
  for (const ambiguity of ambiguities ?? []) {
    if (ambiguity.field === FactField.FactOther) {
      other.push(ambiguity);
    } else {
      const list = byField.get(ambiguity.field) ?? [];
      list.push(ambiguity);
      byField.set(ambiguity.field, list);
    }
  }
  return { byField, other };
}

function AnswerLabel({
  answer,
  waiting,
}: {
  answer: ReviewAnswer;
  waiting: boolean;
}) {
  switch (answer) {
    case ReviewAnswer.AnswerFine:
      return <Badge variant="success">Fine with you</Badge>;
    case ReviewAnswer.AnswerRulesOut:
      return <Badge variant="destructive">Rules it out</Badge>;
    case ReviewAnswer.AnswerSkip:
      return <Badge variant="muted">Skipped</Badge>;
    default:
      if (!waiting) {
        return (
          <Badge
            variant="muted"
            title="This posting is hidden, closed or a duplicate, so this isn't asked."
          >
            <span aria-hidden="true">Not asked</span>
            <span className="sr-only">
              Not asked. This posting is hidden, closed or a duplicate, so this
              isn&apos;t asked.
            </span>
          </Badge>
        );
      }
      return (
        <Link
          to="/review"
          className="text-xs font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
        >
          Answer in the review queue
        </Link>
      );
  }
}

/**
 * The exact quoted phrase and plain-words question for one ambiguity, with the
 * user's review-queue answer once there is one.
 */
function AmbiguityNotes({ items }: { items: Ambiguity[] }) {
  if (items.length === 0) return null;
  return (
    <ul className="mt-2 space-y-1.5">
      {items.map((ambiguity) => (
        <li
          key={`${ambiguity.field}:${ambiguity.phrase}`}
          className="rounded-md bg-muted/60 px-3 py-2"
        >
          <p className="text-sm font-medium text-foreground">
            &ldquo;{ambiguity.phrase}&rdquo;
          </p>
          <p className="text-sm text-muted-foreground">{ambiguity.question}</p>
          <div className="mt-1.5">
            <AnswerLabel
              answer={ambiguity.answer}
              waiting={ambiguity.waiting}
            />
          </div>
        </li>
      ))}
    </ul>
  );
}

function FactRow({
  label,
  value,
  ambiguities,
}: {
  label: string;
  value: ReactNode;
  ambiguities: Ambiguity[];
}) {
  return (
    <div className="border-b border-border py-2.5">
      <div className="flex items-start justify-between gap-4">
        <dt className="pt-0.5 text-sm text-muted-foreground">{label}</dt>
        <dd className="text-right text-sm text-foreground">{value}</dd>
      </div>
      {ambiguities.length > 0 ? (
        <dd>
          <AmbiguityNotes items={ambiguities} />
        </dd>
      ) : null}
    </div>
  );
}

function StateNotice({
  icon: Icon,
  children,
}: {
  icon: typeof Cpu;
  children: ReactNode;
}) {
  return (
    <div className="flex items-start gap-3 rounded-lg border border-border bg-muted/40 px-4 py-3 text-sm">
      <Icon
        className="mt-0.5 size-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <div className="min-w-0 flex-1 text-foreground">{children}</div>
    </div>
  );
}

function SkillGroup({
  label,
  items,
  variant,
}: {
  label: string;
  items: string[];
  variant: "secondary" | "muted";
}) {
  return (
    <div role="group" aria-label={label} className="space-y-1.5">
      <p className="text-[13px] font-medium text-muted-foreground">{label}</p>
      {items.length > 0 ? (
        <div className="flex flex-wrap gap-1">
          {items.map((item) => (
            <Badge key={item} variant={variant}>
              {item}
            </Badge>
          ))}
        </div>
      ) : (
        <p className="text-[13px] text-muted-foreground">None</p>
      )}
    </div>
  );
}

function SkillsRow({ skills }: { skills: SkillCompare }) {
  return (
    <div className="border-b border-border py-2.5">
      <dt className="text-sm text-muted-foreground">Skills</dt>
      <dd className="mt-2 text-sm text-foreground">
        {skills.noSkills ? (
          <p>
            Add the skills you&apos;re applying with to compare.{" "}
            <Link
              to="/settings/rules"
              className="font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
            >
              Go to Rules
            </Link>
          </p>
        ) : (
          <div className="grid gap-3 sm:grid-cols-2">
            <SkillGroup
              label="Matched"
              items={skills.matched ?? []}
              variant="secondary"
            />
            <SkillGroup
              label="Missing"
              items={skills.missing ?? []}
              variant="muted"
            />
          </div>
        )}
      </dd>
    </div>
  );
}

/**
 * The facts panel on Posting detail, rendered from the backend's `PostingFacts`
 * state. It never computes or guesses facts: it only shows what the backend
 * returns, with a dash for anything a posting does not state.
 */
export function FactsPanel({
  facts,
  skills,
  reading,
  onReadAgain,
}: FactsPanelProps) {
  const state = facts.state;

  if (state === ExtractionState.ExtractionPending) {
    return (
      <StateNotice icon={Clock3}>
        Waiting for an AI model to read this posting.
      </StateNotice>
    );
  }

  if (state === ExtractionState.ExtractionFailed) {
    return (
      <StateNotice icon={TriangleAlert}>
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
          <p>
            <span className="font-medium">Reading failed:</span>{" "}
            {facts.error || "The model could not read this posting."}
          </p>
          <Button
            variant="outline"
            size="sm"
            onClick={onReadAgain}
            disabled={reading}
          >
            {reading ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : (
              <SkipForward className="size-3.5" aria-hidden="true" />
            )}
            Read again
          </Button>
        </div>
      </StateNotice>
    );
  }

  if (state === ExtractionState.ExtractionSkipped) {
    return (
      <StateNotice icon={SkipForward}>
        Your rules hid this posting before any AI call, so it wasn&apos;t read.
      </StateNotice>
    );
  }

  if (state === ExtractionState.ExtractionNoModel) {
    return (
      <StateNotice icon={Cpu}>
        No AI model is set up yet.{" "}
        <Link
          to="/settings/ai-providers"
          className="font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
        >
          Set up an AI model
        </Link>
      </StateNotice>
    );
  }

  // ExtractionDone: show the facts the backend returned, nothing more.
  const { byField, other } = splitAmbiguities(facts.ambiguities);
  const stack = facts.stack ?? [];
  // The backend writes years out ("No experience required", "6 months").
  const years = facts.yearsText || "—";

  return (
    <div className="space-y-2">
      <dl className="space-y-0">
        <FactRow
          label={FACT_LABELS[FactField.FactSeniority] ?? "Seniority"}
          value={facts.seniority ? levelLabel(facts.seniority as SeniorityLevel) : "—"}
          ambiguities={byField.get(FactField.FactSeniority) ?? []}
        />
        <FactRow
          label={FACT_LABELS[FactField.FactYears] ?? "Years required"}
          value={years}
          ambiguities={byField.get(FactField.FactYears) ?? []}
        />
        <FactRow
          label={FACT_LABELS[FactField.FactStack] ?? "Stack"}
          value={
            stack.length > 0 ? (
              <span className="flex flex-wrap justify-end gap-1">
                {stack.map((item) => (
                  <Badge key={item} variant="secondary">
                    {item}
                  </Badge>
                ))}
              </span>
            ) : (
              "—"
            )
          }
          ambiguities={byField.get(FactField.FactStack) ?? []}
        />
        <SkillsRow skills={skills} />
        <FactRow
          label={FACT_LABELS[FactField.FactWorkModes] ?? "Work modes"}
          value={
            (facts.workModes ?? []).map(workModeLabel).join(", ") || "—"
          }
          ambiguities={byField.get(FactField.FactWorkModes) ?? []}
        />
        <FactRow
          label={FACT_LABELS[FactField.FactLocations] ?? "Locations"}
          value={(facts.locations ?? []).join(", ") || "—"}
          ambiguities={byField.get(FactField.FactLocations) ?? []}
        />
        <FactRow
          label={FACT_LABELS[FactField.FactSalary] ?? "Salary"}
          value={facts.salary?.text || "Salary not found"}
          ambiguities={byField.get(FactField.FactSalary) ?? []}
        />
        {other.length > 0 ? (
          <div className="border-b border-border py-2.5">
            <div className="flex items-start justify-between gap-4">
              <dt className="pt-0.5 text-sm text-muted-foreground">Other</dt>
              <dd className="text-right text-sm text-muted-foreground">—</dd>
            </div>
            <dd>
              <AmbiguityNotes items={other} />
            </dd>
          </div>
        ) : null}
      </dl>

      <div className="flex flex-wrap items-center gap-x-6 gap-y-1 pt-1 text-sm text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <Cpu className="size-4" aria-hidden="true" />
          Read by {facts.model || "—"}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <Clock3 className="size-4" aria-hidden="true" />
          {formatDate(facts.extractedAt) || "—"}
        </span>
      </div>
    </div>
  );
}
