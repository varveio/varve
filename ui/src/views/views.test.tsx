import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { type PinnedView, pinnedViews, viewAttribute, viewKeys, viewSlug } from "./model";
import { ViewsMenu } from "./Views";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("reads the views pinned on a storage root, leaving out what is not one", () => {
  expect(pinnedViews({
    "ui.view.failed-runs": JSON.stringify({ title: "Failed runs", note: "Latest attempt failed", query: "view=paths&t.outcome=failed" }),
    "ui.view.by-pipeline": JSON.stringify({ title: "By pipeline", query: "view=paths&group=t:pipeline" }),
    "ui.view.Bad": JSON.stringify({ title: "Bad slug", query: "" }),
    "ui.view.cli_runs.v2": JSON.stringify({ title: "From the CLI", query: "view=paths" }),
    "ui.view.no-title": JSON.stringify({ query: "view=paths" }),
    "ui.view.text": "Title\n?view=paths",
    "ui.featured-tags": "[]",
  })).toEqual([
    { slug: "by-pipeline", title: "By pipeline", query: "view=paths&group=t:pipeline" },
    { slug: "failed-runs", title: "Failed runs", note: "Latest attempt failed", query: "view=paths&t.outcome=failed" },
    { slug: "cli_runs.v2", title: "From the CLI", query: "view=paths" },
  ]);
  // An owner's order places views before those without one, which follow by title.
  expect(pinnedViews({
    "ui.view.a": JSON.stringify({ title: "Alpha", query: "view=paths" }),
    "ui.view.b": JSON.stringify({ title: "Beta", order: 2, query: "view=paths" }),
    "ui.view.c": JSON.stringify({ title: "Gamma", order: 1, query: "view=paths" }),
    "ui.view.d": JSON.stringify({ title: "Delta", order: "first", query: "view=paths" }),
  }).map((view) => view.title)).toEqual(["Gamma", "Beta", "Alpha", "Delta"]);
  expect(viewAttribute({ slug: "b", title: "B", order: 2, query: "view=paths" })).toEqual({ "ui.view.b": "{\"title\":\"B\",\"order\":2,\"query\":\"view=paths\"}" });
  expect(viewSlug("Where the space goes!", [])).toBe("where-the-space-goes");
  expect(viewSlug("Failed runs", ["failed-runs"])).toBe("failed-runs-2");
  expect(viewKeys({ "ui.view.ok": "{}", "ui.view.broken": "not a view", "ui.featured-tags": "[]" })).toEqual(["ok", "broken"]);
  expect(viewAttribute({ slug: "a", title: "A", query: "view=paths" })).toEqual({ "ui.view.a": "{\"title\":\"A\",\"query\":\"view=paths\"}" });
});

function renderMenu(registered: boolean, views: PinnedView[] = [{ slug: "old", title: "Old", query: "view=overview" }]) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const fetcher = vi.fn(async (_input: string | URL | Request, init?: RequestInit) => Response.json({
    created: false, registration: { storage_id: "bk_1", path: "", registered_at: "2026-12-06T00:00:00Z", updated_at: "2026-12-06T00:00:00Z", description: null, tags: {}, effective_tags: {}, attributes: JSON.parse(String(init?.body)).attributes, observation: null },
  }));
  vi.stubGlobal("fetch", fetcher);
  const root = createRootRoute({ component: () => <ViewsMenu base="/s/b/" query="view=paths&group=t:pipeline" registered={registered} storageID="bk_1" taken={["old", "by-pipeline"]} views={views} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);
  return { fetcher, router };
}

it("pins the view on screen as an attribute of the storage root, and opens a pinned view", async () => {
  // `by-pipeline` is taken by a key that is not a view, which pinning must not overwrite.
  const { fetcher, router } = renderMenu(true);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 pinned" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Pin this view…" }));
  await userEvent.type(await screen.findByRole("textbox", { name: "Title" }), "By pipeline");
  await userEvent.click(screen.getByRole("button", { name: "Pin" }));

  await waitFor(() => expect(fetcher).toHaveBeenCalled());
  const [address, init] = fetcher.mock.calls[0];
  expect(String(address)).toBe("/api/v1/storage/bk_1/path?path=");
  expect(init?.method).toBe("PATCH");
  expect(JSON.parse(String(init?.body))).toEqual({ attributes: { "ui.view.by-pipeline-2": "{\"title\":\"By pipeline\",\"query\":\"view=paths&group=t:pipeline\"}" } });

  await userEvent.click(screen.getByRole("button", { name: "Views, 1 pinned" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Old" }));
  await waitFor(() => expect(router.state.location.search).toEqual({ view: "overview" }));
});

it("explains that pinning needs the root registered, and writes nothing", async () => {
  const { fetcher } = renderMenu(false);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 pinned" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Pin this view…" }));
  expect((await screen.findByRole("dialog")).textContent).toContain("which is not registered yet");
  expect(screen.queryByRole("button", { name: "Pin" })).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});

it("keeps a view's place among the others when it is edited", async () => {
  const { fetcher } = renderMenu(true, [{ slug: "old", title: "Old", note: "Kept", order: 0.5, query: "view=overview" }]);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 pinned" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Edit or unpin" }));
  await userEvent.click(within(await screen.findByRole("menu", { name: "Edit or unpin" })).getByRole("menuitem", { name: "Old" }));
  const title = await screen.findByRole("textbox", { name: "Title" });
  await userEvent.clear(title);
  await userEvent.type(title, "Renamed");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));

  await waitFor(() => expect(fetcher).toHaveBeenCalled());
  expect(JSON.parse(String(fetcher.mock.calls[0][1]?.body))).toEqual({ attributes: { "ui.view.old": "{\"title\":\"Renamed\",\"note\":\"Kept\",\"order\":0.5,\"query\":\"view=overview\"}" } });
});
