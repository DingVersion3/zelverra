import { ListChecks } from "lucide-react";

import { PlaceholderPage } from "@/pages/PlaceholderPage";

/**
 * The Rules screen (/settings/rules). A shell until its phase 2 task
 * replaces it; the route is already wired in App.tsx.
 */
export function RulesPage() {
  return <PlaceholderPage title="Rules" phase={2} icon={ListChecks} />;
}
