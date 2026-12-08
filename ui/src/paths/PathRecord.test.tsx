import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { pathKeys } from "../api/v1/paths";
import { storageListQuery, type Storage } from "../api/v1/storage";
import { pathRecordQuery, type PathRow, type Tags } from "../explorer/legacyRows";
import { resourceHref, type RecordSearch } from "../navigation";
import { termValues, tokenizeQuery } from "../record/query";
import { PathRecord } from "./PathRecord";

const storageID = "bk_00000000000000000000";
const results = "sigma/results-0123456789abcdef0123456789abcdef01234567/";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const VALUES: Record<string, string> = { "my-core.pipeline": "sigma", area: "results", "runner.fusion": "true" };

function tags(direct: string[], inherited: string[]): Tags {
  const value = (key: string) => VALUES[key] ?? `${key.split(".").at(-1)}-value`;
  return Object.fromEntries([
    ...direct.map((key) => [key, { value: value(key), inherited_from: null }]),
    ...inherited.map((key) => [key, { value: value(key), inherited_from: results }]),
  ]);
}

// A failed run with many tags: 16 tags, 6 inherited from its results folder.
const busy: PathRow = {
  storage_id: storageID,
  path: `${results}aligner_fast/`,
  registered: true,
  registered_at: "2026-12-06T19:23:42Z",
  description: "Results of my-core/sigma 1.2.0.",
  attributes: {
    "nextflow.latest-status": "failed",
    "nextflow.cpu-hours": 996.5,
    "nextflow.duration-s": 69229,
    "error.process": "MYCORE_SIGMA:SIGMA:QUANTIFY:COUNT_READS (SAMPLE_REP2)",
    "error.message": "Job attempt duration exceeded timeout",
    "error.task-dir": "work/sigma/work-759/39/e2277/",
    "nextflow.resumed": false,
    "task.command": "count-reads \\\n  --fast --paired-end",
  },
  tags: tags(
    ["folder.kind", "nextflow.failure", "nextflow.profile", "nextflow.run-outcome", "nextflow.variant", "nextflow.version", "my-core.test-size", "params.aligner", "params.genome", "runner.fusion"],
    ["area", "my-core.pipeline", "my-core.ref", "my-core.release", "my-core.release-status", "written.year"],
  ),
  kind: "object_and_prefix",
  exact: null,
  coverage: "full",
  stats: { count: 130, bytes: 113629008989, modified_at: null },
  observed_at: "2026-12-06T18:20:35Z",
  observation_source: "inventory",
  observation_run: null,
  exclusions: null,
};

const root: PathRow = {
  ...busy,
  path: "",
  description: null,
  tags: {},
  attributes: {
    "ui.featured-tags": JSON.stringify(["my-core.pipeline", "area", "nextflow.run-outcome", "data.kind", "nextflow.failure", "tool"]),
    "ui.header-attributes": JSON.stringify(["nextflow.latest-status", "nextflow.cpu-hours", "nextflow.duration-s", "error.process", "error.message", "task.exit-code"]),
    "derived.from": "bucket inventory",
  },
};

const storage = { id: storageID, kind: "bucket" as const, name: "my-core-archive", href: (path: string, search?: RecordSearch) => resourceHref("bucket", "my-core-archive", path, search) };

function renderRecord({ canEdit = true, layout = "card", row = busy }: { canEdit?: boolean; layout?: "card" | "page"; row?: PathRow } = {}) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  queryClient.setQueryData(pathRecordQuery(storageID, "").queryKey, root);
  queryClient.setQueryData(storageListQuery.queryKey, [{ id: storageID, kind: "bucket", slug: "my-core-archive", protocol: "s3", settings: { bucket: "my-core-archive" } } as unknown as Storage]);
  const component = () => <PathRecord canEdit={canEdit} layout={layout} path={row.path} row={row} storage={storage} />;
  const router = createRouter({ routeTree: createRootRoute({ component }), history: createMemoryHistory({ initialEntries: ["/"] }), trailingSlash: "preserve" });
  return { queryClient, ...render(<QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider>) };
}

const section = (name: RegExp) => screen.getByRole("region", { name });
const keys = (element: HTMLElement) => [...element.querySelectorAll("dt")].map((term) => term.textContent);
const row = (element: HTMLElement, key: string) => element.querySelector(`dt[title="${key}"]`)!.parentElement!;

