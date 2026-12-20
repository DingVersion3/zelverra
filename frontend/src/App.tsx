import { HashRouter, Navigate, Route, Routes, useParams } from "react-router";

import { Sidebar } from "@/components/sidebar";
import { SourceFailureBanner } from "@/components/SourceFailureBanner";
import { ThemeProvider, useTheme } from "@/components/theme-provider";
import { Toaster } from "@/components/ui/sonner";
import { allNavItems } from "@/lib/navigation";
import { ReviewCountProvider } from "@/lib/review-count";
import { SourcesRefreshProvider } from "@/lib/sources-refresh";
import { AiProvidersPage } from "@/pages/AiProvidersPage";
import { AlertsPage } from "@/pages/AlertsPage";
import { CompaniesPage } from "@/pages/CompaniesPage";
import { FactBankPage } from "@/pages/FactBankPage";
import { GhostPage } from "@/pages/GhostPage";
import { HomePage } from "@/pages/HomePage";
import { ImportPage } from "@/pages/ImportPage";
import { LocalModelPage } from "@/pages/LocalModelPage";
import { PlaceholderPage } from "@/pages/PlaceholderPage";
import { PostingDetailPage } from "@/pages/PostingDetailPage";
import { PostingsPage } from "@/pages/PostingsPage";
import { ReviewPage } from "@/pages/ReviewPage";
import { RulesPage } from "@/pages/RulesPage";
import { SourcesPage } from "@/pages/SourcesPage";
import { TrackerPage } from "@/pages/TrackerPage";
import { TrackingPage } from "@/pages/TrackingPage";

/** Screens that exist; every other nav item gets a placeholder. */
const pages: Record<string, () => React.JSX.Element> = {
  "/": HomePage,
  "/settings/sources": SourcesPage,
  "/settings/rules": RulesPage,
  "/settings/companies": CompaniesPage,
  "/settings/ai-providers": AiProvidersPage,
  "/settings/local-model": LocalModelPage,
  "/settings/alerts": AlertsPage,
  "/settings/tracking": TrackingPage,
  "/postings": PostingsPage,
  "/review": ReviewPage,
  "/tracker": TrackerPage,
  "/ghost": GhostPage,
  "/fact-bank": FactBankPage,
  "/import": ImportPage,
};

function PostingDetailRoute() {
  const { id } = useParams();
  return <PostingDetailPage key={id} />;
}

function AppShell() {
  const { resolvedTheme } = useTheme();

  return (
    <>
      <HashRouter>
        <ReviewCountProvider>
          <SourcesRefreshProvider>
            <div className="flex h-screen w-screen overflow-hidden bg-background text-foreground">
            <Sidebar />
            <main className="flex min-w-0 flex-1 flex-col">
              <SourceFailureBanner />
              <div className="flex-1 overflow-y-auto">
                <Routes>
                  {Object.entries(pages).map(([path, Page]) => (
                    <Route key={path} path={path} element={<Page />} />
                  ))}
                  <Route path="/postings/:id" element={<PostingDetailRoute />} />
                  {allNavItems
                    .filter((item) => !(item.path in pages))
                    .map((item) => (
                      <Route
                        key={item.path}
                        path={item.path}
                        element={
                          <PlaceholderPage
                            title={item.title}
                            phase={item.phase}
                            icon={item.icon}
                          />
                        }
                      />
                    ))}
                  <Route path="*" element={<Navigate to="/" replace />} />
                </Routes>
              </div>
            </main>
            </div>
          </SourcesRefreshProvider>
        </ReviewCountProvider>
      </HashRouter>
      <Toaster theme={resolvedTheme} />
    </>
  );
}

export default function App() {
  return (
    <ThemeProvider>
      <AppShell />
    </ThemeProvider>
  );
}
