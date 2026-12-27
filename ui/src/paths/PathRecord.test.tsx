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
  vi.unstubAllGlobals();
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
  observed_at: "2026-12-06T18:20:35Z", current_through: "2026-12-06T18:20:35Z",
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
  queryClient.setQueryData(storageListQuery.queryKey, [{ id: storageID, kind: "bucket", slug: "my-core-archive", protocol: "s3", uri: "s3://my-core-archive" } as unknown as Storage]);
  const component = () => <PathRecord canEdit={canEdit} layout={layout} path={row.path} row={row} storage={storage} />;
  const router = createRouter({ routeTree: createRootRoute({ component }), history: createMemoryHistory({ initialEntries: ["/"] }), trailingSlash: "preserve" });
  return { queryClient, ...render(<QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider>) };
}

const section = (name: RegExp) => screen.getByRole("region", { name });
const keys = (element: HTMLElement) => [...element.querySelectorAll("dt")].map((term) => term.textContent);
const row = (element: HTMLElement, key: string) => element.querySelector(`dt[title="${key}"]`)!.parentElement!;
/** tagged is the hover and the accessible name of a tag's value: where a click on it goes. */
const tagged = (key: string, value: string) => `Show paths in ${storage.name} tagged ${key}:${value}`;

/** chipLines is a tags section's lines of chips: each list's name, and its keys as the chips show them. */
const chipLines = (element: HTMLElement) => [...element.querySelectorAll("ul.record-chips")].map((list) => [list.getAttribute("aria-label"), [...list.querySelectorAll(".tag-key")].map((key) => key.textContent)]);
/** groupKeys is an attributes section's groups: each heading, and its rows' keys as shown. */
const groupKeys = (element: HTMLElement) => within(element).getAllByRole("group").map((group) => [document.getElementById(group.getAttribute("aria-labelledby")!)?.textContent, keys(group)]);
const source = `Inherited from ${results}`;

it("shows a path's tags as chips by prefix, in a card as on a page: its own, then the inherited ones under their source", async () => {
  for (const layout of ["card", "page"] as const) {
    renderRecord({ layout });
    const tagsSection = await screen.findByRole("region", { name: /^Tags/ });

    expect(within(tagsSection).getByRole("heading", { level: 3 }).textContent).toBe("Tags 16");
    // 16 tags group by prefix: those with no dot first, then the prefixes the storage features in its order, then A to Z.
    expect(chipLines(tagsSection)).toEqual([
      ["Tags: my-core.", ["test-size"]],
      ["Tags: nextflow.", ["run-outcome", "failure", "profile", "variant", "version"]],
      ["Tags: folder.", ["kind"]],
      ["Tags: params.", ["aligner", "genome"]],
      ["Tags: runner.", ["fusion"]],
      [source, ["area"]],
      [`${source}: my-core.`, ["pipeline", "ref", "release", "release-status"]],
      [`${source}: written.`, ["year"]],
    ]);
    // The prefix is written once, at the start of its line, and hidden from a screen reader, which hears each chip's whole key.
    const nextflow = within(tagsSection).getByRole("list", { name: "Tags: nextflow." });
    expect(nextflow.firstElementChild?.textContent).toBe("nextflow.");
    expect(nextflow.firstElementChild?.getAttribute("aria-hidden")).toBe("true");
    expect(within(nextflow).getAllByRole("listitem")).toHaveLength(5);
    // One caption names where the inherited tags come from, a link to it; nothing folds.
    expect([...tagsSection.querySelectorAll(".record-source")].map((caption) => caption.textContent)).toEqual(["Inherited from results-01234567…abcdef01234567/"]);
    expect(within(tagsSection.querySelector(".record-source") as HTMLElement).getByRole("link").getAttribute("href")).toBe(`/s/my-core-archive/${results}`);
    expect(within(tagsSection).queryByRole("button", { name: /^Show/ })).toBeNull();
    cleanup();
  }
});

