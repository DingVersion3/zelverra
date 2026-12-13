import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { toast } from "sonner";

import { SettingsService, Theme } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

type ResolvedTheme = "light" | "dark";

interface ThemeContextValue {
  /** The user's saved preference: system, light or dark. */
  theme: Theme;
  /** The theme actually applied after resolving "system" against the OS. */
  resolvedTheme: ResolvedTheme;
  /** Apply a preference immediately; saving failures surface as a toast. */
  setTheme: (theme: Theme) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

const MEDIA_QUERY = "(prefers-color-scheme: dark)";

function isTheme(value: Theme): value is Theme {
  return (
    value === Theme.ThemeSystem ||
    value === Theme.ThemeLight ||
    value === Theme.ThemeDark
  );
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  // Start on "system" so the first paint matches the OS and never flashes the
  // wrong theme while GetTheme() is in flight.
  const [theme, setThemeState] = useState<Theme>(Theme.ThemeSystem);
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia(MEDIA_QUERY).matches,
  );
  // Set once the user picks a theme so a late GetTheme() answer never
  // overwrites their choice.
  const userChosenRef = useRef(false);

  // Follow prefers-color-scheme live so "system" updates when the OS changes.
  useEffect(() => {
    const mql = window.matchMedia(MEDIA_QUERY);
    const onChange = (event: MediaQueryListEvent) => setSystemDark(event.matches);
    setSystemDark(mql.matches);
    mql.addEventListener("change", onChange);
    return () => mql.removeEventListener("change", onChange);
  }, []);

  // Load the saved preference once.
  useEffect(() => {
    let cancelled = false;
    SettingsService.GetTheme()
      .then((saved) => {
        if (!cancelled && !userChosenRef.current && isTheme(saved)) {
          setThemeState(saved);
        }
      })
      .catch(() => {
        // Keep the system theme, but never fail silently.
        if (!cancelled) {
          toast.error("Couldn't load your saved theme.");
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const resolvedTheme = useMemo<ResolvedTheme>(() => {
    if (theme === Theme.ThemeLight) return "light";
    if (theme === Theme.ThemeDark) return "dark";
    return systemDark ? "dark" : "light";
  }, [theme, systemDark]);

  // Apply the resolved theme to the root element.
  useEffect(() => {
    document.documentElement.classList.toggle("dark", resolvedTheme === "dark");
  }, [resolvedTheme]);

  const setTheme = useCallback((next: Theme) => {
    userChosenRef.current = true;
    setThemeState(next);
    SettingsService.SetTheme(next).catch(() => {
      toast.error("Couldn't save the theme. It will reset on the next start.");
    });
  }, []);

  const value = useMemo<ThemeContextValue>(
    () => ({ theme, resolvedTheme, setTheme }),
    [theme, resolvedTheme, setTheme],
  );

  return (
    <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>
  );
}

export function useTheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) {
    throw new Error("useTheme must be used within a ThemeProvider");
  }
  return ctx;
}
