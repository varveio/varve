import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ColorSchemeProvider } from "./ColorSchemeProvider";
import { TooltipProvider } from "../components/ui/tooltip";
import { App } from "./App";
import { fakeAPI, storyAnswers } from "../test/v1";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

it("titles a machine address with an escaped segment by its machine and path", async () => {
  const address = "/s/devbox/a%20b";
  window.history.replaceState(null, "", address);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({ matches: false, media, onchange: null, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }));
  fakeAPI(storyAnswers());
  const root = createRootRoute({ component: App });
  const page = createRoute({ getParentRoute: () => root, path: "/s/$slug/$", component: () => null });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: [address] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);

  await vi.waitFor(() => expect(document.title).toBe("devbox › /a b · Varve"));
});

it.each([
  ["/add-storage", "Add storage · Varve"],
  ["/inventories", "Inventories · Varve"],
  ["/inventories/archive", "Inventories · Varve"],
])("titles %s as %s", async (address, title) => {
  window.history.replaceState(null, "", address);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({ matches: false, media, onchange: null, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }));
  fakeAPI(storyAnswers());
  const root = createRootRoute({ component: App });
  const page = createRoute({ getParentRoute: () => root, path: "/$", component: () => null });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: [address] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);

  await vi.waitFor(() => expect(document.title).toBe(title));
});
