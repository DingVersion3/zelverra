import { useEffect, useId, useRef, useState, type KeyboardEvent, type Ref } from "react";
import { Loader2, Plus } from "lucide-react";

import {
  CompanyService,
  CompanyTier,
  type CompanyMatch,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/errors";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { postingsLabel, tierLabel } from "./tiers";

/** How long typing must pause before suggestions are fetched. */
const SEARCH_DELAY_MS = 200;

interface CompanyAddFieldProps {
  /** Visible label for the text field. */
  label: string;
  placeholder: string;
  /** Text on the add button. */
  submitLabel: string;
  /** True while any company change is saving: the field can't add then. */
  busy: boolean;
  /** True while this field's own add is saving, to show a spinner. */
  adding: boolean;
  /** Adds the company; rejects with the backend error when it can't. */
  onAdd: (name: string) => Promise<void>;
  inputRef?: Ref<HTMLInputElement>;
}

/**
 * A text field that adds a company to a list. As the user types it suggests
 * company names already seen in postings (an ARIA combobox with a listbox
 * popup), showing each one's postings count and current tier. Free text is
 * allowed: Enter adds the highlighted suggestion, or the typed text when
 * nothing is highlighted.
 */
export function CompanyAddField({
  label,
  placeholder,
  submitLabel,
  busy,
  adding,
  onAdd,
  inputRef,
}: CompanyAddFieldProps) {
  const id = useId();
  const inputId = `${id}-input`;
  const listboxId = `${id}-listbox`;
  const errorId = `${id}-error`;
  const optionId = (index: number) => `${id}-option-${index}`;

  const [text, setText] = useState("");
  const [open, setOpen] = useState(false);
  const [matches, setMatches] = useState<CompanyMatch[]>([]);
  const [active, setActive] = useState(-1);
  const [searchFailed, setSearchFailed] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Typing waits for a pause; opening the list by key or click searches at once.
  const delayRef = useRef(SEARCH_DELAY_MS);

  useEffect(() => {
    if (!open) return;
    let stale = false;
    const timer = window.setTimeout(() => {
      CompanyService.SearchCompanies(text).then(
        (result) => {
          if (stale) return;
          setMatches(result ?? []);
          setSearchFailed(false);
          setActive(-1);
        },
        () => {
          if (stale) return;
          setMatches([]);
          setSearchFailed(true);
          setActive(-1);
        },
      );
    }, delayRef.current);
    return () => {
      stale = true;
      window.clearTimeout(timer);
    };
  }, [text, open]);

  // Keep the highlighted suggestion in view as the arrow keys move it.
  useEffect(() => {
    if (active < 0) return;
    document
      .getElementById(`${id}-option-${active}`)
      ?.scrollIntoView({ block: "nearest" });
  }, [active, id]);

  const expanded = open && matches.length > 0;

  const openList = () => {
    if (open) return;
    delayRef.current = 0;
    setOpen(true);
  };

  const closeList = () => {
    setOpen(false);
    setMatches([]);
    setActive(-1);
    setSearchFailed(false);
  };

  const submit = async (name: string) => {
    const value = name.trim();
    if (!value || busy) return;
    setError(null);
    try {
      await onAdd(value);
      setText("");
      closeList();
    } catch (err) {
      setError(cleanError(err));
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    switch (event.key) {
      case "ArrowDown":
        event.preventDefault();
        if (!open) {
          openList();
        } else if (matches.length > 0) {
          setActive((current) => (current + 1) % matches.length);
        }
        break;
      case "ArrowUp":
        event.preventDefault();
        if (open && matches.length > 0) {
          setActive((current) =>
            current <= 0 ? matches.length - 1 : current - 1,
          );
        }
        break;
      case "Enter":
        event.preventDefault();
        if (expanded && active >= 0) {
          void submit(matches[active].name);
        } else {
          void submit(text);
        }
        break;
      case "Escape":
        if (open) {
          event.preventDefault();
          closeList();
        } else if (text) {
          event.preventDefault();
          setText("");
          setError(null);
        }
        break;
      case "Tab":
        closeList();
        break;
    }
  };

  // Read out by screen readers when suggestions appear.
  const statusText = expanded
    ? `${matches.length} ${matches.length === 1 ? "suggestion" : "suggestions"}. Use the up and down arrows to choose one.`
    : "";

  return (
    <div className="space-y-1.5">
      <Label htmlFor={inputId}>{label}</Label>
      <div className="flex items-start gap-2">
        <div className="relative flex-1">
          <Input
            ref={inputRef}
            id={inputId}
            role="combobox"
            aria-autocomplete="list"
            aria-expanded={expanded}
            aria-controls={listboxId}
            aria-activedescendant={
              expanded && active >= 0 ? optionId(active) : undefined
            }
            aria-invalid={error ? true : undefined}
            aria-describedby={error ? errorId : undefined}
            aria-busy={adding || undefined}
            autoComplete="off"
            spellCheck={false}
            placeholder={placeholder}
            value={text}
            readOnly={busy}
            className={cn(busy && "opacity-60")}
            onChange={(event) => {
              delayRef.current = SEARCH_DELAY_MS;
              setText(event.target.value);
              setOpen(true);
              setActive(-1);
              setError(null);
            }}
            onKeyDown={handleKeyDown}
            onClick={openList}
            onBlur={closeList}
          />
          <ul
            id={listboxId}
            role="listbox"
            aria-label={`${label}: suggestions`}
            hidden={!expanded}
            className="absolute top-full right-0 left-0 z-50 mt-1 max-h-64 overflow-y-auto rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-md"
          >
            {matches.map((match, index) => {
              const selected = index === active;
              return (
                <li
                  key={match.name}
                  id={optionId(index)}
                  role="option"
                  aria-selected={selected}
                  className={cn(
                    "flex cursor-pointer items-center gap-3 rounded-sm px-2 py-1.5 text-sm",
                    selected && "bg-accent text-accent-foreground",
                  )}
                  // Keep focus in the field so the click lands as a pick.
                  onMouseDown={(event) => event.preventDefault()}
                  onMouseMove={() => setActive(index)}
                  onClick={() => void submit(match.name)}
                >
                  <span className="min-w-0 flex-1 truncate">{match.name}</span>
                  <span
                    className={cn(
                      "shrink-0 text-xs tabular-nums",
                      selected ? "text-accent-foreground" : "text-muted-foreground",
                    )}
                  >
                    {postingsLabel(match.postings)}
                  </span>
                  <Badge
                    variant={
                      match.tier === CompanyTier.TierBlocked
                        ? "destructive"
                        : "outline"
                    }
                    className={
                      match.tier === CompanyTier.TierBlocked
                        ? undefined
                        : "bg-background"
                    }
                  >
                    {tierLabel(match.tier)}
                  </Badge>
                </li>
              );
            })}
          </ul>
        </div>
        <Button
          type="button"
          variant="outline"
          disabled={busy || !text.trim()}
          onClick={() => void submit(text)}
        >
          {adding ? (
            <Loader2 className="animate-spin" aria-hidden="true" />
          ) : (
            <Plus aria-hidden="true" />
          )}
          {submitLabel}
        </Button>
      </div>
      {open && searchFailed ? (
        <p role="status" className="text-xs text-muted-foreground">
          Couldn't load suggestions. You can still type a name and press Enter.
        </p>
      ) : null}
      {error ? (
        <p id={errorId} role="alert" className="text-sm text-destructive-text">
          {error}
        </p>
      ) : null}
      <span role="status" aria-live="polite" className="sr-only">
        {statusText}
      </span>
    </div>
  );
}
