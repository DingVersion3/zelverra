import type { Project } from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { Field, TextAreaField } from "./Field";
import { StringChipsField } from "./StringChipsField";

interface ProjectFormProps {
  value: Project;
  onChange: (value: Project) => void;
  disabled?: boolean;
}

/**
 * One project's fields. Pure form state — the caller owns the value and
 * decides when to save.
 */
export function ProjectForm({ value, onChange, disabled }: ProjectFormProps) {
  const set = (patch: Partial<Project>) => onChange({ ...value, ...patch });

  return (
    <div className="space-y-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Name"
          value={value.name}
          disabled={disabled}
          onChange={(name) => set({ name })}
        />
        <Field
          label="Link"
          type="url"
          value={value.url}
          placeholder="https://"
          disabled={disabled}
          onChange={(url) => set({ url })}
        />
      </div>
      <TextAreaField
        label="Summary"
        value={value.summary}
        disabled={disabled}
        onChange={(summary) => set({ summary })}
      />
      <StringChipsField
        label="Stack"
        value={value.stack ?? []}
        placeholder="For example, Go"
        disabled={disabled}
        onChange={(stack) => set({ stack })}
      />
    </div>
  );
}
