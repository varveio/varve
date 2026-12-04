import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from "react";
import { useMediaQuery } from "../lib/use-mobile";

type Mode = "system" | "light" | "dark";
const key = "varve.color-scheme";
const ColorSchemeContext = createContext<{ mode: Mode; resolved: "light" | "dark"; setMode(mode: Mode): void } | null>(null);

function readMode(): Mode {
  try {
    const value = window.localStorage.getItem(key);
    return value === "light" || value === "dark" ? value : "system";
  } catch {
    return "system";
  }
}

/** ColorSchemeProvider follows the system or a browser preference without an inline startup script. */
export function ColorSchemeProvider({ children }: { children: ReactNode }) {
  const [mode, updateMode] = useState<Mode>(readMode);
  const systemDark = useMediaQuery("(prefers-color-scheme: dark)");
  const resolved = mode === "system" ? systemDark ? "dark" : "light" : mode;

  useLayoutEffect(() => {
    document.documentElement.classList.toggle("dark", resolved === "dark");
    document.documentElement.dataset.colorScheme = resolved;
  }, [resolved]);

  function setMode(next: Mode) {
    updateMode(next);
    try {
      window.localStorage.setItem(key, next);
    } catch {
      // Theme selection remains usable when browser storage is unavailable.
    }
  }

  return <ColorSchemeContext.Provider value={{ mode, resolved, setMode }}>{children}</ColorSchemeContext.Provider>;
}

/** useColorScheme reads the app's one scheme owner. */
export function useColorScheme() {
  const value = useContext(ColorSchemeContext);
  if (!value) throw new Error("Color scheme controls require ColorSchemeProvider");
  return value;
}
