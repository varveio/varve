import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { observationOf } from "../api/v1/paths";
import { resourceHref } from "../navigation";
import { utcTime } from "../paths/RelativeTime";
import { rowFields } from "../record/model";
import { row } from "../test/fixtures/record/shared";
import { v1Path } from "../test/v1-explorer";
import { FolderRow, listColumnChoices, PathListHeader, PathListRow, pathListStyle, promotedTags, rowColumns } from "./PathList";
import { PathText, shortLocation } from "./PathRowParts";
import type { ListDisplay } from "./ListDisplay";
import { TooltipProvider } from "./ui/tooltip";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });

const display: ListDisplay = { descriptions: true, kindTag: true, project: true, showTags: true, apparentSize: false, kind: true, registered: true, modified: false, refreshed: false, files: true, cost: true, listedModified: true };
const path = "reports/space #?%/résumé.csv";
const href = resourceHref("filesystem", "work", path, { view: "files", q: "project:\"a & b\"" });

function renderRows() {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const columns = rowColumns(display, true, { kind: true, project: true }, true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={display} linkSearch={{ view: "files", q: "project:\"a & b\"" }} onTag={() => {}} row={{ ...row(0, { path }), selectorRef: "work", storageName: "work", storageRef: "work" }} terms={[]} visiblePath={path} />
    <FolderRow count={1} href={href} name="reports" path="reports" />
  </ul></TooltipProvider> });
  const index = createRoute({ getParentRoute: () => root, path: "/" });
  const target = createRoute({ getParentRoute: () => root, path: "/s/$slug/$" });
  const router = createRouter({ routeTree: root.addChildren([index, target]), history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);
  return router;
}

it.each(["path", "age", "folder"])("navigates the %s link through the router with literal path and query bytes intact", async (kind) => {
  const router = renderRows();
  await screen.findByRole("link", { name: "Open folder reports" });
  const link = kind === "folder" ? screen.getByRole("link", { name: "Open folder reports" })
    : kind === "age" ? screen.getByRole("link", { name: /^registered / })
      : screen.getByRole("link", { name: `work:${path}` });
  expect(link.getAttribute("href")).toBe(href);
  expect(fireEvent.click(link)).toBe(false);
  await waitFor(() => expect(router.state.location.href).toBe(href));
});

it.each(["ctrlKey", "metaKey", "shiftKey", "altKey"])("leaves %s path clicks to the browser", async (modifier) => {
  const router = renderRows();
  const link = await screen.findByRole("link", { name: `work:${path}` });
  let intercepted = true;
  document.addEventListener("click", (event) => {
    intercepted = event.defaultPrevented;
    event.preventDefault();
  }, { once: true });
  fireEvent.click(link, { [modifier]: true });
  expect(intercepted).toBe(false);
  expect(router.state.location.href).toBe("/");
});

it("promotes kind and project to columns, counts the other tags, and leaves an inherited tag to the row it is set on", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const onTag = vi.fn();
  const base = row(0, { description: "Quarterly reports", path: "reports/q3" });
  const tagged = { ...base, selectorRef: "work", storageName: "work", storageRef: "work", tags: { ...base.tags, owner: { value: "dana", inherited_from: "reports" }, project: { value: "finance", inherited_from: "reports" } } };
  const hidden = { ...display, showTags: false };
  const columns = rowColumns(hidden, true, { kind: true, project: true }, true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={hidden} onTag={onTag} row={tagged} selected terms={[]} visiblePath={tagged.path} />
  </ul></TooltipProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);

  const item = await screen.findByRole("listitem");
  expect(item.hasAttribute("data-selected")).toBe(true);
  const kind = within(item).getByRole("button", { name: "Filter to kind: kind-01" });
  // The column header names the key, so the badge shows the value alone.
  expect(kind.textContent).toBe("kind-01");
  // The project and owner are set on reports, so they show on reports' own row, not here.
  expect(item.querySelector(".project-cell")?.textContent).toBe("");
  expect(within(item).queryByText(/finance|dana/)).toBeNull();
  // With Show tags off, the other tags are only counted at the end of the description line.
  const count = within(item).getByRole("button", { name: "Show all 2 tags" });
  expect(count.textContent).toBe("+1 tag");
  expect(count.closest(".path-detail")).not.toBeNull();
  expect(item.querySelector(".path-tag-line")).toBeNull();
  expect(within(item).queryByRole("button", { name: /^Filter to lifecycle/ })).toBeNull();
  expect(item.querySelector("[data-description]")?.getAttribute("title")).toBe("Quarterly reports");

  fireEvent.click(kind);
  expect(onTag).toHaveBeenCalledWith("kind", "kind-01");
});

