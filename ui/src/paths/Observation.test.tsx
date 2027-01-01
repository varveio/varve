import { vocabulary } from "../api/vocabulary.gen";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { Path } from "../api/v1/paths";
import { pathRowFromRegistration, type PathRow } from "../explorer/legacyRows";
import { workUsage } from "../test/v1-usage";
import { countedInUse, HeaderLine, observationFacts, ReadGaps, RefreshDetails } from "./Observation";

afterEach(cleanup);

const unrefreshed = { storage_id: "bk_00000000000000000000", path: "runs", registered: true, kind: null, observed_at: null, coverage: null, stats: null, exact: null, exclusions: null, tags: {}, attributes: {} } as unknown as PathRow;
const run = { publishedAt: "2026-11-20T17:44:56Z", currentThrough: "2026-11-20T17:44:56Z" };
const none = { permission_denied: 0, nested_mount: 0, symlink: 0, budget: 0, io_error: 0 };
const measured = (overrides: Partial<PathRow> = {}) => ({ ...unrefreshed, storage_id: "fs_00000000000000000000", kind: "directory", coverage: "full", stats: { bytes: 41 * 1024 ** 3, count: 310442, modified_at: null }, observed_at: "2026-11-20T15:00:00Z", current_through: "2026-11-20T15:00:00Z", observation_source: "live", exclusions: none, ...overrides }) as unknown as PathRow;
const line = () => screen.getByLabelText("Path facts").textContent;

it("says a never-refreshed path is not refreshed yet when its storage has no inventory", () => {
  render(<HeaderLine row={unrefreshed} />);

  expect(line()).toBe("Not refreshed yet.");
});

it("says only that a never-refreshed path is not refreshed yet and what its button reads, never what the inventory holds", () => {
  render(<HeaderLine row={unrefreshed} refresh={{ reads: "live" }} run={run} />);

  expect(line()).toBe("Not refreshed yet. Refresh reads this path live.");
});

it("promises no live read where the button reads the inventory, and names another machine first", () => {
  render(<HeaderLine machine="laptop" row={unrefreshed} refresh={{ reads: "inventory" }} run={run} />);

  expect(line()).toBe("On laptop · Not refreshed yet. Refresh reads the inventory in use.");
});

it("says what a measurement is in one line, with no coverage badge when complete", () => {
  render(<HeaderLine row={measured()} />);

  expect(line()).toMatch(/^— on disk in 310,442 files · refreshed .+ ago$/);
  // The one figure is the space on disk; the length is its hover, under its own name.
  expect(screen.getByText("— on disk").getAttribute("title")).toBe("On disk: unavailable · Apparent size: 41.0 GiB");
  expect(screen.queryByText(/Partly refreshed|Complete/)).toBeNull();
});

it("shows a partial measurement's figures plain: no bound, reason, tooltip or control on the line", () => {
  const { rerender } = render(<HeaderLine row={measured({ coverage: "truncated", exclusions: { ...none, permission_denied: 17, nested_mount: 3 } })} />);

  expect(line()).toMatch(/^— on disk in 310,442 files · refreshed .+ ago$/);
  expect(screen.queryByRole("button")).toBeNull();
  // The figure's hover names its two sizes and nothing of the coverage.
  expect([...document.querySelectorAll("[title]")].map((node) => node.getAttribute("title"))).toEqual(["On disk: unavailable · Apparent size: 41.0 GiB"]);
  expect(screen.queryByText("Partly refreshed")).toBeNull();

  rerender(<HeaderLine row={measured({ coverage: "truncated", observation_source: "inventory", path: "", stats: { bytes: 12 * 1024 ** 3, count: 850, modified_at: null }, exclusions: { ...none, io_error: 18 } })} />);
  expect(line()).toMatch(/^— on disk in 850 files · inventory of \d+ \w{3} \d{4}$/);
  expect(line()).not.toMatch(/could not|\+|at least/);
});

it("says a Filesystem's two sizes, its space on disk even where its length is unknown, and a Bucket's one size", () => {
  const { rerender } = render(<HeaderLine row={measured({ stats: { bytes: null, allocated_bytes: 4096, count: 3, modified_at: null } })} />);
  expect(line()).toMatch(/^4\.0 KiB on disk in 3 files · refreshed .+ ago$/);
  expect(screen.getByText("4.0 KiB on disk").getAttribute("title")).toBe("On disk: 4.0 KiB · Apparent size: —");

  rerender(<HeaderLine row={measured({ storage_id: "bk_00000000000000000000" })} />);
  expect(line()).toMatch(/^41.0 GiB in 310,442 files · refreshed .+ ago$/);
});

