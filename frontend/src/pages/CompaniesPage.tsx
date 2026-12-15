import { Building2 } from "lucide-react";

import { PlaceholderPage } from "@/pages/PlaceholderPage";

/**
 * The Companies screen (/settings/companies). A shell until its phase 2 task
 * replaces it; the route is already wired in App.tsx.
 */
export function CompaniesPage() {
  return <PlaceholderPage title="Companies" phase={2} icon={Building2} />;
}
