import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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
  it("renders links and the keyboard-reachable copy target at the top of the page", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    await renderTrail({ copyValue: "team/", segments: [{ href: "/s/work", label: "work" }, { label: "team/" }] });

    const main = screen.getByRole("main");
    const trail = within(main).getByRole("navigation", { name: "Path location" });
    expect(within(trail).getByRole("link", { name: "work" }).getAttribute("href")).toBe("/s/work");
    expect(within(trail).getByText("team/").getAttribute("aria-current")).toBe("page");
    expect(trail.querySelectorAll('[aria-current="page"]')).toHaveLength(1);
    expect(screen.queryByText("Location", { exact: true })).toBeNull();

    const copy = within(main).getByRole("button", { name: "Copy path" });
    expect(copy.closest("li")).toBe(within(trail).getByText("team/").closest("li"));
    copy.focus();
    expect(document.activeElement).toBe(copy);
    fireEvent.click(copy);
    await waitFor(() => expect(writeText).toHaveBeenCalledWith("team/"));
  });

  it("shows only the root segment at home without a copy action", async () => {
    await renderTrail({ segments: [{ label: "Record" }] });

    const trail = screen.getByRole("navigation", { name: "Path location" });
    expect(within(trail).getByText("Record")).toBeTruthy();
    expect(within(trail).queryByRole("link")).toBeNull();
    expect(screen.queryByRole("button", { name: "Copy path" })).toBeNull();
  });

  it("keeps every segment available on a deep trail", async () => {
    const segments = Array.from({ length: 10 }, (_, index) => ({ href: `/s/work/part-${index}`, label: `part-${index}` }));
    await renderTrail({ segments });

    const trail = screen.getByRole("navigation", { name: "Path location" });
    expect(within(trail).getAllByRole("link")).toHaveLength(9);
    expect(within(trail).getByText("part-9").getAttribute("aria-current")).toBe("page");
  });
});