it("shows no tag chips while Show tags is off, even on a row without a description", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const onTag = vi.fn();
  const bare = { ...row(0, { description: null, path: "reports/q3" }), selectorRef: "work", storageName: "work", storageRef: "work" };
  const hidden = { ...display, showTags: false };
  const columns = rowColumns(hidden, true, promotedTags([bare]), true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={hidden} onTag={onTag} row={bare} selected={false} terms={[]} visiblePath={bare.path} />
  </ul></TooltipProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);

  const item = await screen.findByRole("listitem");
  // Show tags off draws no chip: the detail line only counts the tags outside the Kind and Project columns.
  expect(item.querySelector(".path-identity .tag-chip")).toBeNull();
  expect(within(item.querySelector(".path-detail") as HTMLElement).getByRole("button", { name: "Show all 3 tags" }).textContent).toBe("+1 tag");
  expect(item.querySelector(".path-tag-line")).toBeNull();
  expect(onTag).not.toHaveBeenCalled();
});

it("draws an inherited tag chip with a dashed border", async () => {
  expect(await designRule(".tag-chip.inherited")).toContain("border-style: dashed");
});

it("offers a promoted tag column only when a row sets that tag on itself", () => {
  const rows = [row(0, { project: "shared" }), row(1, { project: "shared" })].map((item) => ({ ...item, tags: { project: item.tags!.project } }));
  const promoted = promotedTags(rows.map((item) => ({ tags: { project: { value: "shared", inherited_from: "" } } })));
  expect(promoted).toEqual({ kind: false, project: false });
  expect(listColumnChoices(promoted, false)).toEqual(["descriptions", "showTags", "kind", "registered", "modified", "refreshed"]);
  // No list offers a Storage column: a list across storages names each row's location in its path line.
  expect(listColumnChoices(promotedTags(rows), false)).toEqual(["descriptions", "showTags", "project", "kind", "registered", "modified", "refreshed"]);
});

it("opens a row's details from the row or its Details button, but not from its controls", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const onOpen = vi.fn();
  const onTag = vi.fn();
  const base = row(0, { description: "Quarterly reports", path: "reports/q3" });
  const columns = rowColumns(display, true, promotedTags([base]), true);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={display} onOpen={onOpen} onTag={onTag} row={{ ...base, selectorRef: "work", storageName: "work", storageRef: "work" }} terms={[]} visiblePath={base.path} />
  </ul></TooltipProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);

  const item = await screen.findByRole("listitem");
  fireEvent.click(item.querySelector("[data-description]")!);
  expect(onOpen).toHaveBeenCalledTimes(1);

  fireEvent.click(within(item).getByRole("button", { name: "Copy work:reports/q3" }));
  fireEvent.click(within(item).getByRole("button", { name: "Filter to kind: kind-01" }));
  expect(onOpen).toHaveBeenCalledTimes(1);
  expect(onTag).toHaveBeenCalledWith("kind", "kind-01");

  // The path link opens the location, not the details.
  fireEvent.click(within(item).getByRole("link", { name: "work:reports/q3" }));
  expect(onOpen).toHaveBeenCalledTimes(1);
  await waitFor(() => expect(router.state.location.pathname).toBe("/s/work/reports/q3"));

  fireEvent.click(within(item).getByRole("button", { name: "Details for work:reports/q3" }));
  expect(onOpen).toHaveBeenCalledTimes(2);
});

it("keeps a time's Swath run source and exact time in the phone facts line, plain after a partial refresh", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const modifiedAt = "2026-08-20T09:00:00Z";
  const observedAt = "2026-08-25T10:00:00Z";
  const base = row(0, { path: "reports/q3" });
  const truncated = { ...base, coverage: "truncated" as const, observation_source: "inventory" as const, observed_at: observedAt, current_through: observedAt, stats: { ...base.stats!, modified_at: modifiedAt }, selectorRef: "work", storageName: "work", storageRef: "work" };
  const columns = rowColumns({ ...display, modified: true, refreshed: true }, true, promotedTags([truncated]), true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={display} onTag={() => {}} row={truncated} terms={[]} visiblePath={truncated.path} />
  </ul></TooltipProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);

  const facts = (await screen.findByRole("listitem")).querySelector(".mobile-facts")!;
  expect(facts.textContent).toMatch(/modified \d\S* ago/);
  expect(facts.textContent).toMatch(/refreshed \S+ ago · inventory/);
  const modified = facts.querySelector(`time[datetime="${modifiedAt}"]`)!;
  expect(modified.getAttribute("title")).toContain(utcTime(modifiedAt));
  expect(modified.getAttribute("title")).not.toMatch(/partly|at most/);
  expect(facts.querySelector(`time[datetime="${observedAt}"]`)!.getAttribute("title")).toContain(utcTime(observedAt));
});

