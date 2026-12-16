import { Plus, X } from "lucide-react";

import type {
  Contact,
  ContactLink,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { Button } from "@/components/ui/button";
import { Field } from "./Field";

interface ContactFormProps {
  value: Contact;
  onChange: (value: Contact) => void;
  disabled?: boolean;
}

const emptyLink = (): ContactLink => ({ label: "", url: "" });

/**
 * The contact form: name, email, phone, location and a list of labelled
 * links. Pure form state — the caller owns the value and decides when to
 * save, so the resume import screen can reuse it to correct a draft.
 */
export function ContactForm({ value, onChange, disabled }: ContactFormProps) {
  const links = value.links ?? [];

  const set = (patch: Partial<Contact>) => onChange({ ...value, ...patch });
  const setLink = (index: number, patch: Partial<ContactLink>) =>
    set({
      links: links.map((link, i) => (i === index ? { ...link, ...patch } : link)),
    });
  const addLink = () => set({ links: [...links, emptyLink()] });
  const removeLink = (index: number) =>
    set({ links: links.filter((_, i) => i !== index) });

  return (
    <div className="space-y-5">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="Full name"
          value={value.fullName}
          onChange={(fullName) => set({ fullName })}
          disabled={disabled}
        />
        <Field
          label="Email"
          type="email"
          value={value.email}
          onChange={(email) => set({ email })}
          disabled={disabled}
        />
        <Field
          label="Phone"
          type="tel"
          value={value.phone}
          onChange={(phone) => set({ phone })}
          disabled={disabled}
        />
        <Field
          label="Location"
          value={value.location}
          onChange={(location) => set({ location })}
          disabled={disabled}
        />
      </div>

      <div className="space-y-2">
        <span className="text-sm font-medium leading-none">Links</span>
        {links.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No links yet. Add a portfolio, GitHub or another profile.
          </p>
        ) : (
          <ul className="space-y-3">
            {links.map((link, index) => (
              <li key={index} className="flex items-end gap-2">
                <div className="grid flex-1 gap-4 sm:grid-cols-2">
                  <Field
                    label="Label"
                    value={link.label}
                    placeholder="For example, GitHub"
                    disabled={disabled}
                    onChange={(label) => setLink(index, { label })}
                  />
                  <Field
                    label="URL"
                    type="url"
                    value={link.url}
                    placeholder="https://"
                    disabled={disabled}
                    onChange={(url) => setLink(index, { url })}
                  />
                </div>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={`Remove ${link.label || "link"}`}
                  disabled={disabled}
                  onClick={() => removeLink(index)}
                >
                  <X aria-hidden="true" />
                </Button>
              </li>
            ))}
          </ul>
        )}
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={disabled}
          onClick={addLink}
        >
          <Plus aria-hidden="true" />
          Add link
        </Button>
      </div>
    </div>
  );
}