it("shows 8 tags or fewer flat, by their whole keys, and one caption for each path they come from", async () => {
  const twoSources: Tags = {
    "folder.kind": { value: "results", inherited_from: null },
    owner: { value: "ana", inherited_from: null },
    "my-core.pipeline": { value: "sigma", inherited_from: "sigma/" },
    "my-core.ref": { value: "release", inherited_from: results },
    area: { value: "results", inherited_from: "" },
  };
  renderRecord({ layout: "page", row: { ...busy, tags: twoSources } });
  const tagsSection = await screen.findByRole("region", { name: /^Tags/ });

  expect(chipLines(tagsSection)).toEqual([
    ["Tags", ["owner", "folder.kind"]],
    [source, ["my-core.ref"]],
    ["Inherited from sigma/", ["my-core.pipeline"]],
    ["Inherited from the root", ["area"]],
  ]);
  expect([...tagsSection.querySelectorAll(".record-source")].map((caption) => caption.textContent)).toEqual(["Inherited from results-01234567…abcdef01234567/", "Inherited from sigma/", "Inherited from the root"]);

  // A chip is one link to the registered paths with its value; an inherited one is dashed and says its source.
  const links = within(tagsSection).getAllByRole("link").filter((link) => link.classList.contains("tag-chip"));
  expect(links.map((link) => link.className)).toEqual(["tag-chip", "tag-chip", "tag-chip inherited", "tag-chip inherited", "tag-chip inherited"]);
  expect(links[2].getAttribute("title")).toBe(`Show paths in my-core-archive tagged my-core.ref:release. ${source}`);
  expect(links.every((link) => link.getAttribute("aria-label") === link.getAttribute("title"))).toBe(true);
  const href = new URL(links[2].getAttribute("href")!, "http://x");
  expect([href.pathname, href.searchParams.get("view"), href.searchParams.get("q")]).toEqual(["/s/my-core-archive", "paths", "my-core.ref:release"]);
});

