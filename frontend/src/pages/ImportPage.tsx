import { PageHeader } from "@/components/PageHeader";
import { ImportSettings } from "@/components/import/ImportSettings";

/**
 * The Resume import screen (/import): import resumes and cover letters, have
 * a model read them into fact bank fields, and correct and save the draft.
 */
export function ImportPage() {
  return (
    <ImportSettings
      header={
        <PageHeader
          title="Resume import"
          description="Import your resume and cover letters, then have a model read them into your fact bank."
        />
      }
    />
  );
}
