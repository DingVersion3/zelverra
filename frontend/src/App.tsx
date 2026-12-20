import { useCallback, useEffect, useState } from "react";
import { HashRouter, Navigate, Route, Routes, useParams } from "react-router";

import {
  FirstRunService,
  type FirstRunView,
} from "../bindings/github.com/DingVersion3/zelverra/internal/services";
import { Sidebar } from "@/components/sidebar";
import { SourceFailureBanner } from "@/components/SourceFailureBanner";
import { ThemeProvider, useTheme } from "@/components/theme-provider";
import { ErrorState } from "@/components/ErrorState";
import { LoadingSkeleton } from "@/components/LoadingSkeleton";
import { Toaster } from "@/components/ui/sonner";
import { allNavItems } from "@/lib/navigation";
import { ReviewCountProvider } from "@/lib/review-count";
import { SourcesRefreshProvider } from "@/lib/sources-refresh";
import { AiProvidersPage } from "@/pages/AiProvidersPage";
import { AlertsPage } from "@/pages/AlertsPage";
import { CompaniesPage } from "@/pages/CompaniesPage";
import { FactBankPage } from "@/pages/FactBankPage";
import { FirstRunSetup } from "@/pages/FirstRunPage";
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

function MainShell() {
  return (
    <ReviewCountProvider>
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
    </ReviewCountProvider>
  );
}

type FirstRunLoadState = "loading" | "error" | "ready";

function FirstRunGate() {
  const [loadState, setLoadState] = useState<FirstRunLoadState>("loading");
  const [view, setView] = useState<FirstRunView | null>(null);

  const load = useCallback(async () => {
    setLoadState("loading");
    try {
      setView(await FirstRunService.GetFirstRun());
      setLoadState("ready");
    } catch {
      setLoadState("error");
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  if (loadState === "loading") {
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-background p-6 text-foreground">
        <LoadingSkeleton lines={4} className="w-full max-w-md" />
      </div>
    );
  }

  if (loadState === "error" || !view) {
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-background p-6 text-foreground">
        <ErrorState
          className="w-full max-w-md"
          title="Couldn't load setup"
          message="Something went wrong checking where you are in setup. Try again."
          onRetry={() => void load()}
        />
      </div>
    );
  }

  if (!view.done) {
    return (
      <FirstRunSetup
        view={view}
        onViewChange={setView}
        onReload={() => void load()}
      />
    );
  }

  return <MainShell />;
}

function AppShell() {
  const { resolvedTheme } = useTheme();

  return (
    <>
      <HashRouter>
        <SourcesRefreshProvider>
          <FirstRunGate />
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
