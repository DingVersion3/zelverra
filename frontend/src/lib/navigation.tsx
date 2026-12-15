import type { LucideIcon } from "lucide-react";
import {
  Bell,
  Building2,
  CircleHelp,
  Cpu,
  Database,
  FileText,
  FileUp,
  Ghost,
  HardDrive,
  Home,
  ListChecks,
  Rss,
  ShieldCheck,
  Target,
} from "lucide-react";

export interface NavItem {
  title: string;
  path: string;
  icon: LucideIcon;
  phase: number;
}

/** Items in the main navigation group. */
export const mainNav: NavItem[] = [
  { title: "Home", path: "/", icon: Home, phase: 5 },
  { title: "Postings", path: "/postings", icon: FileText, phase: 1 },
  { title: "Review queue", path: "/review", icon: CircleHelp, phase: 5 },
  { title: "Tracker", path: "/tracker", icon: Target, phase: 5 },
  { title: "Ghost and evergreen", path: "/ghost", icon: Ghost, phase: 6 },
  { title: "Fact bank", path: "/fact-bank", icon: Database, phase: 4 },
];

/** Items in the expandable Settings group. */
export const settingsNav: NavItem[] = [
  { title: "Rules", path: "/settings/rules", icon: ListChecks, phase: 2 },
  { title: "Companies", path: "/settings/companies", icon: Building2, phase: 2 },
  { title: "Sources", path: "/settings/sources", icon: Rss, phase: 1 },
  { title: "AI providers", path: "/settings/ai-providers", icon: Cpu, phase: 3 },
  { title: "Local model", path: "/settings/local-model", icon: HardDrive, phase: 7 },
  { title: "Alerts", path: "/settings/alerts", icon: Bell, phase: 8 },
  { title: "Tracking and data", path: "/settings/tracking", icon: ShieldCheck, phase: 5 },
];

/**
 * The resume import screen is not in the sidebar. It is linked from Fact bank
 * and from first run once those screens land.
 */
export const importItem: NavItem = {
  title: "Resume import",
  path: "/import",
  icon: FileUp,
  phase: 4,
};

/** Every route the app registers, in order. */
export const allNavItems: NavItem[] = [...mainNav, ...settingsNav, importItem];
