import { PageHeader } from "@/components/PageHeader";
import { LocalModelSettings } from "@/components/localmodel/LocalModelSettings";

/**
 * The Local model screen (/settings/local-model): the hardware check, the
 * tier and matched model, where Ollama comes from, and turning the model on,
 * approving Ollama, watching downloads, cancelling and removing it.
 */
export function LocalModelPage() {
  return (
    <LocalModelSettings
      header={
        <PageHeader
          title="Local model"
          description="Run a model on this computer to read postings without sending them to the cloud."
        />
      }
    />
  );
}
