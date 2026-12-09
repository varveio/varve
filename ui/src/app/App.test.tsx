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
  ["/add-storage", false, "Add storage · Varve"],
  ["/inventories", false, "Inventories · Varve"],
  ["/inventories/archive", false, "Inventories · Varve"],
  // A read-only server shows ReadOnlyPage there, and names it.
  ["/add-storage", true, "Read-only · Varve"],
  ["/settings", true, "Read-only · Varve"],
  ["/setup", true, "Read-only · Varve"],
  ["/inventories", true, "Inventories · Varve"],
])("titles %s, read-only %s, as %s", async (address, readOnly, title) => {
  window.history.replaceState(null, "", address);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({ matches: false, media, onchange: null, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }));
  fakeAPI(storyAnswers({ readOnly }));
  const root = createRootRoute({ component: App });
  const page = createRoute({ getParentRoute: () => root, path: "/$", component: () => null });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: [address] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);

  await vi.waitFor(() => expect(document.title).toBe(title));
});

it("keeps focus where it is when a typed address loses its trailing slash, and moves it to a new page", async () => {
  window.history.replaceState(null, "", "/s/root/");
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.spyOn(window, "matchMedia").mockImplementation((media) => ({ matches: false, media, onchange: null, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }));
  fakeAPI(storyAnswers());
  const root = createRootRoute({ component: App });
  const page = createRoute({ getParentRoute: () => root, path: "/$", component: () => <input aria-label="Columns" /> });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: ["/s/root/"] }) });
  const view = render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);

  const input = await view.findByRole("textbox", { name: "Columns" });
  input.focus();
  await router.navigate({ href: "/s/root?view=paths" });
  expect(document.activeElement).toBe(input);
  await router.navigate({ href: "/s/other" });
  await vi.waitFor(() => expect(document.activeElement?.id).toBe("main-content"));
});
