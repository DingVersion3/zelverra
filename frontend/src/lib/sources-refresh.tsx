import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useState,
  type ReactNode,
} from "react";

interface SourcesRefreshValue {
  /** Bump to make dependents re-read the backend. */
  version: number;
  /** Ask dependents (like the failure banner) to reload. */
  refresh: () => void;
}

const SourcesRefreshContext = createContext<SourcesRefreshValue>({
  version: 0,
  refresh: () => {},
});

/**
 * A tiny signal so the Sources screen can tell the failure banner to reload
 * after a user action (toggle off, remove, clear key) that the backend does
 * not announce with an event.
 */
export function SourcesRefreshProvider({ children }: { children: ReactNode }) {
  const [version, setVersion] = useState(0);
  const refresh = useCallback(() => setVersion((value) => value + 1), []);
  const value = useMemo(() => ({ version, refresh }), [version, refresh]);
  return (
    <SourcesRefreshContext.Provider value={value}>
      {children}
    </SourcesRefreshContext.Provider>
  );
}

export function useSourcesRefresh(): SourcesRefreshValue {
  return useContext(SourcesRefreshContext);
}
