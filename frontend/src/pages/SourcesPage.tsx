import { PageHeader } from "@/components/PageHeader";
import { SourcesSettings } from "@/components/sources/SourcesSettings";

/**
 * The Sources screen (/settings/sources): the user's sources grouped by type,
 * with health, keys and the add / edit / remove / check actions.
 */
export function SourcesPage() {
  return (
    <SourcesSettings
      header={
        <PageHeader
          title="Sources"
          description="Where Zelverra finds job postings."
          className="mb-0"
        />
      }
    />
  );
}
