import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, within } from "@testing-library/react";
import type { ComponentProps } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LocationBreadcrumb } from "./LocationBreadcrumb";

async function renderTrail(props: ComponentProps<typeof LocationBreadcrumb>) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: () => <main><LocationBreadcrumb {...props} /></main> });
  const path = createRoute({ getParentRoute: () => root, path: "/$" });
  const router = createRouter({ routeTree: root.addChildren([path]), history: createMemoryHistory({ initialEntries: ["/s/work/team"] }) });
  await router.load();
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);
  return router;
}


afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("LocationBreadcrumb", () => {
  it("renders each place above as a link and the last segment as the page, with no copy button of its own", async () => {
    await renderTrail({ segments: [{ href: "/s/work", label: "work" }, { label: "team/" }] });

    const trail = within(screen.getByRole("main")).getByRole("navigation", { name: "Path location" });
    expect(within(trail).getByRole("link", { name: "work" }).getAttribute("href")).toBe("/s/work");
    expect(within(trail).getByText("team/").getAttribute("aria-current")).toBe("page");
    expect(trail.querySelectorAll('[aria-current="page"]')).toHaveLength(1);
    // The page's title copies its path.
    expect(screen.queryByRole("button", { name: "Copy path" })).toBeNull();
  });

  it("links every segment where they are the places above the page, and shows nothing with none", async () => {
    await renderTrail({ ancestors: true, segments: [{ href: "/s/work", label: "work" }, { href: "/s/work/team", label: "team" }] });

    const trail = screen.getByRole("navigation", { name: "Path location" });
    expect(within(trail).getAllByRole("link").map((link) => link.textContent)).toEqual(["work", "team"]);
    expect(trail.querySelector("span[aria-current]")).toBeNull();
    cleanup();

    await renderTrail({ ancestors: true, segments: [] });
    expect(screen.queryByRole("navigation", { name: "Path location" })).toBeNull();
  });

  it("shows only the root segment at home", async () => {
    await renderTrail({ segments: [{ label: "Record" }] });

    const trail = screen.getByRole("navigation", { name: "Path location" });
    expect(within(trail).getByText("Record")).toBeTruthy();
    expect(within(trail).queryByRole("link")).toBeNull();
  });

  it("keeps every segment available on a deep trail", async () => {
    const segments = Array.from({ length: 10 }, (_, index) => ({ href: `/s/work/part-${index}`, label: `part-${index}` }));
    await renderTrail({ segments });

    const trail = screen.getByRole("navigation", { name: "Path location" });
    expect(within(trail).getAllByRole("link")).toHaveLength(9);
    expect(within(trail).getByText("part-9").getAttribute("aria-current")).toBe("page");
  });
});