it("splits a path into its parent part and its last component, while its text stays the exact path", () => {
  const value = "study/aws-cli.30820e637a51.s1/space #?%/";
  render(<span data-testid="path"><PathText value={value} ranges={[[3, 9]]} /></span>);

  const text = screen.getByTestId("path");
  expect(text.textContent).toBe(value);
  expect([...text.children].map((part) => [part.className, part.textContent])).toEqual([["path-parent", "study/aws-cli.30820e637a51.s1/"], ["path-final", "space #?%/"]]);
  expect(text.querySelector(".path-final")?.textContent).toBe("space #?%/");
  expect([...text.querySelectorAll("mark")].map((mark) => mark.textContent)).toEqual(["dy/aws"]);
});

it("orders a row's controls as they appear: path, copy, Details, tags, then the cells", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const base = row(0, { description: "Quarterly reports", path: "reports/q3", tags: { owner: "platform" } });
  const tagged = { ...base, kind: null, selectorRef: "work", storageName: "work", storageRef: "work" };
  const columns = rowColumns(display, true, promotedTags([tagged]), true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={display} onOpen={() => {}} onTag={() => {}} row={tagged} terms={[]} visiblePath={tagged.path} />
  </ul></TooltipProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);

  const item = await screen.findByRole("listitem");
  const tabStops = [...item.querySelectorAll<HTMLElement>("a[href], button")].filter((element) => element.tabIndex >= 0).map((element) => element.getAttribute("aria-label"));
  expect(tabStops).toEqual([
    "work:reports/q3",
    "Copy work:reports/q3",
    "Details for work:reports/q3",
    "Filter to lifecycle: durable",
    "Filter to owner: platform",
    "Filter to kind: kind-01",
    "Filter to project: project-01",
  ]);
  // The path's title says where it leads; Details ends the path's line.
  expect(within(item).getByRole("link", { name: "work:reports/q3" }).getAttribute("title")).toBe("Open reports/q3");
  expect(item.querySelector(".path-name > .row-details")).toBeTruthy();
  // The marker follows the path on its one line; a list of registered paths leads with no kind icon.
  const flow = item.querySelector(".path-flow")!;
  expect([...flow.children].map((child) => child.className)).toEqual(["path-link", "observation-marker"]);
  expect(flow.querySelector(".observation-marker")?.textContent).toBe("never refreshed");
  expect(flow.querySelector(".path-link")?.getAttribute("title")).toBe("Open reports/q3");
  expect(item.querySelector("svg.lucide-folder, svg.lucide-file, svg.lucide-bookmark")).toBeNull();
});

