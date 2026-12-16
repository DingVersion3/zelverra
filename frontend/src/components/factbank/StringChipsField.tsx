import { useId, useState, type KeyboardEvent } from "react";
import { Plus, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

interface StringChipsFieldProps {
  label: string;
  value: string[];
  onChange: (value: string[]) => void;
  placeholder?: string;
  disabled?: boolean;
  addLabel?: string;
}

/**
 * A list of short strings shown as chips, with an add field. Enter adds the
 * typed text; Backspace on an empty field removes the last chip. Used for a
 * project's stack and, in a slimmer form, the skills section.
 */
export function StringChipsField({
  label,
  value,
  onChange,
  placeholder,
  disabled,
  addLabel = "Add",
}: StringChipsFieldProps) {
  const id = useId();
  const inputId = `${id}-input`;
  const [text, setText] = useState("");

  const add = () => {
    const item = text.trim();
    if (!item || disabled) return;
    setText("");
    if (value.includes(item)) return;
    onChange([...value, item]);
  };

  const remove = (item: string) => {
    if (disabled) return;
    onChange(value.filter((existing) => existing !== item));
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === "Enter") {
      event.preventDefault();
      add();
    } else if (event.key === "Backspace" && text === "" && value.length > 0) {
      onChange(value.slice(0, -1));
    }
  };

  return (
    <div className="space-y-1.5">
      <Label htmlFor={inputId}>{label}</Label>
      {value.length > 0 ? (
        <ul className="flex flex-wrap gap-2">
          {value.map((item) => (
            <li
              key={item}
              className="flex items-center gap-1 rounded-md border border-border bg-muted py-0.5 pr-0.5 pl-2 text-sm text-foreground"
            >
              <span className="truncate">{item}</span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="size-6 p-0 text-muted-foreground hover:text-foreground"
                aria-label={`Remove ${item}`}
                disabled={disabled}
                onClick={() => remove(item)}
              >
                <X aria-hidden="true" />
              </Button>
            </li>
          ))}
        </ul>
      ) : null}
      <div className="flex items-center gap-2">
        <Input
          id={inputId}
          value={text}
          placeholder={placeholder}
          disabled={disabled}
          onChange={(event) => setText(event.target.value)}
          onKeyDown={handleKeyDown}
        />
        <Button
          type="button"
          variant="outline"
          disabled={disabled || !text.trim()}
          onClick={add}
        >
          <Plus aria-hidden="true" />
          {addLabel}
        </Button>
      </div>
    </div>
  );
}
