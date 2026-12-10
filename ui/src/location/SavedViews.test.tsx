import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { storageListQuery } from "../api/v1/storage";
import { archive, archiveRoot, page } from "../test/v1";
import type { PinnedView } from "../views/model";
import { SavedViews } from "./SavedViews";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const one: PinnedView = { slug: "one-run", title: "A results folder and its run", query: "view=paths&q=path%3Asigma%2Fresults-1%2F" };
const grouped: PinnedView = { slug: "by-stage", title: "Work and results", answer: "results 34 TiB · work 21 TiB", query: "view=paths&group=t:stage" };
const recent: PinnedView = { slug: "recent", title: "Most recent runs", answer: "1,446 results folders", query: "view=paths&sort=-size" };

function renderViews(views: PinnedView[]) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const asked: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request) => {
    const url = new URL(String(input), "http://varve.test");
    asked.push(url.pathname.replace("/api/v1", ""));
    if (url.pathname.endsWith("/paths/query")) return Response.json({ ...page([{ ...archiveRoot, path: "sigma/results-1/" }]), groups: {} });
    if (url.pathname.endsWith("/path")) return Response.json({ ...archiveRoot, path: "sigma/results-1/", description: "Latest recorded run failed in ALIGN.", attributes: {} });
    return Response.json(page([]));
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(storageListQuery.queryKey, [archive]);
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}><SavedViews base="/s/archive" kind="bucket" resource={{ id: archive.id, slug: archive.slug }} views={views} /></QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  return asked;
}

it("draws the first saved view, a list, as its first path with its record and the command that prints it, and the next as cards that read nothing", async () => {
  const asked = renderViews([one, grouped, recent]);

  const section = within(await screen.findByRole("region", { name: "Saved views" }));
  const path = await section.findByRole("link", { name: "sigma/results-1/" });
  expect(path.getAttribute("href")).toMatch(/^\/s\/archive\/sigma\/results-1\/?$/);
  expect(section.getByText("Latest recorded run failed in ALIGN.")).toBeTruthy();
  // The command on the card prints the path the card shows.
  expect(section.getByTitle("varve show archive:sigma/results-1/").textContent).toBe("$ varve show archive:sigma/results-1/");
  expect(section.getByRole("link", { name: "A results folder and its run" }).getAttribute("href")).toContain("view=paths");

  // The others are links to their views, each with the line its view stores.
  const cards = section.getAllByRole("listitem").map((item) => item.textContent);
  expect(cards).toEqual(["Work and resultsresults 34 TiB · work 21 TiB", "Most recent runs1,446 results folders"]);
  expect(section.getByRole("link", { name: /Work and results/ }).getAttribute("href")).toBe("/s/archive?view=paths&group=t%3Astage");
  expect(section.getByRole("link", { name: "All 3 saved views →" }).getAttribute("href")).toBe("/s/archive?view=paths");
  // One query for the first view's first row and one read of that path: no card asks anything.
  await waitFor(() => expect(asked.filter((path) => path === "/paths/query")).toHaveLength(1));
  // Beside it, the root's own read, which the page has already made, says which facts the storage leads with.
  expect(asked.filter((path) => path.endsWith("/path"))).toHaveLength(2);
});

it("draws a first view that groups as a card like the others, reading nothing, and nothing at all with no saved view", async () => {
  const asked = renderViews([grouped, recent]);
  const section = within(await screen.findByRole("region", { name: "Saved views" }));
  expect(section.getAllByRole("listitem")).toHaveLength(2);
  expect(section.queryByText(/^varve show/)).toBeNull();
  expect(asked.filter((path) => path === "/paths/query" || path.endsWith("/path"))).toEqual([]);
  cleanup();

  renderViews([]);
  expect(screen.queryByRole("region", { name: "Saved views" })).toBeNull();
});
