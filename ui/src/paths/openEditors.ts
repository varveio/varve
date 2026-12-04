import { createContext, useContext, useEffect } from "react";

/**
 * OpenEditorsContext lets a container count the metadata editors open inside it, so it can
 * refuse to replace them, and their unsaved drafts, while any is open.
 */
export const OpenEditorsContext = createContext<((delta: 1 | -1) => void) | null>(null);

/** useReportOpenEditor counts the calling editor as open while editing is true. */
export function useReportOpenEditor(editing: boolean) {
  const report = useContext(OpenEditorsContext);

  useEffect(() => {
    if (!editing || !report) return;

    report(1);
    return () => report(-1);
  }, [editing, report]);
}
