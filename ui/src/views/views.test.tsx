import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { type SavedView, savedViews, VIEW_QUERY_MAX, viewAttribute, viewKeys, viewSlug, viewSummary } from "./model";
import { parseRecordSearch, parseSearch } from "../navigation";
import { OpenedView, openedView, ViewsMenu, ViewsStrip } from "./Views";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("reads the views saved on a storage root, leaving out what is not one", () => {
  expect(savedViews({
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
  expect(savedViews({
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

function renderMenu(registered: boolean, views: SavedView[] = [{ slug: "old", title: "Old", query: "view=overview" }], canSave = true) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const fetcher = vi.fn(async (_input: string | URL | Request, init?: RequestInit) => Response.json({
    created: false, registration: { storage_id: "bk_1", path: "", registered_at: "2026-12-06T00:00:00Z", updated_at: "2026-12-06T00:00:00Z", description: null, tags: {}, effective_tags: {}, attributes: JSON.parse(String(init?.body)).attributes, observation: null },
  }));
  vi.stubGlobal("fetch", fetcher);
  const root = createRootRoute({ component: () => <ViewsMenu base="/s/b/" canSave={canSave} query="view=paths&group=t:pipeline" registered={registered} storageID="bk_1" taken={["old", "by-pipeline"]} views={views} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);
  return { fetcher, router };
}

it("saves the view on screen as an attribute of the storage root, and opens a saved view", async () => {
  // `by-pipeline` is taken by a key that is not a view, which saving must not overwrite.
  const { fetcher, router } = renderMenu(true);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Save this view…" }));
  await userEvent.type(await screen.findByRole("textbox", { name: "Title" }), "By pipeline");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));

  await waitFor(() => expect(fetcher).toHaveBeenCalled());
  const [address, init] = fetcher.mock.calls[0];
  expect(String(address)).toBe("/api/v1/storage/bk_1/path?path=");
  expect(init?.method).toBe("PATCH");
  expect(JSON.parse(String(init?.body))).toEqual({ attributes: { "ui.view.by-pipeline-2": "{\"title\":\"By pipeline\",\"query\":\"view=paths&group=t:pipeline\"}" } });

  await userEvent.click(screen.getByRole("button", { name: "Views, 1 saved" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Old" }));
  await waitFor(() => expect(router.state.location.search).toEqual({ view: "overview" }));
});

it("explains that saving a view needs the root registered, and writes nothing", async () => {
  const { fetcher } = renderMenu(false);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Save this view…" }));
  expect((await screen.findByRole("dialog")).textContent).toContain("which is not registered yet");
  expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});

it("lists the saved views alone where saving is not offered, and is absent with none", async () => {
  const { fetcher, router } = renderMenu(true, undefined, false);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  const items = await screen.findAllByRole("menuitem");
  expect(items.map((item) => item.textContent)).toEqual(["Old"]);
  await userEvent.click(items[0]);
  await waitFor(() => expect(router.state.location.search).toEqual({ view: "overview" }));
  cleanup();

  const empty = renderMenu(true, [], false).router;
  await waitFor(() => expect(empty.state.resolvedLocation).toBeDefined());
  expect(screen.queryByRole("button", { name: /^Views/ })).toBeNull();
  expect(fetcher).not.toHaveBeenCalled();
});

it("keeps a view's place among the others when it is edited", async () => {
  const { fetcher } = renderMenu(true, [{ slug: "old", title: "Old", note: "Kept", order: 0.5, query: "view=overview" }]);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Edit or remove" }));
  await userEvent.click(within(await screen.findByRole("menu", { name: "Edit or remove" })).getByRole("menuitem", { name: "Old" }));
  const title = await screen.findByRole("textbox", { name: "Title" });
  await userEvent.clear(title);
  await userEvent.type(title, "Renamed");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));

  await waitFor(() => expect(fetcher).toHaveBeenCalled());
  expect(JSON.parse(String(fetcher.mock.calls[0][1]?.body))).toEqual({ attributes: { "ui.view.old": "{\"title\":\"Renamed\",\"note\":\"Kept\",\"order\":0.5,\"query\":\"view=overview\"}" } });
});

it("says what a view shows, a line for each part it sets", () => {
  expect(viewSummary("view=paths&q=direct%3Anextflow.run-outcome%3Afailed+%40nextflow.latest-status%3A*&sort=-size&group=t:my-core.pipeline&across=t:area&cols=t:tool,a:task.cpu-hours&row=tool")).toEqual([
    ["View", "Registered paths"],
    ["Filter", "nextflow.run-outcome (direct): failed · has @nextflow.latest-status"],
    ["Group", "pipeline × area"],
    ["Sort", "Size ↓"],
    ["Columns", "tool, cpu-hours"],
    ["Row", "tool"],
  ]);
  expect(viewSummary("sort=my-core.pipeline")).toEqual([["Sort", "pipeline ↑"]]);
  expect(viewSummary("view=paths&nest=1")).toEqual([["View", "Registered paths"], ["Show", "Nested"]]);
  // An Overview's filter is its files query.
  expect(viewSummary("view=overview&q=%40x%3A1&o.q=area%3Aresults+ext%3Abam")).toEqual([["View", "Overview"], ["Filter", "area: results · ext: bam"]]);
  expect(viewSummary("")).toEqual([["View", "This storage's page as it opens"]]);
  expect(VIEW_QUERY_MAX).toBe(8192);
});

it("shows saved views as one line of cards that open them in the current spelling", async () => {
  const views = [{ slug: "failed", title: "Failed runs, largest first", note: "Latest attempt failed", query: "view=paths&q=direct%3Anextflow.run-outcome%3Afailed&sort=-size" }];
  const root = createRootRoute({ component: () => <ViewsStrip base="/s/b/" views={views} /> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const card = await within(await screen.findByTestId("views-strip")).findByRole("link", { name: "Failed runs, largest first" });
  expect(card.getAttribute("title")).toBe("Failed runs, largest first\nLatest attempt failed");
  expect(card.getAttribute("href")).toBe("/s/b/?view=paths&sort=-size&q=direct%3Anextflow.run-outcome%3Afailed");
});

it("removes a saved view by clearing its attribute", async () => {
  const { fetcher } = renderMenu(true);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Edit or remove" }));
  await userEvent.click(within(await screen.findByRole("menu", { name: "Edit or remove" })).getByRole("menuitem", { name: "Old" }));
  await userEvent.click(within(await screen.findByRole("dialog", { name: "Edit saved view" })).getByRole("button", { name: "Remove" }));

  await waitFor(() => expect(fetcher).toHaveBeenCalled());
  expect(JSON.parse(String(fetcher.mock.calls[0][1]?.body))).toEqual({ attributes: { "ui.view.old": null } });
});

it("names the saved view an address shows and says its note, marks it among the cards, and gives a menu item its note as its hover", async () => {
  const failed: SavedView = { slug: "failed", title: "Failed runs", note: "Latest attempt failed; start with the largest.", question: "Which runs failed?", query: "view=paths&q=direct%3Arun.outcome%3Afailed&sort=-size" };
  const sized: SavedView = { slug: "sized", title: "Largest first", query: "view=paths&sort=-size" };
  const search = (query: string) => parseRecordSearch(parseSearch(query));
  // The address is the view's however its parameters are ordered, and no other's.
  expect(openedView([failed, sized], search("sort=-size&view=paths&q=direct%3Arun.outcome%3Afailed"))).toBe(failed);
  expect(openedView([failed, sized], search("view=paths&sort=-size"))).toBe(sized);
  expect(openedView([failed, sized], search("view=paths&sort=size"))).toBeUndefined();
  expect(openedView([failed, sized], search("view=paths"))).toBeUndefined();

  const root = createRootRoute({ component: () => <><ViewsStrip base="/s/b/" opened={sized} views={[failed, sized]} /><OpenedView view={failed} /><OpenedView view={sized} /></> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  const [first, second] = await screen.findAllByTestId("opened-view");
  expect(first.textContent).toBe("Saved view · Failed runs · Latest attempt failed; start with the largest.");
  // A view with no note is still named; a view's question is shown nowhere.
  expect(second.textContent).toBe("Saved view · Largest first");
  expect(document.body.textContent).not.toContain("Which runs failed?");
  const strip = within(screen.getByTestId("views-strip"));
  expect(strip.getByRole("link", { name: "Largest first" }).getAttribute("aria-current")).toBe("true");
  expect(strip.getByRole("link", { name: "Failed runs" }).getAttribute("aria-current")).toBeNull();
  cleanup();

  renderMenu(true, [failed], false);
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  expect((await screen.findByRole("menuitem", { name: "Failed runs" })).getAttribute("title")).toBe("Latest attempt failed; start with the largest.");
});

it("sums up the view in its dialog, with no raw address", async () => {
  renderMenu(true, []);
  await userEvent.click(await screen.findByRole("button", { name: "Views" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Save this view…" }));
  // A label and its value each, the labels dim.
  const summary = (await screen.findByText("Registered paths", { selector: "dd" })).closest("dl")!;
  expect(summary.getAttribute("aria-label")).toBe("What the view shows");
  expect([...summary.querySelectorAll("dt, dd")].map((item) => item.textContent)).toEqual(["View", "Registered paths", "Group", "pipeline"]);
  expect(screen.queryByText(/\?view=/)).toBeNull();
  expect(screen.getByText(/sees its saved views above its listing/)).toBeTruthy();
});
