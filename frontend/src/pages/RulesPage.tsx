import { PageHeader } from "@/components/PageHeader";
import { RulesSettings } from "@/components/rules/RulesSettings";

/**
 * The Rules screen (/settings/rules): the user's title words, seniority,
 * where they can work, keywords, skills and saved answers, with a summary of
 * what the rules show and hide.
 */
export function RulesPage() {
  return (
    <RulesSettings
      header={
        <PageHeader
          title="Rules"
          description="Choose which postings you see. Every change checks your postings again."
        />
      }
    />
  );
}