it("says what a registered path's size leaves out by what its storage shows: lengths, not space on disk", () => {
  const partial = measured({ stats: { bytes: 4096, count: 5, modified_at: null, unsized_files: 3 } });
  const { rerender } = render(<HeaderLine row={partial} sizeBasis="logical" />);
  expect(screen.getByText("Sizes exclude 3 files with no recorded length.")).toBeTruthy();

  rerender(<HeaderLine row={partial} />);
  expect(screen.queryByText(/with no recorded length/)).toBeNull();
});

it("tells once in a read's result what it could not open, its count leading to what is known", async () => {
  const onOpen = vi.fn();
  const { container, rerender } = render(<ReadGaps exclusions={{ ...none, permission_denied: 12, io_error: 5, nested_mount: 3 }} onOpen={onOpen} />);

  expect(container.textContent).toBe("Couldn't open 17 entries; sizes leave them out.");
  await userEvent.click(screen.getByRole("button", { name: "17 entries" }));
  expect(onOpen).toHaveBeenCalledOnce();

  rerender(<ReadGaps exclusions={{ ...none, io_error: 1 }} />);
  expect(container.textContent).toBe("Couldn't open 1 entry; sizes leave it out.");

  // A refresh stopped at its limit says so too.
  rerender(<ReadGaps exclusions={{ ...none, budget: 1 }} />);
  expect(container.textContent).toBe("The refresh stopped at its limit; sizes leave out what it did not reach.");

  // Volumes mounted inside and symlinks not followed are by design: nothing to tell.
  rerender(<ReadGaps exclusions={{ ...none, nested_mount: 3, symlink: 10126 }} />);
  expect(container.textContent).toBe("");
  rerender(<ReadGaps exclusions={null} />);
  expect(container.textContent).toBe("");
});

it("says a root listed with no measurement was listed, and its words open the listing", async () => {
  const onToggle = vi.fn();
  const listing = { controls: "details", expanded: false, onToggle };
  const root = { ...unrefreshed, path: "" } as PathRow;
  render(<HeaderLine listing={listing} row={root} refresh={{ lists: "bucket" }} run={run} />);

  expect(line()).toMatch(/^Listed .+ ago · no total yet$/);
  expect(screen.queryByText(/Not refreshed yet/)).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: /^Listed / }));
  expect(onToggle).toHaveBeenCalledOnce();
});

it("ends a root line that names no inventory with the way to the one attached", async () => {
  const onToggle = vi.fn();
  render(<HeaderLine listing={{ controls: "details", expanded: false, onToggle }} row={measured({ path: "" })} run={run} />);

  expect(line()).toMatch(/^— on disk in 310,442 files · refreshed .+ ago · inventory listed .+ ago$/);
  await userEvent.click(screen.getByRole("button", { name: /^inventory listed / }));
  expect(onToggle).toHaveBeenCalledOnce();
});

it("says a missing path was missing, in the same one line", () => {
  render(<HeaderLine row={measured({ kind: "absent", stats: null })} />);

  expect(line()).toMatch(/^Missing when last refreshed · refreshed .+ ago$/);
});

it("says what the button does when a newer inventory is in use, by the button's label", () => {
  const observed = { ...unrefreshed, kind: "prefix", observed_at: "2026-11-01T00:00:00Z", current_through: "2026-11-01T00:00:00Z", observation_source: "live" } as unknown as PathRow;
  const newer = () => screen.getByText(/A newer inventory is in use/).textContent;

  const { rerender } = render(<HeaderLine row={observed} refresh={{ reads: "live" }} run={run} />);
  expect(newer()).toMatch(/\. Refresh reads storage directly, not the inventory\.$/);

  rerender(<HeaderLine row={observed} refresh={{ reads: "inventory" }} run={run} />);
  expect(newer()).toMatch(/\. Refresh reads that inventory\.$/);

  // At a root the button takes a new inventory: the line never says it reads the one in use.
  rerender(<HeaderLine row={{ ...observed, path: "" } as PathRow} refresh={{ lists: "bucket" }} run={run} />);
  expect(newer()).toMatch(/\. Refresh lists the whole bucket again\.$/);
  expect(newer()).not.toMatch(/reads/);

  rerender(<HeaderLine row={observed} run={run} />);
  expect(newer()).toContain(`A newer inventory is in use. ${vocabulary["inventory-date"].term}: `);
  expect(newer()).toMatch(/ ago\.$/);
});

it("tells a newer inventory by the digits a Date drops", () => {
  const at = (digits: string) => `2026-11-24T03:10:00.${digits}Z`;
  const observed = { ...unrefreshed, kind: "prefix", observed_at: at("000000000"), current_through: at("000000000"), observation_source: "live" } as unknown as PathRow;

  render(<HeaderLine row={observed} run={{ publishedAt: at("000001000"), currentThrough: at("000001000") }} />);
  expect(screen.getByText(/A newer inventory is in use/)).toBeTruthy();
});

