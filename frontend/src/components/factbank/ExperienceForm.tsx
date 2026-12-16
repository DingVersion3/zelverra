import type { Experience } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { Field, TextAreaField } from "./Field";

interface ExperienceFormProps {
  value: Experience;
  onChange: (value: Experience) => void;
  disabled?: boolean;
}

/**
 * One job's fields. Pure form state — the caller owns the value and decides
 * when to save.
 */
export function ExperienceForm({
  value,
  onChange,
  disabled,
}: ExperienceFormProps) {
  const set = (patch: Partial<Experience>) => onChange({ ...value, ...patch });

  return (
    <div className="space-y-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Job title"
          value={value.title}
          disabled={disabled}
          onChange={(title) => set({ title })}
        />
        <Field
          label="Company"
          value={value.company}
          disabled={disabled}
          onChange={(company) => set({ company })}
        />
      </div>
      <div className="grid gap-4 sm:grid-cols-3">
        <Field
          label="Location"
          value={value.location}
          disabled={disabled}
          onChange={(location) => set({ location })}
        />
        <Field
          label="Start"
          value={value.start}
          placeholder="Mar 2022"
          disabled={disabled}
          onChange={(start) => set({ start })}
        />
        <Field
          label="End"
          value={value.end}
          placeholder="Present"
          disabled={disabled}
          onChange={(end) => set({ end })}
        />
      </div>
      <TextAreaField
        label="Summary"
        value={value.summary}
        disabled={disabled}
        onChange={(summary) => set({ summary })}
      />
    </div>
  );
}
