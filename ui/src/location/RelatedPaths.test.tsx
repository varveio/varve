import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { storageListQuery } from "../api/v1/storage";
import { archive, work } from "../test/v1";
import { RelatedPaths, relatedLabel } from "./RelatedPaths";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderRelated(attributes: Record<string, unknown>) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  client.setQueryData(storageListQuery.queryKey, [archive, work]);
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}><RelatedPaths attributes={attributes} storageID={archive.id} /></QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
}

it("reads a key as words", () => {
  expect(relatedLabel("error.task-dir")).toBe("Error task directory");
  expect(relatedLabel("nextflow.work-dir")).toBe("Nextflow work directory");
  expect(relatedLabel("results_folder")).toBe("Results folder");
});

it("lists the attributes that name a path of the storage, each one link to it under its key as words, an error's marked as one", async () => {
  renderRelated({ "error.task-dir": "work/sigma/39/e2277/", "nextflow.work-dir": "work/sigma/", "nextflow.status": "failed", "my-core.homepage": "https://example.org/sigma", "ui.header-attributes": "[]" });

  const related = within(await screen.findByRole("region", { name: "Related paths" }));
  expect(related.getByRole("heading", { level: 3 }).textContent).toBe("Related paths 2");
  expect(related.getAllByRole("listitem").map((item) => item.textContent)).toEqual(["Error task directorywork/sigma/39/e2277/", "Nextflow work directorywork/sigma/"]);
  // The whole row is the link: its label and the path it opens; its title says the whole path it opens and the key.
  const links = related.getAllByRole("link");
  expect(links.map((link) => [link.className, link.textContent, link.getAttribute("data-kind"), link.getAttribute("title")])).toEqual([
    ["related-row", "Error task directorywork/sigma/39/e2277/", "error", "Open work/sigma/39/e2277/ (error.task-dir)"],
    ["related-row", "Nextflow work directorywork/sigma/", null, "Open work/sigma/ (nextflow.work-dir)"],
  ]);
  expect(links[0].getAttribute("href")).toMatch(new RegExp(`^/s/${archive.slug}/work/sigma/39/e2277/?$`));
});

it("shows nothing for a path whose attributes name no other place", async () => {
  renderRelated({ "nextflow.status": "failed", "my-core.homepage": "https://example.org/sigma" });
  await new Promise((resolve) => setTimeout(resolve, 0));

  expect(screen.queryByRole("region", { name: "Related paths" })).toBeNull();
});

it("asks the inventory in use of every related path of the storage, and says of one it does not list that it is not there, in place of a link", async () => {
  const paths = ["a/", "b/", "c/", "d/", "e/", "gone/"];
  const usage = (path: string) => ({ kind: path === "gone/" ? null : "prefix", entry: null, children: [], subtree: { file_count: path === "gone/" ? 0 : 3 } });
  const asked: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const url = new URL(input, "http://varve.test");
    const path = url.searchParams.get("path") ?? "";
    if (url.pathname.endsWith("/usage")) asked.push(path);
    return Response.json(usage(path));
  }));
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(storageListQuery.queryKey, [archive, work]);
  const attributes = Object.fromEntries(paths.map((path, index) => [`run.dir-${index}-dir`, path]));
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}><RelatedPaths attributes={attributes} listed storageID={archive.id} /></QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const related = within(await screen.findByRole("region", { name: "Related paths" }));
  // The sixth is asked as the first is: none stays a link unasked.
  expect((await related.findByText("not in this inventory")).closest("li")?.textContent).toContain("gone/");
  expect([...new Set(asked)].sort()).toEqual([...paths].sort());
  expect(related.getAllByRole("link")).toHaveLength(5);
  vi.unstubAllGlobals();
});
