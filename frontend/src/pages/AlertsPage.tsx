import { PageHeader } from "@/components/PageHeader";
import { AlertsSettings } from "@/components/alerts/AlertsSettings";

/**
 * The Alerts settings screen (/settings/alerts): the alert status, the email
 * account, the daily digest time and which matches send an instant alert.
 */
export function AlertsPage() {
  return (
    <AlertsSettings
      header={
        <PageHeader
          title="Alerts"
          description="Email alerts for new job matches, sent from your own email account."
        />
      }
    />
  );
}
