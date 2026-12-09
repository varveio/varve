import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { StorageNotFound } from "./StorageExplorer";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

function renderMissingStorage() {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: () => <StorageNotFound slug="gone" /> });
  const index = createRoute({ getParentRoute: () => root, path: "/" });
  const missing = createRoute({ getParentRoute: () => root, path: "/s/$slug" });
  const router = createRouter({ routeTree: root.addChildren([index, missing]), history: createMemoryHistory({ initialEntries: ["/s/gone"] }) });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);
  return router;
}

it("returns to the record through the router without a document navigation", async () => {
  const router = renderMissingStorage();
  const link = await screen.findByRole("button", { name: "Open the record" });
  expect(link.getAttribute("href")).toBe("/");
  expect(fireEvent.click(link)).toBe(false);
  await waitFor(() => expect(router.state.location.href).toBe("/"));
});

it.each(["ctrlKey", "metaKey", "shiftKey", "altKey"])("preserves browser handling for %s clicks", async (modifier) => {
  const router = renderMissingStorage();
  const link = await screen.findByRole("button", { name: "Open the record" });
  let intercepted = true;
  document.addEventListener("click", (event) => {
    intercepted = event.defaultPrevented;
    event.preventDefault(); // Do not ask jsdom to open the preserved browser navigation.
  }, { once: true });
  fireEvent.click(link, { [modifier]: true });
  expect(intercepted).toBe(false);
  expect(router.state.location.href).toBe("/s/gone");
});
