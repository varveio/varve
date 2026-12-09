import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { resourceHref } from "../navigation";
import { LocationLink } from "./LocationLink";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

function renderLink(href: string, current = "/") {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: () => <LocationLink href={href}>Open the place</LocationLink> });
  const index = createRoute({ getParentRoute: () => root, path: "/" });
  const target = createRoute({ getParentRoute: () => root, path: "/s/$slug/$" });
  const router = createRouter({ routeTree: root.addChildren([index, target]), history: createMemoryHistory({ initialEntries: [current] }), trailingSlash: "preserve" });
  render(<RouterProvider router={router} />);
  return router;
}

it("does not announce an ancestor or partial-search link as the current page", async () => {
  renderLink("/", "/?view=inside");
  const link = await screen.findByRole("link", { name: "Open the place" });
  expect(link.hasAttribute("aria-current")).toBe(false);
});

it.each(["reports/", "a%2Fb", "space #?%/résumé", "a//b", "/leading/", "a///b/", "//", "a/./b", "a/../b"])("routes the Bucket key %s without changing its bytes", async (key) => {
  const href = resourceHref("bucket", "archive", key, { view: "files" });
  const router = renderLink(href);
  const link = await screen.findByRole("link", { name: "Open the place" });
  expect(link.getAttribute("href")).toBe(href);
  expect(fireEvent.click(link)).toBe(false);
  await waitFor(() => expect(router.state.location.href).toBe(href));
});
