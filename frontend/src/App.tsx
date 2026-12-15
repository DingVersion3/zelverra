import { HashRouter, Navigate, Route, Routes } from "react-router";

import { Sidebar } from "@/components/sidebar";
import { SourceFailureBanner } from "@/components/SourceFailureBanner";
import { ThemeProvider, useTheme } from "@/components/theme-provider";
import { Toaster } from "@/components/ui/sonner";
import { allNavItems } from "@/lib/navigation";
import { SourcesRefreshProvider } from "@/lib/sources-refresh";
import { PlaceholderPage } from "@/pages/PlaceholderPage";
import { PostingDetailPage } from "@/pages/PostingDetailPage";
import { PostingsPage } from "@/pages/PostingsPage";
import { SourcesPage } from "@/pages/SourcesPage";

function AppShell() {
  const { resolvedTheme } = useTheme();

  return (
    <>
      <HashRouter>
        <SourcesRefreshProvider>
          <div className="flex h-screen w-screen overflow-hidden bg-background text-foreground">
            <Sidebar />
            <main className="flex min-w-0 flex-1 flex-col">
              <SourceFailureBanner />
              <div className="flex-1 overflow-y-auto">
                <Routes>
                  <Route path="/settings/sources" element={<SourcesPage />} />
                  <Route path="/postings" element={<PostingsPage />} />
                  <Route path="/postings/:id" element={<PostingDetailPage />} />
                  {allNavItems
                    .filter(
                      (item) =>
                        item.path !== "/settings/sources" &&
                        item.path !== "/postings",
                    )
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