it("gives a phone's row the list's first key columns as labeled facts, and marks the header's other key columns to be left out there", async () => {
  const keys = ["run.status", "run.started", "run.cpu-hours", "run.duration-s", "run.missing", "run.tool"];
  const fields = [...keys.map((key) => ({ kind: "attribute" as const, key })), { kind: "tag" as const, key: "owner" }];
  const listed = { ...row(0, { path: "sigma/results-1", tags: { owner: "platform" } }), attributes: { "run.status": "failed", "run.started": "2026-12-09T14:40", "run.cpu-hours": 119.9, "run.duration-s": 6480, "run.tool": "align" }, selectorRef: "work", storageName: "work", storageRef: "work" };
  const columns = { ...rowColumns(display, true, { kind: false, project: false }, true), fields };
  const root = createRootRoute({ component: () => <TooltipProvider><PathListHeader columns={columns} /><ul>
    <PathListRow columns={columns} compact display={display} onTag={() => {}} row={listed} terms={[]} visiblePath={listed.path} />
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  // The first five columns, each where the row has a value, under their labels; the hover names the key.
  const facts = (await screen.findByRole("listitem")).querySelector("dl.mobile-keys")!;
  expect([...facts.children].map((fact) => [fact.querySelector("dt")!.textContent, fact.querySelector("dd")!.textContent])).toEqual([["status", "failed"], ["started", "9 Dec 2026, 14:40"], ["cpu-hours", "119.9"], ["duration-s", "1h 48m"]]);
  expect(facts.firstElementChild!.getAttribute("title")).toBe("run.status: failed");
  // The header names the same five on a phone: the sixth and the seventh are left out there.
  const headings = [...document.querySelectorAll(".path-list-header .key-heading")];
  expect(headings.map((heading) => heading.classList.contains("key-heading-extra"))).toEqual([false, false, false, false, false, true, true]);
});

it("keeps the project among the row's tags below 768 px, where its column is dropped", async () => {
  const tagged = { ...row(0, { path: "reports/q3", tags: { owner: "platform" } }), selectorRef: "work", storageName: "work", storageRef: "work" };
  const hidden = { ...display, showTags: false };
  const columns = rowColumns(hidden, true, promotedTags([tagged]), true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={hidden} onTag={() => {}} row={tagged} terms={[]} visiblePath={tagged.path} />
    <PathListRow columns={columns} compact display={hidden} onTag={() => {}} row={tagged} terms={[]} visiblePath={tagged.path} />
  </ul></TooltipProvider> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<RouterProvider router={router} />);

  const [wide, compact] = await screen.findAllByRole("listitem");
  expect(wide.querySelector(".tag-overflow-trigger")?.textContent).toBe("+2 tags");
  expect(compact.querySelector(".tag-overflow-trigger")?.textContent).toBe("+3 tags");
});

/** designRule is the declarations of one rule in the shared stylesheet. */
async function designRule(selector: string) {
  const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
  const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
  const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
  return new RegExp(`(?:^|\\n)${selector.replace(".", "\\.")} \\{([^}]*)\\}`).exec(css)?.[1] ?? "";
}

/** renderLocated renders one row of a list across storages, at location, with path visible. */
async function renderLocated(location: string[], path: string, visiblePath = path) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const columns = rowColumns(display, true, { kind: false, project: false }, true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={columns} display={display} onTag={() => {}} row={{ ...row(0, { path }), location, selectorRef: "work", storageName: "work", storageRef: "work" }} terms={[]} visiblePath={visiblePath} />
  </ul></TooltipProvider> });
  const index = createRoute({ getParentRoute: () => root, path: "/" });
  render(<RouterProvider router={createRouter({ routeTree: root.addChildren([index]), history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  return screen.findByRole("listitem");
}

it("leads a path with its location, dim, and shows a storage's root as its location alone, the last part bold", async () => {
  const item = await renderLocated(["devbox", "/projects"], "data/example/samples");
  const flow = item.querySelector(".path-flow")!;
  expect(flow.querySelector(".path-location.dim")?.textContent).toBe("devbox › /projects › ");
  expect(flow.querySelector(".path-final")?.textContent).toBe("samples");
  // The link is the path, and its accessible name stays the row's selector.
  expect(item.querySelector("a.path-link")!.textContent).toBe("data/example/samples");
  expect(item.querySelector("a.path-link")!.getAttribute("aria-label")).toBe("work:data/example/samples");
  cleanup();

  const root = await renderLocated(["devbox", "/projects"], "", "/projects");
  expect(root.querySelector(".path-location")?.textContent).toBe("devbox › ");
  expect(root.querySelector(".path-final")?.textContent).toBe("projects");
  expect(root.querySelector("a.path-link")!.getAttribute("aria-label")).toBe("work: (storage root)");
  cleanup();

  // A Bucket's root is its name alone: nothing leads it.
  const bucket = await renderLocated(["archive"], "", "archive");
  expect(bucket.querySelector(".path-location")).toBeNull();
  expect(bucket.querySelector(".path-final")?.textContent).toBe("archive");
});

it("shortens a long location in its middle, never its last part, with the whole location as its title", async () => {
  const mount = "/projects/example-suite/src/tools/engine/build";
  expect(shortLocation(["example-host", mount])).toEqual(["example-host", "/projects/…/tools/engine/build"]);
  // A short location, an alias and a Bucket's name stay whole.
  expect(shortLocation(["devbox", "/projects"])).toEqual(["devbox", "/projects"]);
  expect(shortLocation(["demo-host", `alias-${"x".repeat(60)}`])).toEqual(["demo-host", `alias-${"x".repeat(60)}`]);
  expect(shortLocation([`bucket-${"y".repeat(60)}`])).toEqual([`bucket-${"y".repeat(60)}`]);
  // However tight, the first component and the last stay.
  expect(shortLocation(["example-host", mount], 10)).toEqual(["example-host", "/projects/…/build"]);

  const item = await renderLocated(["example-host", mount], "output/report");
  const prefix = item.querySelector(".path-location")!;
  expect(prefix.getAttribute("title")).toBe(`example-host › ${mount}`);
  expect(prefix.querySelector("[aria-hidden]")?.textContent).toBe("example-host › /projects/…/tools/engine/build › ");
  expect(prefix.querySelector(".visually-hidden")?.textContent).toBe(`example-host › ${mount} › `);
});

it("shows an unread-only saved row's figures plain, with no lower-bound tooltip", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const base = row(0, { path: "reports/q3" });
  const saved = v1Path({ ...base, coverage: "truncated", stats: { ...base.stats!, bytes: 2048, allocated_bytes: 8192 } });
  const partial = { ...rowFields({ ...saved, observation: { ...observationOf(saved)!, unread_entries_only: 2 } }), exclusions: { permission_denied: 2, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 }, selectorRef: "work", storageName: "work", storageRef: "work" };
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={rowColumns(display, false, { kind: false, project: false }, true)} display={display} onTag={() => {}} row={partial} terms={[]} visiblePath={partial.path} />
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const item = await screen.findByRole("listitem");
  const size = item.querySelector("[data-label='Size'] > span")!;
  expect(size.getAttribute("title")).toBe("On disk: 8.0 KiB · Apparent size: 2.0 KiB");
  expect(size.getAttribute("aria-label")).toBe(`${size.textContent}; subtree or entry size`);
  expect(item.querySelector("[data-label='Files'] > span")!.getAttribute("title")).toBe(`${base.stats!.count.toLocaleString()} files or objects, not counting folders`);
  expect(item.textContent).not.toMatch(/≥|\+|at least|could not/);
});

it("shows a row's exact size and files as tooltips only while each count is exact in JavaScript", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  // The wire's 2^53 + 1 parses to 2^53, so its digits would be wrong; the rounded figure stays.
  const huge: number = JSON.parse("9007199254740993");
  const base = row(0, { path: "reports/q3" });
  const rows = [
    { ...base, coverage: "full" as const, stats: { ...base.stats!, bytes: huge, count: huge }, selectorRef: "work", storageName: "work", storageRef: "work" },
    { ...base, path: "reports/q4", coverage: "full" as const, stats: { ...base.stats!, bytes: 4_096, allocated_bytes: 8_192, count: 3 }, selectorRef: "work", storageName: "work", storageRef: "work" },
  ];
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    {rows.map((item) => <PathListRow key={item.path} columns={rowColumns(display, false, { kind: false, project: false }, true)} display={display} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />)}
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const [unsafe, safe] = await screen.findAllByRole("listitem");
  expect(unsafe.querySelector("[data-label='Size'] > span")!.textContent).toBe("—");
  expect(unsafe.querySelector("[data-label='Size'] > span")!.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 8.0 PiB");
  expect(unsafe.querySelector("[data-label='Files'] > span")!.textContent).toBe(huge.toLocaleString());
  expect(unsafe.querySelector("[data-label='Files'] > span")!.hasAttribute("title")).toBe(false);
  expect(safe.querySelector("[data-label='Size'] > span")!.textContent).toBe("8.0 KiB");
  expect(safe.querySelector("[data-label='Size'] > span")!.getAttribute("title")).toBe("On disk: 8.0 KiB · Apparent size: 4.0 KiB");
  expect(safe.querySelector("[data-label='Files'] > span")!.getAttribute("title")).toBe("3 files or objects, not counting folders");
});

it("says a row's space on disk beside its exact size, where the record knows it", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const base = row(0, { path: "reports/q3" });
  // The path reaches the row as the Registered paths page converts the record's answer.
  const path = v1Path({ ...base, coverage: "full", stats: { ...base.stats!, bytes: 4_096, allocated_bytes: 12_288 } });
  const item = { ...rowFields(path), selectorRef: "work", storageName: "work", storageRef: "work" };
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={rowColumns(display, false, { kind: false, project: false }, true)} display={display} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const listed = await screen.findByRole("listitem");
  expect(listed.querySelector("[data-label='Size'] > span")!.getAttribute("title")).toBe("On disk: 12.0 KiB · Apparent size: 4.0 KiB");
});

it("keeps one figure in each size cell and labels the measurements in hover", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const base = row(0, { path: "reports/q3" });
  const rows = [
    { ...base, coverage: "truncated" as const, stats: { ...base.stats!, bytes: 10_066_330, allocated_bytes: 3_250_586 }, selectorRef: "work", storageName: "work", storageRef: "work" },
    // A Filesystem whose space on disk is unknown says so, rather than reading as a Bucket.
    { ...base, path: "reports/q4", coverage: "full" as const, stats: { ...base.stats!, bytes: 10_066_330, allocated_bytes: null }, selectorRef: "work", storageName: "work", storageRef: "work" },
    { ...base, storage_id: "bk_d6jc2u0fctc5g3p2m7hg", coverage: "full" as const, path: "reports/q5", stats: { ...base.stats!, bytes: 10_066_330 }, selectorRef: "media", storageName: "media", storageRef: "media" },
  ];
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    {rows.map((item) => <PathListRow key={item.path} columns={rowColumns(display, false, { kind: false, project: false }, true)} display={display} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />)}
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const [known, unknown, bucket] = await screen.findAllByRole("listitem");
  expect(known.querySelector("[data-label='Size']")!.textContent).toBe("≥3.1 MiB");
  expect(unknown.querySelector("[data-label='Size']")!.textContent).toBe("—");
  expect(known.querySelector("[data-label='Size'] > span")!.getAttribute("title")).toBe("On disk: ≥3.1 MiB · Apparent size: ≥9.6 MiB");
  expect(unknown.querySelector("[data-label='Size'] > span")!.getAttribute("title")).toBe("On disk: unavailable · Apparent size: 9.6 MiB");
  expect(bucket.querySelector("[data-label='Size'] > span")!.getAttribute("title")).toBe("Size: 9.6 MiB");
  expect(bucket.querySelector("[data-label='Size']")!.textContent).toBe("9.6 MiB");
});

it("offers a Filesystem list an Apparent size column, off by default, beside its On disk size", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  // Only a list holding Filesystems offers the column, after the promoted tags.
  expect(listColumnChoices({ kind: false, project: true }, true)).toEqual(["descriptions", "showTags", "project", "kind", "apparentSize", "registered", "modified", "refreshed"]);
  expect(listColumnChoices({ kind: false, project: true }, false)).not.toContain("apparentSize");
  expect(rowColumns(display, false, { kind: false, project: false }, true).apparentSize).toBe(false);
  expect(rowColumns({ ...display, apparentSize: true }, false, { kind: false, project: false }, false).apparentSize).toBe(false);

  const shown = { ...display, apparentSize: true };
  const columns = rowColumns(shown, false, { kind: false, project: false }, true);
  const tracks = pathListStyle(columns) as Record<string, string>;
  expect(tracks["--path-tracks"]).toContain("minmax(96px, max-content) minmax(96px, max-content) minmax(80px, max-content)");
  const base = row(0, { path: "reports/q3" });
  const rows = [
    { ...base, coverage: "truncated" as const, stats: { ...base.stats!, bytes: 10_066_330, allocated_bytes: 3_250_586 }, selectorRef: "work", storageName: "work", storageRef: "work" },
    { ...base, storage_id: "bk_d6jc2u0fctc5g3p2m7hg", coverage: "full" as const, path: "reports/q5", stats: { ...base.stats!, bytes: 10_066_330 }, selectorRef: "media", storageName: "media", storageRef: "media" },
  ];
  const root = createRootRoute({ component: () => <TooltipProvider>
    <PathListHeader columns={columns} />
    <ul>{rows.map((item) => <PathListRow key={item.path} columns={columns} display={shown} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />)}</ul>
  </TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const [filesystem, bucket] = await screen.findAllByRole("listitem");
  expect(screen.getByText("Apparent size")).toBeTruthy();
  // The Filesystem row leads with its space on disk and gives its length in the column, both bounded alike.
  expect(filesystem.querySelector("[data-label='Size']")!.textContent).toBe("≥3.1 MiB");
  expect(filesystem.querySelector("[data-label='Apparent size']")!.textContent).toBe("≥9.6 MiB");
  expect(filesystem.querySelector(".mobile-facts")!.textContent).toContain("Apparent size: ≥9.6 MiB");
  // A Bucket's one size is its length, so its cell in the column stays empty.
  expect(bucket.querySelector("[data-label='Size']")!.textContent).toBe("9.6 MiB");
  expect(bucket.querySelector("[data-label='Apparent size']")!.textContent).toBe("");
});

it("shows a Filesystem row's known space on disk when its length is unknown", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const base = row(0, { path: "reports/q3" });
  const folder = { ...base, stats: { ...base.stats!, bytes: null, allocated_bytes: 4_096 }, selectorRef: "work", storageName: "work", storageRef: "work" };
  const file = { ...base, path: "reports/q3.csv", kind: "file" as const, stats: null, exact: { bytes: null, allocated_bytes: 4_096, modified_at: null }, selectorRef: "work", storageName: "work", storageRef: "work" };
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    {[folder, file].map((item) => <PathListRow key={item.path} columns={rowColumns(display, false, { kind: false, project: false }, true)} display={display} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />)}
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const rows = await screen.findAllByRole("listitem");
  expect(rows.map((item) => item.querySelector("[data-label='Size']")!.textContent)).toEqual(["≥4.0 KiB", "4.0 KiB"]);
});

it("lets the size and files columns grow to their widest value, so the gap always parts them", async () => {
  const tracks = (pathListStyle(rowColumns(display, true, { kind: false, project: false }, true)) as Record<string, string>);
  // A wide value in both, `157.0 GiB` beside `1,505,254`, widens its track rather than overflowing into the other.
  for (const width of ["--path-tracks", "--path-tracks-narrow", "--path-tracks-compact"]) {
    expect(tracks[width]).toContain("minmax(96px, max-content) minmax(80px, max-content)");
  }
  expect(await designRule(".path-list-grid")).toContain("column-gap: 16px");
});

it("shows each overlapping row's saved disk count once", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const base = { ...row(0), selectorRef: "work", storageName: "work", storageRef: "work" };
  const exclusions = { permission_denied: 0, symlink: 0, budget: 0, io_error: 0 };
  const rows = [
    { ...base, path: "data", exclusions: { ...exclusions, nested_mount: 2 } },
    { ...base, path: "data/sub", exclusions: { ...exclusions, nested_mount: 1 } },
  ];
  const columns = rowColumns(display, false, { kind: false, project: false }, true);
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    {rows.map((item) => <PathListRow key={item.path} columns={columns} display={display} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />)}
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const [parent, child] = await screen.findAllByRole("listitem");
  expect(within(parent).queryAllByText("2 folders here are on other disks and are not counted")).toHaveLength(1);
  expect(within(child).queryAllByText("1 folder here is on another disk and is not counted")).toHaveLength(1);
});

