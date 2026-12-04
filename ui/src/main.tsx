import { CSPProvider } from "@base-ui/react/csp-provider";
import { ColorSchemeProvider } from "./app/ColorSchemeProvider";
import { TooltipProvider } from "./components/ui/tooltip";
import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { initializeSession, sessionEndedMessage, whenSessionEnds } from "./api/session";
import { queryClient } from "./app/query";
import { router } from "./app/router";
import { readCSPNonce } from "./csp";
import "./fonts";
import "./design.css";

const root = createRoot(document.getElementById("root")!);

function Providers({ children }: { children: React.ReactNode }) {
  return <StrictMode>
    <CSPProvider nonce={readCSPNonce(document)}>
      <ColorSchemeProvider><TooltipProvider>{children}</TooltipProvider></ColorSchemeProvider>
    </CSPProvider>
  </StrictMode>;
}

/**
 * showSessionError replaces the page with why it has no session. Pasting a launch URL into this tab
 * at its own path changes only the fragment, which loads nothing, so that change reloads the page.
 */
function showSessionError(message: string) {
  root.render(<Providers>
    <main className="session-error">
      <p>Session unavailable</p>
      <h1>Varve UI could not connect</h1>
      <p>{message}</p>
    </main>
  </Providers>);
  window.addEventListener("hashchange", () => window.location.reload(), { once: true });
}

void initializeSession()
  .then(() => {
    whenSessionEnds(() => showSessionError(sessionEndedMessage));
    root.render(<Providers>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </Providers>);
  })
  .catch((error: unknown) => showSessionError(error instanceof Error ? error.message : "Restart varve ui and use its launch URL."));
