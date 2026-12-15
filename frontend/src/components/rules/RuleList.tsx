import { useId, useRef, useState, type ReactNode } from "react";
import { Check, Pencil, Plus, X } from "lucide-react";

import {
  RulesService,
  type Rule,
  type RuleKind,
  type RulesView,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  postingCount,
  rulesOfKind,
  ruleError,
  type RulesRequest,
} from "@/lib/rules";

interface RuleListProps {
  kind: RuleKind;
  /** The list's heading, for example "Must not include". */
  title: string;
  /** Short help under the heading. */
  note?: ReactNode;
  /** The accessible name of the add input, for example "Add a title word". */
  inputLabel: string;
  placeholder: string;
  /** One sentence saying what an empty list means. */
  emptyText: string;
  /** A line under the list, such as how many postings match none of it. */
  footer?: ReactNode;
  /** Show how many postings each rule hides (exclude rules only). */
  showHides?: boolean;
  view: RulesView;
  /** Sends a RulesService call through the screen, which shows its result. */
  request: RulesRequest;
}

function hidesLabel(n: number): string {
  return n === 0 ? "Hides none" : `Hides ${postingCount(n)}`;
}

/**
 * One list of rules of a single kind. Add by typing and pressing Enter, edit
 * in place (Enter saves, Escape cancels), and remove with the shared confirm
 * dialog. Every change renders from the RulesView the backend returns.
 * Each list keeps its own busy flags, so lists work independently.
 */