it("holds a row's description and tags lines while they are shown, so every row is one height", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const plain = { ...row(0, { path: "reports/q3", description: null }), selectorRef: "work", storageName: "work", storageRef: "work", tags: {} };
  const shown = { ...display, descriptions: true, showTags: true };
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    <PathListRow columns={rowColumns(shown, false, { kind: false, project: false }, false)} display={shown} onTag={vi.fn()} row={plain} terms={[]} visiblePath="reports/q3" />
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  const item = await screen.findByRole("listitem");
  expect(item.querySelectorAll(".path-detail")).toHaveLength(1);
  expect(item.querySelectorAll(".path-tag-line")).toHaveLength(1);
});

it("says what a Bucket's refresh found in plain words, folder or file, with the contract's word in the title", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const columns = rowColumns(display, true, { kind: true, project: true }, true);
  const rows = (["object_and_prefix", "prefix", "object"] as const).map((kind, index) => ({ ...row(index, { path: `k${index}` }), kind, selectorRef: "work", storageName: "work", storageRef: "work" }));
  const root = createRootRoute({ component: () => <TooltipProvider><ul>
    {rows.map((item) => <PathListRow columns={columns} display={display} key={item.path} onTag={() => {}} row={item} terms={[]} visiblePath={item.path} />)}
  </ul></TooltipProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  const cells = await screen.findAllByLabelText(/^found as /);
  expect(cells.map((cell) => [cell.textContent, cell.getAttribute("title")])).toEqual([["folder", "object_and_prefix"], ["folder", "prefix"], ["file", "object"]]);
});
