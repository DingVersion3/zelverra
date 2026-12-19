import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

import { ReviewService } from "../../bindings/github.com/DingVersion3/zelverra/internal/services";

interface ReviewCountValue {
  /** Questions waiting, or null until the first count arrives. */
  count: number | null;
  /** Set the count at once after an answer, without waiting for a reload. */
  setCount: (count: number) => void;
  /** Ask the backend for the current waiting count. */
  refresh: () => Promise<void>;
}

const ReviewCountContext = createContext<ReviewCountValue>({
  count: null,
  setCount: () => {},
  refresh: async () => {},
});

/**
 * Shares the review queue's waiting count between the sidebar badge and the
 * Review queue screen, so answering a question updates the sidebar at once.
 */
export function ReviewCountProvider({ children }: { children: ReactNode }) {
  const [count, setCountState] = useState<number | null>(null);

  const setCount = useCallback((next: number) => setCountState(next), []);

  const refresh = useCallback(async () => {
    try {
      const next = await ReviewService.CountQuestions();
      setCountState(next);
    } catch {
      // The sidebar count is quiet; keep the last known number if a refresh
      // fails, and the review screen still shows its own error state.
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const value = useMemo(
    () => ({ count, setCount, refresh }),
    [count, setCount, refresh],
  );

  return (
    <ReviewCountContext.Provider value={value}>
      {children}
    </ReviewCountContext.Provider>
  );
}

export function useReviewCount(): ReviewCountValue {
  return useContext(ReviewCountContext);
}
