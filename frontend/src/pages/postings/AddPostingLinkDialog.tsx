import { useEffect, useState } from "react";
import { Loader2 } from "lucide-react";

import {
  PostingService,
  type PostingSummary,
} from "../../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { cleanError } from "@/lib/postings";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

interface AddPostingLinkDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called with the added (or existing, de-duplicated) posting. */
  onAdded: (posting: PostingSummary) => void;
}

/**
 * Paste a link to a posting found anywhere. Links on Greenhouse, Lever, Ashby
 * and SmartRecruiters are read through their public APIs; any other site is
 * stored as typed, so Title and Company become required — the backend says so
 * in its error, which we show inline.
 */
export function AddPostingLinkDialog({
  open,
  onOpenChange,
  onAdded,
}: AddPostingLinkDialogProps) {
  const [url, setUrl] = useState("");
  const [title, setTitle] = useState("");
  const [company, setCompany] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setUrl("");
    setTitle("");
    setCompany("");
    setSubmitting(false);
    setError(null);
  }, [open]);

  const submit = async () => {
    setSubmitting(true);
    setError(null);
    try {
      const posting = await PostingService.AddPostingLink({
        url: url.trim(),
        title: title.trim(),
        company: company.trim(),
      });
      onOpenChange(false);
      onAdded(posting);
    } catch (err) {
      setError(cleanError(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Add link</DialogTitle>
          <DialogDescription>
            Paste a link to a posting you found anywhere.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="posting-link-url">
              Link<span className="text-destructive" aria-hidden="true"> *</span>
            </Label>
            <Input
              id="posting-link-url"
              type="url"
              placeholder="https://…"
              value={url}
              onChange={(event) => setUrl(event.target.value)}
              aria-invalid={Boolean(error)}
            />
          </div>

          <div className="space-y-2">
            <Label htmlFor="posting-link-title">Title</Label>
            <Input
              id="posting-link-title"
              value={title}
              placeholder="Job title"
              onChange={(event) => setTitle(event.target.value)}
            />
          </div>

          <div className="space-y-2">
            <Label htmlFor="posting-link-company">Company</Label>
            <Input
              id="posting-link-company"
              value={company}
              placeholder="Company name"
              onChange={(event) => setCompany(event.target.value)}
            />
          </div>

          <p className="text-xs text-muted-foreground">
            Needed if the link isn&apos;t on Greenhouse, Lever, Ashby or
            SmartRecruiters.
          </p>
        </div>

        {error ? (
          <p
            role="alert"
            className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-destructive-text"
          >
            {error}
          </p>
        ) : null}

        <DialogFooter>
          <Button
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={submitting}
          >
            Cancel
          </Button>
          <Button onClick={() => void submit()} disabled={submitting || !url.trim()}>
            {submitting ? (
              <Loader2 className="animate-spin" aria-hidden="true" />
            ) : null}
            Add posting
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