it("shows every tag in a card, lead rows first, with no Show all", async () => {
  renderRecord();
  const tagsSection = await screen.findByRole("region", { name: /^Tags/ });

  expect(within(tagsSection).getByRole("heading", { level: 3 }).textContent).toBe("Tags 16");
  expect(keys(tagsSection)).toHaveLength(16);
  expect(keys(tagsSection).slice(0, 6)).toEqual(["my-core.pipeline", "area", "nextflow.run-outcome", "nextflow.failure", "folder.kind", "my-core.test-size"]);
  expect(within(tagsSection).queryByRole("button", { name: /^Show all/ })).toBeNull();
  // A group shows its leaves under its namespace's heading, in a dl of its own beside the section's.
  const group = within(tagsSection).getByRole("group", { name: /^my-core/ });
  expect(keys(group)).toEqual(["ref", "release", "release-status"]);
  expect(group.parentElement?.className).toBe("record-list");
  expect(within(group).getByRole("heading", { level: 4 }).textContent).toBe("my-core 3");
  // Every term is a dt+dd pair in a div directly in its dl.
  expect([...tagsSection.querySelectorAll("dt")].every((term) => term.parentElement!.parentElement!.tagName === "DL" && term.nextElementSibling?.tagName === "DD")).toBe(true);
});

it("folds a busy section on a page to its 6 lead rows, and opens the rest in place", async () => {
  const user = userEvent.setup();
  renderRecord({ layout: "page" });
  const tagsSection = await screen.findByRole("region", { name: /^Tags/ });

  expect(keys(tagsSection)).toHaveLength(6);
  const more = within(tagsSection).getByRole("button", { name: "Show all 16 tags" });
  expect(more.getAttribute("aria-expanded")).toBe("false");
  expect(document.getElementById(more.getAttribute("aria-controls")!)?.className).toBe("record-list");

  await user.click(more);
  expect(keys(tagsSection)).toHaveLength(16);
  expect(within(tagsSection).getAllByRole("group").map((group) => group.getAttribute("aria-labelledby") && document.getElementById(group.getAttribute("aria-labelledby")!)?.firstChild?.textContent))
    .toEqual(["my-core", "nextflow", "params"]);
  expect(more.textContent).toBe("Show fewer");
  expect(more.getAttribute("aria-expanded")).toBe("true");
  expect(document.activeElement).toBe(more);

  // Attributes lead with the storage's header attributes, in its order.
  const attributes = section(/^Attributes/);
  expect(keys(attributes).slice(0, 6)).toEqual(["nextflow.latest-status", "nextflow.cpu-hours", "nextflow.duration-s", "error.process", "error.message", "error.task-dir"]);
  expect(within(attributes).queryByRole("button", { name: /^Show all/ })).toBeNull();
});

it("marks an inherited tag on its row in normal ink and names its source once", async () => {
  renderRecord();
  const tagsSection = await screen.findByRole("region", { name: /^Tags/ });

  const legend = tagsSection.querySelector(".record-legend")!;
  // Each source is one item, and says to a screen reader that its tags are inherited.
  expect(legend.tagName).toBe("UL");
  expect(legend.textContent).toBe("6 inherited from results-0123…ef01234567/");
  expect(within(legend as HTMLElement).getByRole("link").getAttribute("href")).toBe(`/s/my-core-archive/${results}`);
  expect(within(legend as HTMLElement).getByRole("link").getAttribute("title")).toBe(results);

  const marks = [...tagsSection.querySelectorAll(".record-inherited")];
  expect(marks).toHaveLength(6);
  expect(marks.every((mark) => mark.textContent === `Inherited from ${results}` && mark.getAttribute("title") === mark.textContent)).toBe(true);
  const inherited = within(tagsSection).getByRole("link", { name: "sigma" });
  expect(inherited.closest("dd")?.querySelector(".record-inherited")).toBeTruthy();
  expect(inherited.closest(".secondary, .dim")).toBeNull();
  expect(inherited.className).toBe(within(tagsSection).getByRole("link", { name: "failure-value" }).className);
});

it("links a tag's value to the storage's registered paths with that value", async () => {
  renderRecord();
  const link = await screen.findByRole("link", { name: "sigma" });
  const href = new URL(link.getAttribute("href")!, "http://x");
  expect(href.pathname).toBe("/s/my-core-archive");
  expect(href.searchParams.get("view")).toBe("paths");
  expect(href.searchParams.get("q")).toBe("my-core.pipeline:sigma");
  expect(new URL(screen.getByRole("link", { name: "results" }).getAttribute("href")!, "http://x").searchParams.get("q")).toBe("area:results");
});

it("quotes a tag value the query bar would read otherwise, so its link finds that value", async () => {
  const values = ["Ana Diaz", 'say "hi"', "a,b", ">5", "k=v/x", "a..b", "back\\slash"];
  renderRecord({ row: { ...busy, tags: Object.fromEntries(values.map((value, index) => [`k${index}`, { value, inherited_from: null }])) } });
  await screen.findByRole("region", { name: /^Tags/ });

  for (const [index, value] of values.entries()) {
    const q = new URL(screen.getByTitle(`Registered paths with k${index}: ${value}`).getAttribute("href")!, "http://x").searchParams.get("q")!;
    const { tokens } = tokenizeQuery(q);
    expect(tokens).toHaveLength(1);
    expect(tokens[0]).toMatchObject({ kind: "term", key: `k${index}` });
    expect(termValues(tokens[0].kind === "term" ? tokens[0].match : "")).toEqual([value]);
  }
});

