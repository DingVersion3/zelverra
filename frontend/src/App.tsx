import { HashRouter, Navigate, Route, Routes } from "react-router";

import { Sidebar } from "@/components/sidebar";
import { ThemeProvider, useTheme } from "@/components/theme-provider";
import { Toaster } from "@/components/ui/sonner";
import { allNavItems } from "@/lib/navigation";
import { PlaceholderPage } from "@/pages/PlaceholderPage";

function AppShell() {
  const { resolvedTheme } = useTheme();

  return (
    <>
      <HashRouter>
        <div className="flex h-screen w-screen overflow-hidden bg-background text-foreground">
          <Sidebar />
          <main className="flex-1 overflow-y-auto">
            <Routes>
              {allNavItems.map((item) => (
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
          </main>
        </div>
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