it("says in its details what show says of a stored observation whose only shortfall is unread entries", () => {
  const path = {
    storage_id: "fs_d6jc2s8fctc5g3p2m7g0",
    path: "d",
    registered_at: "2026-11-20T09:30:00.000000000Z",
    updated_at: "2026-11-25T16:49:12.301554870Z",
    description: null,
    tags: {},
    effective_tags: {},
    attributes: {},
    registration_method: "manual",
    observation: {
      observed_at: "2026-11-25T16:48:43.007311250Z", current_through: "2026-11-25T16:48:43.007311250Z",
      source: "inventory",
      inventory_id: "inv_d6jd41gfctc5g3p2m7k0",
      kind: "directory",
      coverage: "truncated",
      unread_entries_only: 1,
      entry: null,
      subtree: { file_count: 4, size_bytes: 4096, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 5, last_modified_at: null },
      exclusions: { permission_denied: 0, nested_mount: 0, symlink: 0, over_budget: 0, io_error: 1 },
    },
  } satisfies Path;
  const coverage = (answer: Path) => {
    render(<RefreshDetails row={pathRowFromRegistration(answer)} />);
    const text = screen.getByText("Coverage").parentElement?.textContent;
    cleanup();

    return text;
  };

  expect(coverage(path)).toBe("CoveragePartly refreshed — 1 entry could not be read in this inventory.");
  // Without the member, an io_error count alone says nothing of why: the figures are lower bounds.
  const { unread_entries_only: _, ...bounded } = path.observation;
  expect(coverage({ ...path, observation: bounded })).toBe("CoveragePartly refreshed. Known sizes and entry counts are lower bounds.");
});

it("gives the size alone for a storage whose listings record no space on disk", () => {
  const row = measured({ stats: { bytes: 4096, allocated_bytes: null, count: 3, modified_at: null } });
  const facts = observationFacts(row, "logical");
  expect(facts.slice(0, 2).map((fact) => fact.label)).toEqual(["Size", "On disk"]);
  expect(facts[1].value).toBeNull();
  render(<HeaderLine row={row} sizeBasis="logical" />);
  expect(screen.getByLabelText("Path facts").textContent).toContain("4.0 KiB in 3 files");
});

it("bounds both saved subtree figures and keeps exact entries and unread-only figures bare", () => {
  const stats = { bytes: 10_100_000, allocated_bytes: 3_260_416, count: 3, modified_at: null };
  const subtree = measured({ coverage: "truncated", stats });
  const file = measured({ coverage: "truncated", kind: "file", exact: stats });
  const sizes = (row: PathRow) => observationFacts(row).slice(0, 2).map(({ label, value }) => <div key={label}><span>{label}</span> {value}</div>);
  const { rerender } = render(<>{sizes(subtree)}</>);
  expect(screen.getByText("Apparent size").parentElement?.textContent).toBe("Apparent size ≥9.6 MiB");
  expect(screen.getByText("On disk").parentElement?.textContent).toBe("On disk ≥3.1 MiB");

  for (const bare of [file, { ...subtree, unread_entries_only: 1 }]) {
    rerender(<>{sizes(bare)}</>);
    expect(screen.getByText("Apparent size").parentElement?.textContent).toBe("Apparent size 9.6 MiB");
    expect(screen.getByText("On disk").parentElement?.textContent).toBe("On disk 3.1 MiB");
  }
});

it("gives no figure of a path's own while what another inventory in use counts there is being read", () => {
  const row = measured({ observation_source: "inventory", observation_inventory_id: "inv_d6jf8q0fctc5g3p2m7k0" });
  render(<HeaderLine counted={countedInUse(row, "inv_d6jd41gfctc5g3p2m7j0", { isError: false, isFetching: true, isLoading: true })} end="3 registered paths" row={row} />);

  expect(screen.getByLabelText("Path facts").textContent).toBe(" · 3 registered paths");
});

it("says nothing of the sizes a path's own measurement leaves out while another inventory's figure is being read", () => {
  const row = measured({ observation_source: "inventory", observation_inventory_id: "inv_d6jf8q0fctc5g3p2m7k0" });
  render(<HeaderLine counted="pending" row={{ ...row, stats: { ...row.stats!, unsized_files: 2 } }} sizeBasis="logical" />);

  expect(screen.queryByText(/^Sizes exclude/)).toBeNull();
});

it("keeps a path's own figure where the inventory in use has another disk there, which it does not count", () => {
  const row = measured({ observation_source: "live", observation_inventory_id: null });
  const usage = { ...workUsage, kind: "directory" as const, issue: "nested_mount" as const, children: [], subtree: { ...workUsage.subtree, file_count: 0, size_bytes: 0, allocated_bytes: 0 } };

  expect(countedInUse(row, usage.inventory_id, { data: usage, isError: false, isFetching: false, isLoading: false })).toBeUndefined();
});