it("holds a section's Edit while a save of it is pending", async () => {
  const user = userEvent.setup();
  const { queryClient } = renderRecord();
  const tagsSection = await screen.findByRole("region", { name: /^Tags/ });
  const edit = within(tagsSection).getByRole("button", { name: "Edit tags" });
  expect((edit as HTMLButtonElement).disabled).toBe(false);

  // Another view of the same path (its page and its card) starts a save of its tags.
  const save = queryClient.getMutationCache().build(queryClient, { mutationKey: [...pathKeys.path(storageID, busy.path), "tags"], mutationFn: () => new Promise(() => undefined) });
  void save.execute(undefined);
  await waitFor(() => expect((edit as HTMLButtonElement).disabled).toBe(true));
  expect((within(section(/^Attributes/)).getByRole("button", { name: "Edit attributes" }) as HTMLButtonElement).disabled).toBe(false);
  await user.click(edit);
  expect(within(tagsSection).queryByLabelText("Key")).toBeNull();
});

it("gives a long value its own line, clamped, with Show more and copy", async () => {
  // jsdom lays nothing out, so a clamped value says it is taller than its box.
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (this: HTMLElement) { return this.classList.contains("description-clamped") ? 120 : 0; });
  renderRecord();
  const attributes = await screen.findByRole("region", { name: /^Attributes/ });

  const process = row(attributes, "error.process");
  expect(process.hasAttribute("data-long")).toBe(true);
  expect(process.querySelector(".record-long")?.className).toContain("clamp-3");
  expect(within(process).getByRole("button", { name: "Show more for attribute error.process" })).toBeTruthy();
  expect(within(process).getByRole("button", { name: "Copy error.process" })).toBeTruthy();
  // A short value shares its key's line; a command keeps its line breaks in monospace.
  expect(row(attributes, "error.message").hasAttribute("data-long")).toBe(false);
  const command = row(attributes, "task.command");
  expect(command.querySelector(".record-long")?.className).toContain("font-mono");
  cleanup();

  // A short command is monospace too; a key too long for its column takes its own line, never cut.
  renderRecord({ layout: "page", row: { ...busy, attributes: { "task.script": "ls -la", "my-core.docs-match-basis": "tag" } } });
  const page = await screen.findByRole("region", { name: /^Attributes/ });
  expect(row(page, "task.script").hasAttribute("data-long")).toBe(false);
  expect(within(row(page, "task.script")).getByText("ls -la").closest(".font-mono")).toBeTruthy();
  expect(row(page, "my-core.docs-match-basis").hasAttribute("data-long")).toBe(true);
  // Booleans read yes and no; a place in this storage is a link to it.
  expect(within(attributes).getByText("no")).toBeTruthy();
  expect(within(attributes).getByRole("link", { name: "work/sigma/work-759/39/e2277/" }).getAttribute("href")).toBe("/s/my-core-archive/work/sigma/work-759/39/e2277/");
});

it("offers no Edit or + Add without edit rights", async () => {
  renderRecord({ canEdit: false });
  await screen.findByRole("region", { name: /^Tags/ });

  expect(screen.queryByRole("button", { name: /^Edit|^\+ Add/ })).toBeNull();
  expect(screen.getByText("Refresh details").closest("details")).toBeTruthy();
});

it("says what is missing as the person can act on it", async () => {
  const bare: PathRow = { ...busy, description: null, tags: {}, attributes: { "ui.featured-tags": "[]" }, kind: null, observed_at: null, stats: null };

  renderRecord({ row: bare });
  expect(await screen.findByRole("button", { name: "+ Add tag" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ Add attribute" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "+ Add description" })).toBeTruthy();
  expect(screen.getByText("Refreshed").nextElementSibling?.textContent).toBe("Not refreshed yet");
  cleanup();

  renderRecord({ canEdit: false, row: { ...bare, description: "Only words." } });
  expect(await screen.findByText("No tags.")).toBeTruthy();
  expect(screen.queryByRole("region", { name: /^Attributes/ })).toBeNull();
  cleanup();

  renderRecord({ canEdit: false, row: bare });
  expect(await screen.findByText("Nothing is recorded about this path beyond its figures.")).toBeTruthy();
  expect(screen.queryByRole("region", { name: /^Tags/ })).toBeNull();
  expect(screen.queryByRole("region", { name: "Description" })).toBeNull();
  expect(screen.getByText("Refreshed").nextElementSibling?.textContent).toBe("Not refreshed yet");
});
