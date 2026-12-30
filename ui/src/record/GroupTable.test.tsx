import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { groupTableQuery, type Grouping, type ListBasis, type PathGroup } from "./group";
import { GroupTable } from "./GroupTable";
import type { PathGroupValue } from "./model";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

/** value is a group value of `paths` paths with `hours` hours, and its cells when it has any. */
function value(name: string | null, paths: number, hours: number | null, columns?: PathGroup): PathGroupValue {
  return {
    value: name, path_count: paths, truncated_count: 0, unobserved_count: 0, cost_unknown_count: 0,
    attributes: { "x.hours": { count: hours === null ? 0 : paths, other_count: 0, sum: hours, min: null, max: null } },
    ...(columns ? { columns } : {}),
  } as unknown as PathGroupValue;
}

function group(values: PathGroupValue[], total = values.length): PathGroup {
  return { basis: "partition", storages: [], overlaps: false, total_values: total, values };
}

/** CELLS are the 14 values of the column key a row holds: c0 with 14 paths down to c13 with 1. */
const CELLS = Array.from({ length: 14 }, (_, index) => value(`c${index}`, 14 - index, (14 - index) * 2));

function renderTable(grouping: Grouping | ((setGrouping: (next: Grouping) => void) => Grouping), rowCells = CELLS, rowValues = 1, { basis }: { basis: ListBasis } = { basis: "logical" }) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({
    items: [], total: 0, next_cursor: null,
    summary: value(null, 105, 210),
    groups: { p: group([value("atlas", 105, 210, group(rowCells, 14))], rowValues), a: group(CELLS) },
  })));
  function Table() {
    const [chosen, setGrouping] = useState<Grouping>();
    const shown = chosen ?? (typeof grouping === "function" ? grouping(setGrouping) : grouping);
    const answer = useQuery(groupTableQuery({ storageIDs: ["bk_1"] }, shown, basis));
    return <>
      <button type="button" onClick={() => setGrouping({ ...shown, measure: { kind: "paths" } })}>Measure paths</button>
      <GroupTable answer={answer} basis={basis} group={shown} hrefFor={() => "/"} loading={answer.isPending} search={{}} />
    </>;
  }
  const root = createRootRoute({ component: Table });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={new QueryClient()}><RouterProvider router={router} /></QueryClientProvider>);
}

function cells(row: HTMLElement) {
  return within(row).getAllByRole("cell").map((cell) => cell.textContent);
}

it("adds up the columns a pivot leaves out in Other, and says how many it shows", async () => {
  renderTable({ rows: "p", columns: "a", measure: { kind: "paths" } });

  const table = await screen.findByRole("table");
  await within(table).findByRole("rowheader", { name: "All" });
  const headers = within(table).getAllByRole("columnheader").map((header) => header.textContent);
  expect(headers.slice(-2)).toEqual(["c11", "Other"]);
  // c12 and c13 hold 2 and 1 of the 105 paths.
  const [all, atlas] = within(table).getAllByRole("row").slice(1);
  expect(cells(all).at(-1)).toBe("3");
  expect(cells(atlas).at(-1)).toBe("3");
  expect(screen.getByText(/Showing 12 of 14 columns; Other adds up the rest\./)).toBeTruthy();
});

it("adds up an attribute's sum, and shows no Other for a measure that does not add up", async () => {
  renderTable({ rows: "p", columns: "a", measure: { kind: "attribute", key: "x.hours", op: "sum" } });
  const table = await screen.findByRole("table");
  await within(table).findByRole("rowheader", { name: "All" });
  expect(cells(within(table).getAllByRole("row")[2]).at(-1)).toBe("6");

  cleanup();
  renderTable({ rows: "p", columns: "a", measure: { kind: "attribute", key: "x.hours", op: "max" } });
  await within(await screen.findByRole("table")).findByRole("rowheader", { name: "All" });
  expect(screen.queryByRole("columnheader", { name: "Other" })).toBeNull();
  expect(screen.getByText(/Showing 12 of 14 columns\./)).toBeTruthy();
});

it("leaves Other unknown where a shown column's cell was not read", async () => {
  // The row read only its 11 largest cells, so c11 is not known.
  renderTable({ rows: "p", columns: "a", measure: { kind: "paths" } }, CELLS.slice(0, 11));
  const table = await screen.findByRole("table");
  await within(table).findByRole("rowheader", { name: "All" });
  expect(cells(within(table).getAllByRole("row")[2]).slice(-2)).toEqual(["…", "…"]);
});

it("names the order the server kept the rows in when it leaves some out", async () => {
  renderTable({ rows: "p", measure: { kind: "attribute", key: "x.hours", op: "sum" } }, CELLS, 1500);
  await within(await screen.findByRole("table")).findByRole("rowheader", { name: "All" });
  expect(screen.getByText(/Showing the 1 values with the most paths, of 1,500\./)).toBeTruthy();
});

it("names a size over both kinds of storage the apparent size, and says it is the length of the files", async () => {
  renderTable({ rows: "p", measure: { kind: "size" } }, CELLS, 1, { basis: undefined });
  const table = await screen.findByRole("table");
  await within(table).findByRole("rowheader", { name: "All" });
  expect(within(table).getAllByRole("columnheader").map((header) => header.textContent)).toEqual(["p", "Apparent size", "Paths"]);
  expect(screen.getByText(/^Apparent size counts the objects under these paths, .* It is the length of the files, on Filesystems too, whose space on disk can differ\.$/)).toBeTruthy();
});

it("marks the column it is ordered by, and orders by the measure once the Paths column goes", async () => {
  renderTable({ rows: "p", measure: { kind: "attribute", key: "x.hours", op: "sum" } });
  const table = await screen.findByRole("table");
  await within(table).findByRole("rowheader", { name: "All" });
  expect(within(table).getByRole("columnheader", { name: /Sum of x.hours/ }).getAttribute("aria-sort")).toBe("descending");
  expect(within(table).getByRole("button", { name: "Sort by p, A to Z" })).toBeTruthy();

  await userEvent.click(within(table).getByRole("button", { name: "Sort by paths, largest first" }));
  expect(within(table).getByRole("columnheader", { name: /^Paths/ }).getAttribute("aria-sort")).toBe("descending");
  await userEvent.click(screen.getByRole("button", { name: "Measure paths" }));
  const measure = await within(table).findByRole("columnheader", { name: /^Paths/ });
  expect(measure.getAttribute("aria-sort")).toBe("descending");
  expect(within(table).getAllByRole("columnheader")).toHaveLength(2);
});