it("folds a page's attributes past 12 to the first 10, saying how many more and of which prefixes, and a card shows them all", async () => {
  const user = userEvent.setup();
  const params = Object.fromEntries([...Array(10).keys()].map((index) => [`params.p${index}`, `v${index}`]));
  const row = { ...busy, attributes: { "derived.from": "inventory", "derived.by": "varve", "task.cpu": 2, ...params, owner: "ana", "ui.header-attributes": "[]" } };
  renderRecord({ layout: "page", row });
  const attributes = await screen.findByRole("region", { name: /^Attributes/ });

  expect(within(attributes).getByRole("heading", { level: 3 }).textContent).toBe("Attributes 14");
  // A key with no dot comes first, under no heading; then each prefix once, what records where a value came from last.
  // The storage's header attributes name a task. key, so task leads params.
  expect(keys(attributes)).toEqual(["owner", "cpu", "p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7"]);
  expect(groupKeys(attributes)).toEqual([["task.", ["cpu"]], ["params.", ["p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7"]]]);

  // The cut falls inside params, and it says so: the count, and every prefix it hides from.
  const more = within(attributes).getByRole("button", { name: "Show 4 more attributes, of params, derived" });
  expect([more.textContent, more.getAttribute("aria-expanded")]).toEqual(["Show 4 more (params, derived)", "false"]);
  expect(document.getElementById(more.getAttribute("aria-controls")!)?.className).toBe("record-list");

  // The rest opens in place, and the button that opened it closes it.
  await user.click(more);
  expect(groupKeys(attributes)).toEqual([["task.", ["cpu"]], ["params.", ["p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "p9"]], ["derived.", ["by", "from"]]]);
  expect([more.textContent, more.getAttribute("aria-expanded")]).toEqual(["Show fewer", "true"]);
  expect(document.activeElement).toBe(more);
  await user.click(more);
  expect(keys(attributes)).toHaveLength(10);
  cleanup();

  renderRecord({ row });
  const card = await screen.findByRole("region", { name: /^Attributes/ });
  expect(keys(card)).toHaveLength(14);
  expect(within(card).queryByRole("button", { name: /^Show \d+ more/ })).toBeNull();
});

it("lays out 8 attributes flat by their whole keys, in the order a longer section groups them: error, then the storage's header order", async () => {
  for (const layout of ["card", "page"] as const) {
    renderRecord({ layout });
    const attributes = await screen.findByRole("region", { name: /^Attributes/ });

    expect(within(attributes).queryAllByRole("group")).toEqual([]);
    expect(keys(attributes)).toEqual(["error.process", "error.message", "error.task-dir", "nextflow.latest-status", "nextflow.cpu-hours", "nextflow.duration-s", "nextflow.resumed", "task.command"]);
    cleanup();
  }
});

it("gives a prefix with one key its heading too, and never drops a unit from a key", async () => {
  renderRecord({ layout: "page", row: { ...busy, attributes: { ...busy.attributes, "survey.catalog-bytes": 5007898514211, "run.duration-ms": 412 } } });
  const attributes = await screen.findByRole("region", { name: /^Attributes/ });

  expect(groupKeys(attributes)).toEqual([
    ["error.", ["process", "message", "task-dir"]],
    ["nextflow.", ["latest-status", "cpu-hours", "duration-s", "resumed"]],
    ["task.", ["command"]],
    ["run.", ["duration-ms"]],
    ["survey.", ["catalog-bytes"]],
  ]);
  // The value says its unit; the key keeps it.
  expect(row(attributes, "survey.catalog-bytes").querySelector("dd")?.textContent).toBe("4.6 TiB");
  expect(row(attributes, "run.duration-ms").querySelector("dd")?.textContent).toBe("412 ms");
  // Every row gives its whole key: in its hover and by a button that copies it.
  expect(within(row(attributes, "survey.catalog-bytes")).getByRole("button", { name: "Copy key survey.catalog-bytes" })).toBeTruthy();
  // The page's Registered card says when the path was registered in its head, so the record has no Facts of its own.
  expect(screen.queryByText("Registered")).toBeNull();
});

it("sums up a path's description.* attributes under its description and keeps each one a row", async () => {
  const attributes = { "description.source": "survey-office", "description.updated": "2026-12-01", "survey.kind": "product" };
  renderRecord({ row: { ...busy, attributes } });

  expect((await screen.findByText(/^Description from/)).textContent).toBe("Description from survey-office · updated 1 Dec 2026");
  expect(screen.getByText(/^Description from/).getAttribute("title")).toBe("description.source: survey-office\ndescription.updated: 1 Dec 2026");
  expect(keys(section(/^Attributes/))).toEqual(["survey.kind", "description.source", "description.updated"]);
  cleanup();

  renderRecord({ row: { ...busy, attributes, description: null } });
  expect(keys(await screen.findByRole("region", { name: /^Attributes/ }))).toEqual(["survey.kind", "description.source", "description.updated"]);
  expect(screen.queryByText(/^Description from/)).toBeNull();
});

it("keeps a description.* link whole and the attributes editable where they are the only attributes", async () => {
  const url = "https://example.org/source#section-2";
  renderRecord({ canEdit: false, row: { ...busy, description: "Catalog", attributes: { "description.source": url } } });
  expect(within(await screen.findByRole("region", { name: /^Attributes/ })).getByRole("link").getAttribute("href")).toBe(url);
  cleanup();

  renderRecord({ row: { ...busy, description: "Catalog", attributes: { "description.source": "office" } } });
  const attributes = await screen.findByRole("region", { name: /^Attributes/ });
  expect(within(attributes).getByRole("heading", { level: 3 }).textContent).toBe("Attributes 1");
  expect(within(attributes).getByRole("button", { name: "Edit attributes" })).toBeTruthy();
  cleanup();

  // An empty source says nothing, rather than "Description from".
  renderRecord({ row: { ...busy, description: "Catalog", attributes: { "description.source": "" } } });
  await screen.findByRole("region", { name: /^Attributes/ });
  expect(document.querySelector(".description-byline")).toBeNull();
});

it("names a group by its heading whatever its prefix holds, a space included", async () => {
  renderRecord({ layout: "page", row: { ...busy, attributes: { ...busy.attributes, "my group.a": "x" } } });
  const attributes = await screen.findByRole("region", { name: /^Attributes/ });
  expect(within(attributes).getByRole("group", { name: "my group." })).toBeTruthy();
});

it("opens a card with the storage's chosen attributes, as a page's header does", async () => {
  renderRecord();
  const facts = await screen.findByLabelText("Key facts");
  expect([...facts.querySelectorAll(".fact dt")].map((term) => term.textContent)).toEqual(["latest-status", "cpu-hours", "duration-s", "error.process", "error.message"]);
});

it("says in a card that a folder an inventory analysis registered is registered automatically, with no time it was registered", async () => {
  renderRecord({ row: { ...busy, registration_method: "parent" } });
  const facts = await screen.findByLabelText("Facts");
  const registered = within(facts).getByText("Registered").nextElementSibling!;
  expect(registered.textContent).toBe("Automatically");
  expect(registered.querySelector("time")).toBeNull();
});

it("links a tag's value to the storage's registered paths with that value", async () => {
  renderRecord();
  // The chip shows the key as its line shows it and the value; its hover and its accessible name say where it goes.
  const link = await screen.findByRole("link", { name: `${tagged("my-core.pipeline", "sigma")}. ${source}` });
  expect([link.textContent, link.getAttribute("title")]).toEqual(["pipelinesigma", `${tagged("my-core.pipeline", "sigma")}. ${source}`]);
  const href = new URL(link.getAttribute("href")!, "http://x");
  expect(href.pathname).toBe("/s/my-core-archive");
  expect(href.searchParams.get("view")).toBe("paths");
  expect(href.searchParams.get("q")).toBe("my-core.pipeline:sigma");
  expect(new URL(screen.getByRole("link", { name: tagged("nextflow.failure", "failure-value") }).getAttribute("href")!, "http://x").searchParams.get("q")).toBe("nextflow.failure:failure-value");
});

it("quotes a tag value the query bar would read otherwise, so its link finds that value", async () => {
  const values = ["Ana Diaz", 'say "hi"', "a,b", ">5", "k=v/x", "a..b", "back\\slash"];
  renderRecord({ row: { ...busy, tags: Object.fromEntries(values.map((value, index) => [`k${index}`, { value, inherited_from: null }])) } });
  await screen.findByRole("region", { name: /^Tags/ });

  for (const [index, value] of values.entries()) {
    const q = new URL(screen.getByTitle(tagged(`k${index}`, value)).getAttribute("href")!, "http://x").searchParams.get("q")!;
    const { tokens } = tokenizeQuery(q);
    expect(tokens).toHaveLength(1);
    expect(tokens[0]).toMatchObject({ kind: "term", key: `k${index}` });
    expect(termValues(tokens[0].kind === "term" ? tokens[0].match : "")).toEqual([value]);
  }
});

it("links a page's attribute value by its kind: a word to the paths with that value, a path to that path, and a figure nowhere", async () => {
  const attributes = { "nextflow.latest-status": "failed", "nextflow.cpu-hours": 996.5, "nextflow.duration-s": 69229, "error.task-dir": "work/sigma/work-759/39/e2277/", "my-core.homepage": "https://example.org/sigma", "error.log": "x".repeat(81), "ui.header-attributes": "[]" };
  renderRecord({ layout: "page", row: { ...busy, attributes } });
  const section = await screen.findByRole("region", { name: /^Attributes/ });

  // A word shown as it is stored filters: the storage's Registered paths, across the whole storage, where the attribute is that word.
  const status = within(row(section, "nextflow.latest-status")).getByRole("link");
  expect([status.className, status.textContent, status.getAttribute("title")]).toEqual(["record-filter", "failed", "Show paths in my-core-archive where nextflow.latest-status is failed"]);
  expect(status.getAttribute("aria-label")).toBe(status.getAttribute("title"));
  const href = new URL(status.getAttribute("href")!, "http://x");
  expect([href.pathname, href.searchParams.get("view"), href.searchParams.get("q")]).toEqual(["/s/my-core-archive", "paths", "@nextflow.latest-status:failed"]);

  // A number and a duration are figures to read, and a value too long to be a category is text to copy.
  for (const key of ["nextflow.cpu-hours", "nextflow.duration-s", "error.log"]) expect(within(row(section, key)).queryByRole("link")).toBeNull();
  expect(within(row(section, "error.log")).getByRole("button", { name: "Copy value of error.log" })).toBeTruthy();

  // A value that names a path of the storage, or a page of the web, goes there: it is no filter.
  const place = within(row(section, "error.task-dir")).getByRole("link");
  expect([place.className.includes("record-filter"), place.getAttribute("href"), place.getAttribute("title")]).toEqual([false, "/s/my-core-archive/work/sigma/work-759/39/e2277/", "Open work/sigma/work-759/39/e2277/"]);
  const web = within(row(section, "my-core.homepage")).getByRole("link");
  expect([web.getAttribute("href"), web.getAttribute("title")]).toEqual(["https://example.org/sigma", "Open https://example.org/sigma in a new tab"]);
  cleanup();

  // A card's attribute values stay text: only a page's filter.
  renderRecord({ row: { ...busy, attributes } });
  expect(within(row(await screen.findByRole("region", { name: /^Attributes/ }), "nextflow.latest-status")).queryByRole("link")).toBeNull();
});

it("quotes an attribute value the query bar would read otherwise, so its link finds that value", async () => {
  const values = ["Job attempt duration exceeded timeout", "MYCORE_SIGMA:SIGMA", 'say "hi"', "a,b"];
  renderRecord({ layout: "page", row: { ...busy, attributes: { ...Object.fromEntries(values.map((value, index) => [`k${index}`, value])), "ui.header-attributes": "[]" } } });
  await screen.findByRole("region", { name: /^Attributes/ });

  expect(new URL(screen.getByTitle(`Show paths in my-core-archive where k0 is ${values[0]}`).getAttribute("href")!, "http://x").searchParams.get("q")).toBe('@k0:"Job attempt duration exceeded timeout"');
  for (const [index, value] of values.entries()) {
    const q = new URL(screen.getByTitle(`Show paths in my-core-archive where k${index} is ${value}`).getAttribute("href")!, "http://x").searchParams.get("q")!;
    const { tokens } = tokenizeQuery(q);
    expect(tokens).toHaveLength(1);
    expect(tokens[0]).toMatchObject({ kind: "term", key: `k${index}`, on: "attribute" });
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

it("gives a long value its own line under its key, clamped, with Show more and copy, and keeps short rows beside their keys in order", async () => {
  // jsdom lays nothing out, so a clamped value says it is taller than its box.
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (this: HTMLElement) { return this.classList.contains("description-clamped") ? 120 : 0; });
  renderRecord();
  const attributes = await screen.findByRole("region", { name: /^Attributes/ });

  const process = row(attributes, "error.process");
  expect(process.hasAttribute("data-long")).toBe(true);
  expect(process.querySelector(".record-long")?.className).toContain("clamp-3");
  expect(within(process).getByRole("button", { name: "Show more for attribute error.process" })).toBeTruthy();
  expect(within(process).getByRole("button", { name: "Copy value of error.process" })).toBeTruthy();
  // A short value shares its key's line, in its place in the order; a command keeps its line breaks in monospace.
  expect(row(attributes, "error.message").hasAttribute("data-long")).toBe(false);
  expect(within(row(attributes, "error.message")).queryByRole("button", { name: /^Copy value/ })).toBeNull();
  expect(row(attributes, "task.command").querySelector(".record-long")?.className).toContain("font-mono");
  cleanup();

  const params = Object.fromEntries([...Array(6).keys()].map((index) => [`params.p${index}`, `v${index}`]));
  renderRecord({ layout: "page", row: { ...busy, attributes: { ...params, "task.script": "ls -la", "my-core.docs-match-basis-of-the-release": "tag", "my-core.homepage": "https://example.org/sigma/docs/usage/latest", "my-core.kind": "pipeline" } } });
  const page = await screen.findByRole("region", { name: /^Attributes/ });
  expect(row(page, "params.p0").hasAttribute("data-long")).toBe(false);
  expect(within(row(page, "task.script")).getByText("ls -la").closest(".font-mono")).toBeTruthy();
  // A key too long for its column takes its own line, never cut; a short row of the same group stays beside its key.
  expect(row(page, "my-core.docs-match-basis-of-the-release").hasAttribute("data-long")).toBe(true);
  expect(row(page, "my-core.docs-match-basis-of-the-release").querySelector(".record-key")?.textContent).toBe("docs-match-basis-of-the-release");
  expect(row(page, "my-core.kind").hasAttribute("data-long")).toBe(false);
  expect(row(page, "my-core.homepage").hasAttribute("data-long")).toBe(true);
  // A long row keeps its place: the group stays in key order.
  expect(keys(within(page).getByRole("group", { name: "my-core." }))).toEqual(["docs-match-basis-of-the-release", "homepage", "kind"]);
  // A link wraps after its separators, not inside a word.
  expect(within(row(page, "my-core.homepage")).getByRole("link").querySelectorAll("wbr").length).toBeGreaterThan(0);
  cleanup();

  // Booleans read yes and no; a place in this storage is a link to it.
  renderRecord();
  const card = await screen.findByRole("region", { name: /^Attributes/ });
  expect(within(card).getByText("no")).toBeTruthy();
  expect(within(card).getByTitle("Open work/sigma/work-759/39/e2277/").getAttribute("href")).toBe("/s/my-core-archive/work/sigma/work-759/39/e2277/");
});

it("edits attributes and tags by their whole keys, listed in the order the record shows them", async () => {
  const user = userEvent.setup();
  renderRecord({ layout: "page" });

  await user.click(await screen.findByRole("button", { name: "Edit attributes" }));
  const attributes = section(/^Attributes/);
  expect([...attributes.querySelectorAll(".metadata-row dt")].map((term) => term.textContent)).toEqual(["error.process", "error.message", "error.task-dir", "nextflow.latest-status", "nextflow.cpu-hours", "nextflow.duration-s", "nextflow.resumed", "task.command"]);
  await user.click(within(attributes).getByRole("button", { name: "Edit attribute nextflow.duration-s" }));
  expect((within(attributes).getByLabelText("Key") as HTMLInputElement).value).toBe("nextflow.duration-s");

  await user.click(screen.getByRole("button", { name: "Edit tags" }));
  expect([...section(/^Tags/).querySelectorAll(".metadata-row dt")].map((term) => term.textContent)).toEqual([
    "my-core.test-size", "nextflow.run-outcome", "nextflow.failure", "nextflow.profile", "nextflow.variant", "nextflow.version", "folder.kind", "params.aligner", "params.genome", "runner.fusion",
    "area", "my-core.pipeline", "my-core.ref", "my-core.release", "my-core.release-status", "written.year",
  ]);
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

it("displays string-array attributes as comma-separated values and filters by individual members on a page", async () => {
  const attributes = { "data.format": ["bam", "fastq"], "data.notes": ["a, b", "c"] };
  renderRecord({ layout: "page", row: { ...busy, attributes } });
  const section = await screen.findByRole("region", { name: /^Attributes/ });

  const formatRow = row(section, "data.format");
  expect(formatRow.querySelector("dd")?.textContent).toBe("bam, fastq");
  const bamLink = within(formatRow).getByRole("link", { name: "Show paths in my-core-archive where data.format is bam" });
  const fastqLink = within(formatRow).getByRole("link", { name: "Show paths in my-core-archive where data.format is fastq" });
  expect(new URL(bamLink.getAttribute("href")!, "http://x").searchParams.get("q")).toBe("@data.format:bam");
  expect(new URL(fastqLink.getAttribute("href")!, "http://x").searchParams.get("q")).toBe("@data.format:fastq");
  cleanup();

  // In a card, string-array values render cleanly as plain text without filter links.
  renderRecord({ layout: "card", row: { ...busy, attributes } });
  const card = await screen.findByRole("region", { name: /^Attributes/ });
  expect(row(card, "data.format").querySelector("dd")?.textContent).toBe("bam, fastq");
  expect(within(row(card, "data.format")).queryByRole("link")).toBeNull();
});

it("loads, edits and saves string-array attributes in AttributesField without clobbering arrays into strings", async () => {
  const user = userEvent.setup();
  const patches: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_input: string | URL | Request, init?: RequestInit) => {
    const body = JSON.parse(String(init?.body));
    patches.push(body);
    return Response.json({
      created: false,
      changed: true,
      registration: {
        storage_id: storageID,
        path: busy.path,
        registered_at: busy.registered_at,
        updated_at: busy.registered_at,
        description: busy.description,
        tags: {},
        effective_tags: {},
        attributes: { "data.format": ["bam", "fastq"], ...body.attributes },
        registration_method: "manual",
        observation: null,
      },
      refresh: { outcome: "skipped", source: null, error: null },
    });
  }));

  renderRecord({ layout: "page", row: { ...busy, attributes: { "data.format": ["bam", "fastq"], "data.labels": ["a, b", "c"] } } });
  await user.click(await screen.findByRole("button", { name: "Edit attributes" }));
  const attributes = section(/^Attributes/);

  // Existing string-array attributes display as comma-separated text and load as type "list".
  const formatButton = within(attributes).getByRole("button", { name: "Edit attribute data.format" });
  expect(formatButton.textContent).toBe("bam, fastq");
  await user.click(formatButton);
  expect((within(attributes).getByLabelText("Key") as HTMLInputElement).value).toBe("data.format");
  expect((within(attributes).getByLabelText("Type") as HTMLSelectElement).value).toBe("list");
  expect((within(attributes).getByLabelText("Value") as HTMLInputElement).value).toBe("bam, fastq");

  await user.type(within(attributes).getByLabelText("Value"), ", cram");
  await user.click(within(attributes).getByRole("button", { name: "Save attribute" }));
  await waitFor(() => expect(patches).toHaveLength(1));
  expect(patches[0]).toEqual({ attributes: { "data.format": ["bam", "fastq", "cram"] } });

  // A member containing a comma loads as JSON so round-tripping does not split it.
  await user.click(within(attributes).getByRole("button", { name: "Edit attribute data.labels" }));
  expect((within(attributes).getByLabelText("Type") as HTMLSelectElement).value).toBe("list");
  expect((within(attributes).getByLabelText("Value") as HTMLInputElement).value).toBe('["a, b","c"]');
  await user.click(within(attributes).getByRole("button", { name: "Save attribute" }));
  await waitFor(() => expect(patches).toHaveLength(2));
  expect(patches[1]).toEqual({ attributes: { "data.labels": ["a, b", "c"] } });

  // Creating a new List attribute requires at least one non-empty member.
  await user.type(within(attributes).getByLabelText("Key"), "data.samples");
  await user.selectOptions(within(attributes).getByLabelText("Type"), "list");
  const save = within(attributes).getByRole("button", { name: "Save attribute" }) as HTMLButtonElement;
  expect(save.disabled).toBe(true);
  await user.type(within(attributes).getByLabelText("Value"), " , ");
  expect(save.disabled).toBe(true);
  await user.clear(within(attributes).getByLabelText("Value"));
  await user.type(within(attributes).getByLabelText("Value"), "s1, s2");
  expect(save.disabled).toBe(false);
  await user.click(save);
  await waitFor(() => expect(patches).toHaveLength(3));
  expect(patches[2]).toEqual({ attributes: { "data.samples": ["s1", "s2"] } });
});
