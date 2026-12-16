import type { Education } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { Field } from "./Field";

interface EducationFormProps {
  value: Education;
  onChange: (value: Education) => void;
  disabled?: boolean;
}

/**
 * One school, course or certificate. Pure form state — the caller owns the
 * value and decides when to save.
 */
export function EducationForm({
  value,
  onChange,
  disabled,
}: EducationFormProps) {
  const set = (patch: Partial<Education>) => onChange({ ...value, ...patch });

  return (
    <div className="space-y-4">
      <Field
        label="School"
        value={value.school}
        disabled={disabled}
        onChange={(school) => set({ school })}
      />
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Degree"
          value={value.degree}
          placeholder="Associate"
          disabled={disabled}
          onChange={(degree) => set({ degree })}
        />
        <Field
          label="Field of study"
          value={value.field}
          placeholder="Computer Science"
          disabled={disabled}
          onChange={(field) => set({ field })}
        />
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Start"
          value={value.start}
          placeholder="2018"
          disabled={disabled}
          onChange={(start) => set({ start })}
        />
        <Field
          label="End"
          value={value.end}
          placeholder="2020"
          disabled={disabled}
          onChange={(end) => set({ end })}
        />
      </div>
    </div>
  );
}