export function RuleList({
  kind,
  title,
  note,
  inputLabel,
  placeholder,
  emptyText,
  footer,
  showHides = false,
  view,
  request,
}: RuleListProps) {
  const rules = rulesOfKind(view, kind);
  const baseId = useId();
  const headingId = `${baseId}-heading`;
  const addErrorId = `${baseId}-add-error`;
  const editErrorId = `${baseId}-edit-error`;

  const addInput = useRef<HTMLInputElement>(null);
  const editButtons = useRef(new Map<number, HTMLButtonElement>());

  const [value, setValue] = useState("");
  const [adding, setAdding] = useState(false);
  const [addError, setAddError] = useState<string | null>(null);

  const [editingId, setEditingId] = useState<number | null>(null);
  const [editValue, setEditValue] = useState("");
  const [editSaving, setEditSaving] = useState(false);
  const [editError, setEditError] = useState<string | null>(null);

  const [removingId, setRemovingId] = useState<number | null>(null);

  const focusLater = (target: () => HTMLElement | null | undefined) => {
    requestAnimationFrame(() => target()?.focus());
  };

  const handleAdd = async () => {
    if (adding) return;
    if (!value.trim()) {
      setAddError("Type something first.");
      return;
    }
    setAdding(true);
    setAddError(null);
    try {
      await request(() => RulesService.AddRule({ kind, value }));
      setValue("");
    } catch (err) {
      setAddError(ruleError(err));
    } finally {
      setAdding(false);
      focusLater(() => addInput.current);
    }
  };

  const startEdit = (rule: Rule) => {
    setEditingId(rule.id);
    setEditValue(rule.value);
    setEditError(null);
  };

  const stopEdit = (id: number) => {
    setEditingId(null);
    setEditValue("");
    setEditError(null);
    focusLater(() => editButtons.current.get(id));
  };

  const saveEdit = async (rule: Rule) => {
    if (editSaving) return;
    if (!editValue.trim()) {
      setEditError("Type something, or press Escape to keep it as it was.");
      return;
    }
    if (editValue.trim() === rule.value) {
      stopEdit(rule.id);
      return;
    }
    setEditSaving(true);
    setEditError(null);
    try {
      await request(() =>
        RulesService.UpdateRule(rule.id, { kind, value: editValue }),
      );
      stopEdit(rule.id);
    } catch (err) {
      setEditError(ruleError(err));
    } finally {
      setEditSaving(false);
    }
  };

  const handleRemove = async (rule: Rule) => {
    setRemovingId(rule.id);
    try {
      await request(() => RulesService.DeleteRule(rule.id));
      if (editingId === rule.id) setEditingId(null);
      // The row and its dialog are gone, so hand focus to the add input.
      focusLater(() => addInput.current);
    } catch (err) {
      throw new Error(ruleError(err));
    } finally {
      setRemovingId(null);
    }
  };

  return (
    <div className="space-y-3" role="group" aria-labelledby={headingId}>
      <div>
        <h3 id={headingId} className="text-sm font-semibold text-foreground">
          {title}
        </h3>
        {note ? (
          <p className="mt-1 text-sm text-muted-foreground">{note}</p>
        ) : null}
      </div>

      {rules.length === 0 ? (
        <p className="text-sm text-muted-foreground">{emptyText}</p>
      ) : (
        <ul className="divide-y divide-border rounded-md border border-border">
          {rules.map((rule) =>
            editingId === rule.id ? (
              <li key={rule.id} className="px-3 py-2">
                <div className="flex items-center gap-2">
                  <Input
                    value={editValue}
                    onChange={(event) => {
                      setEditValue(event.target.value);
                      setEditError(null);
                    }}
                    onKeyDown={(event) => {
                      if (event.key === "Enter") {
                        event.preventDefault();
                        void saveEdit(rule);
                      } else if (event.key === "Escape") {
                        event.preventDefault();
                        stopEdit(rule.id);
                      }
                    }}
                    readOnly={editSaving}
                    aria-busy={editSaving || undefined}
                    aria-label={`Edit ${rule.value}`}
                    aria-invalid={editError ? true : undefined}
                    aria-describedby={editError ? editErrorId : undefined}
                    className="h-8"
                    autoFocus
                  />
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => void saveEdit(rule)}
                    disabled={editSaving}
                  >
                    <Check aria-hidden="true" />
                    Save
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => stopEdit(rule.id)}
                    disabled={editSaving}
                  >
                    <X aria-hidden="true" />
                    Cancel
                  </Button>
                </div>
                {editError ? (
                  <p
                    id={editErrorId}
                    role="alert"
                    className="mt-1.5 text-sm text-destructive-text"
                  >
                    {editError}
                  </p>
                ) : null}
              </li>
            ) : (
              <li
                key={rule.id}
                className="flex min-h-11 items-center gap-2 py-1 pr-1 pl-3"
              >
                <span className="min-w-0 flex-1 truncate text-sm text-foreground">
                  {rule.value}
                </span>
                {showHides ? (
                  <span className="shrink-0 text-[13px] text-muted-foreground tabular-nums">
                    {hidesLabel(rule.filteredOut)}
                  </span>
                ) : null}
                <Button
                  ref={(node) => {
                    if (node) editButtons.current.set(rule.id, node);
                    else editButtons.current.delete(rule.id);
                  }}
                  variant="ghost"
                  size="sm"
                  onClick={() => startEdit(rule)}
                  aria-label={`Edit ${rule.value}`}
                  disabled={removingId === rule.id}
                >
                  <Pencil aria-hidden="true" />
                  Edit
                </Button>
                <ConfirmDialog
                  triggerLabel="Remove"
                  triggerAriaLabel={`Remove ${rule.value}`}
                  title="Remove this rule?"
                  description={
                    <>
                      <span className="font-semibold text-foreground">
                        {rule.value}
                      </span>{" "}
                      will be removed from “{title}”. Your postings are
                      checked again right away.
                    </>
                  }
                  onConfirm={() => handleRemove(rule)}
                  busy={removingId === rule.id}
                />
              </li>
            ),
          )}
        </ul>
      )}

      {footer ? (
        <p className="text-[13px] text-muted-foreground">{footer}</p>
      ) : null}

      <div>
        <div className="flex items-center gap-2">
          <Input
            ref={addInput}
            value={value}
            onChange={(event) => {
              setValue(event.target.value);
              setAddError(null);
            }}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                void handleAdd();
              }
            }}
            readOnly={adding}
            aria-busy={adding || undefined}
            placeholder={placeholder}
            aria-label={inputLabel}
            aria-invalid={addError ? true : undefined}
            aria-describedby={addError ? addErrorId : undefined}
          />
          <Button
            variant="outline"
            onClick={() => void handleAdd()}
            disabled={adding}
            aria-label={inputLabel}
          >
            <Plus aria-hidden="true" />
            Add
          </Button>
        </div>
        {addError ? (
          <p
            id={addErrorId}
            role="alert"
            className="mt-1.5 text-sm text-destructive-text"
          >
            {addError}
          </p>
        ) : null}
      </div>
    </div>
  );
}
