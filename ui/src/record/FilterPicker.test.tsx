import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import type { PathQuery, PathQueryResult } from "../api/v1/query";
import { archive } from "../test/v1";
import { registered } from "../test/v1-record";
import { FilterPicker, type FilterStep } from "./FilterPicker";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderAttributePicker({
  attributeKey,
  attributeKeys,
  items,
  q = "",
}: {
  attributeKey: string;
  attributeKeys: NonNullable<PathQueryResult["attribute_keys"]>;
  items: PathQueryResult["items"];
  q?: string;
}) {
  const onNavigate = vi.fn();
  const anchor = document.createElement("button");
  document.body.append(anchor);
  vi.stubGlobal("fetch", vi.fn(async (_input: string | URL | Request, init?: RequestInit) => {
    const query = JSON.parse(String(init?.body)) as PathQuery;
    if (query.include?.includes("attribute_keys")) {
      return Response.json({ items: [], total: 0, omitted_automatic_count: 0, next_cursor: null, groups: {}, attribute_keys: attributeKeys } satisfies PathQueryResult);
    }
    return Response.json({ items, total: items.length, omitted_automatic_count: 0, next_cursor: null, groups: {} } satisfies PathQueryResult);
  }));
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const step: FilterStep = { kind: "attribute", key: attributeKey };
  render(
    <QueryClientProvider client={queryClient}>
      <FilterPicker
        anchorEl={anchor}
        filters={{ storageIDs: [archive.id], pathPrefix: "" }}
        onClose={vi.fn()}
        onClosed={vi.fn()}
        onNavigate={onNavigate}
        onStepChange={vi.fn()}
        search={{ q }}
        step={step}
      />
    </QueryClientProvider>,
  );
  return { anchor, onNavigate };
}

it("samples individual members of string-array attributes and counts each path once per member", async () => {
  const user = userEvent.setup();
  const { anchor, onNavigate } = renderAttributePicker({
    attributeKey: "data.format",
    attributeKeys: [{ key: "data.format", path_count: 3, number_count: 0, string_count: 1, array_count: 2, min: null, max: null }],
    items: [
      { ...registered(archive, "a/", { attributes: { "data.format": ["bam", "fastq", "bam"] } }), match: null },
      { ...registered(archive, "b/", { attributes: { "data.format": ["bam", "cram"] } }), match: null },
      { ...registered(archive, "c/", { attributes: { "data.format": "fastq" } }), match: null },
    ],
  });

  const picker = await screen.findByRole("dialog", { name: "Filter registered paths" });
  const bam = await within(picker).findByRole("option", { name: "Filter to data.format: bam, 2 registered paths" });
  expect(within(picker).getByRole("option", { name: "Filter to data.format: fastq, 2 registered paths" })).toBeTruthy();
  expect(within(picker).getByRole("option", { name: "Filter to data.format: cram, 1 registered path" })).toBeTruthy();
  expect(within(picker).queryByRole("option", { name: /bam,fastq/ })).toBeNull();

  await user.click(bam);
  expect(onNavigate).toHaveBeenCalledWith({ q: "@data.format:bam" });
  anchor.remove();
});

it("offers text sampling when an attribute holds only string arrays, and keeps numeric range bounds open for mixed keys", async () => {
  const { anchor } = renderAttributePicker({
    attributeKey: "data.tag",
    attributeKeys: [{ key: "data.tag", path_count: 2, number_count: 1, string_count: 0, array_count: 1, min: 1, max: 1 }],
    items: [
      { ...registered(archive, "a/", { attributes: { "data.tag": ["alpha", "beta"] } }), match: null },
      { ...registered(archive, "b/", { attributes: { "data.tag": 1 } }), match: null },
    ],
  });

  const picker = await screen.findByRole("dialog", { name: "Filter registered paths" });
  expect(await within(picker).findByRole("option", { name: "Filter to data.tag: alpha, 1 registered path" })).toBeTruthy();
  expect(within(picker).getByRole("option", { name: "Filter to data.tag: beta, 1 registered path" })).toBeTruthy();
  expect(within(picker).getByLabelText("At least")).toBeTruthy();
  anchor.remove();
});

it("takes a size of 8 PiB and more, and says when one is too large", async () => {
  const onNavigate = vi.fn();
  const anchor = document.createElement("button");
  document.body.append(anchor);
  vi.stubGlobal("fetch", vi.fn(() => new Promise(() => undefined)));
  const user = userEvent.setup();
  render(<QueryClientProvider client={new QueryClient()}>
    <FilterPicker anchorEl={anchor} filters={{ storageIDs: [archive.id], pathPrefix: "" }} onClose={vi.fn()} onClosed={vi.fn()} onNavigate={onNavigate} onStepChange={vi.fn()} search={{ q: 'size:>="1 GiB" size:<9PiB' }} step={{ kind: "size" }} />
  </QueryClientProvider>);
  const picker = await screen.findByRole("dialog", { name: "Filter registered paths" });
  const [least, under] = [within(picker).getByLabelText<HTMLInputElement>("At least"), within(picker).getByLabelText<HTMLInputElement>("Under")];
  expect([least.value, under.value]).toEqual(["1GiB", "9PiB"]);
  await user.clear(least);
  await user.type(least, "8 PiB{Enter}");
  expect(onNavigate).toHaveBeenCalledWith({ q: "size:>=8PiB size:<9PiB" });
  await user.clear(under);
  await user.type(under, "8EiB{Enter}");
  expect(within(picker).getByText("Too large: a size is under 8 EiB")).toBeTruthy();
  anchor.remove();
});
