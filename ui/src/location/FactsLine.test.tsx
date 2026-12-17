import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { storageListQuery } from "../api/v1/storage";
import { archive, archiveRoot } from "../test/v1";
import { FactsLine, factName } from "./FactsLine";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const attributes = {
  "run.duration-s": 6480, "run.status": "failed", "error.process": "ALIGN:SORT (sample_1)", "run.work-dir": "work/sigma/", "run.runs": 5, "run.note": "kept",
};

async function renderFacts(setting: string[] | undefined, given: Record<string, unknown> = attributes) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...archiveRoot, attributes: setting ? { "ui.header-attributes": JSON.stringify(setting) } : {} })));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(storageListQuery.queryKey, [archive]);
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}><FactsLine attributes={given} storageID={archive.id} /><p>rendered</p></QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
  await screen.findByText("rendered");
}

const facts = () => [...document.querySelectorAll(".fact")].map((fact) => `${fact.querySelector("dt")?.textContent} ${fact.querySelector("dd")?.textContent}`);

it("names a fact by its key's leaf as it is typed, unit suffix and all, an error's key saying so", () => {
  expect([factName("run.duration-s"), factName("run.latest-status"), factName("error.process"), factName("survey.catalog-bytes")]).toEqual(["duration-s", "latest-status", "error.process", "catalog-bytes"]);
});

it("shows the keys the storage lists that the path carries, in the storage's order, each under its label, and leaves a place to the related paths", async () => {
  await renderFacts(["run.status", "error.process", "run.missing", "run.work-dir", "run.duration-s", "run.cpu-hours", "run.runs"], { ...attributes, "run.cpu-hours": 119.9 });

  const row = await screen.findByLabelText("Key facts");
  // A key the path lacks is skipped; the work directory, a place, is a related path's; the note is not listed.
  // Every fact has its label, the first too, and a label that names the unit is not followed by it again.
  expect(facts()).toEqual(["status failed", "error.process ALIGN:SORT (sample_1)", "duration-s 1h 48m", "cpu-hours 119.9", "runs 5"]);
  // A fact's hover names its attribute key, so it is found in the Registered panel.
  expect(row.querySelector(".fact")?.getAttribute("title")).toBe("run.status: failed");
  // Only a key of the error namespace is marked.
  expect([...row.querySelectorAll(".fact")].map((fact) => fact.getAttribute("data-kind"))).toEqual([null, "error", null, null, null]);
});

it("shows the first facts alone where a card asks for a few", async () => {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...archiveRoot, attributes: { "ui.header-attributes": JSON.stringify(["run.status", "run.duration-s", "run.runs"]) } })));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(storageListQuery.queryKey, [archive]);
  const root = createRootRoute({ component: () => <QueryClientProvider client={client}><FactsLine attributes={attributes} limit={2} storageID={archive.id} /></QueryClientProvider> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);

  await screen.findByLabelText("Key facts");
  expect(facts()).toEqual(["status failed", "duration-s 1h 48m"]);
});

it("shows no line without the storage's setting, or where the path carries none of its keys", async () => {
  await renderFacts(undefined);
  expect(screen.queryByLabelText("Key facts")).toBeNull();
  cleanup();

  await renderFacts(["run.status"], { "run.note": "kept" });
  expect(screen.queryByLabelText("Key facts")).toBeNull();
});
