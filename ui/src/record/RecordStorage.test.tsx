import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Storage } from "../api/v1/storage";
import { analytics, archive, archiveRoot, devbox, Failure, fakeAPI, page, record, storyAnswers, work } from "../test/v1";
import { RecordStorage } from "./RecordStorage";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function renderSection(answers: Record<string, unknown>, onNote?: (note: string | undefined) => void) {
  const api = fakeAPI(answers);
  const root = createRootRoute({ component: () => <RecordStorage onNote={onNote} /> });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider router={router} /></QueryClientProvider>);
  return api;
}

/** bucket is an S3 Bucket `slug`, its root measured at `bytes` unless `bytes` is a failure. */
function bucket(index: number, slug: string, bytes: number | Failure): [Storage, Record<string, unknown>] {
  const id = `bk_d6jc2u0fctc5g3p2m7${String(index).padStart(2, "0")}`;
  const root = bytes instanceof Failure ? bytes : { ...archiveRoot, storage_id: id, observation: { ...archiveRoot.observation, subtree: { ...archiveRoot.observation.subtree, size_bytes: bytes } } };
  return [{ ...archive, id, slug }, { [`/api/v1/storage/${id}/path`]: root }];
}

function withBuckets(buckets: [Storage, Record<string, unknown>][]) {
  return { ...storyAnswers(), "/api/v1/storage": page<Storage>([work, ...buckets.map(([item]) => item)]), ...Object.assign({}, ...buckets.map(([, answers]) => answers)) };
}

function rootReads(api: ReturnType<typeof fakeAPI>) {
  return api.fetcher.mock.calls.map((call) => String(call[0])).filter((url) => url.endsWith("/path?path="));
}

it("lists each machine and its filesystems, this one first and marked, then each Bucket and its size, and no sums", async () => {
  const api = renderSection(withBuckets([bucket(1, "builds", 4 * 1024 ** 3), bucket(2, "archive", 1024 ** 3)]));

  const section = await screen.findByRole("region", { name: "Storage" });
  const items = await within(section).findAllByRole("listitem");
  await waitFor(() => expect(items.map((item) => item.textContent)).toEqual(["devbox1 filesystem", "labboxno filesystems", "archive1.0 GiB", "builds4.0 GiB"]));
  expect(within(items[0]).getByRole("link", { name: "Open machine devbox (the record’s own machine)" }).getAttribute("href")).toBe("/s/devbox");
  expect(within(items[0]).getByRole("img", { name: "the record’s own machine" })).toBeTruthy();
  expect(within(items[1]).queryByRole("img", { name: "the record’s own machine" })).toBeNull();
  expect(within(items[2]).getByRole("link", { name: "Open bucket archive" }).getAttribute("href")).toBe("/s/archive");
  // The bar is against the largest Bucket, never a total.
  expect(within(items[2]).getByTitle("1,073,741,824 bytes").textContent).toBe("1.0 GiB");
  expect((items[2].querySelector(".overview-fill") as HTMLElement).style.width).toBe("25%");
  expect((items[3].querySelector(".overview-fill") as HTMLElement).style.width).toBe("100%");
  expect(section.textContent).not.toContain("5.0 GiB");
  expect(rootReads(api)).toHaveLength(2);
  expect(api.unexpected).toEqual([]);
});

it("lists a Filesystem of no machine after the Buckets, with its size", async () => {
  const [builds, answers] = bucket(1, "builds", 4 * 1024 ** 3);
  const root = { ...archiveRoot, storage_id: analytics.id, observation: { ...archiveRoot.observation, subtree: { ...archiveRoot.observation.subtree, size_bytes: 1024 ** 3 } } };
  renderSection({ ...withBuckets([]), ...answers, "/api/v1/storage": page<Storage>([analytics, builds, work]), [`/api/v1/storage/${analytics.id}/path`]: root });

  const section = await screen.findByRole("region", { name: "Storage" });
  const items = await within(section).findAllByRole("listitem");
  await waitFor(() => expect(items.map((item) => item.textContent)).toEqual(["devbox1 filesystem", "labboxno filesystems", "builds4.0 GiB", "analytics1.0 GiB"]));
  expect(within(items[3]).getByRole("link", { name: "Open filesystem analytics" }).getAttribute("href")).toBe("/s/analytics");
  expect((items[3].querySelector(".overview-fill") as HTMLElement).style.width).toBe("25%");
});

it("says once what the sizes shown leave out, and tells the page", async () => {
  const [builds, buildsRead] = bucket(1, "builds", 4 * 1024 ** 3);
  const [logs, logsRead] = bucket(2, "logs", 1024 ** 3);
  for (const [read, unsized] of [[buildsRead, 1248], [logsRead, 5]] as const) for (const root of Object.values(read) as Array<typeof archiveRoot>) root.observation.subtree.unsized_files = unsized;
  const onNote = vi.fn();
  renderSection(withBuckets([[builds, buildsRead], [logs, logsRead]]), onNote);

  expect(await screen.findByText("Sizes exclude 1,253 files with no recorded length.")).toBeTruthy();
  expect(onNote).toHaveBeenLastCalledWith("Sizes exclude 1,253 files with no recorded length.");
});

it("says a Bucket's root was never refreshed, or was missing", async () => {
  const fresh = { ...archiveRoot, observation: null };
  const absent = { ...archiveRoot, observation: { ...archiveRoot.observation, kind: "absent", subtree: null } };
  const [one] = bucket(1, "fresh", 0);
  const [two] = bucket(2, "gone", 0);
  renderSection({ ...withBuckets([]), "/api/v1/storage": page([one, two]), [`/api/v1/storage/${one.id}/path`]: fresh, [`/api/v1/storage/${two.id}/path`]: absent });

  expect(await screen.findByText("not refreshed yet")).toBeTruthy();
  expect(await screen.findByText("missing when last refreshed")).toBeTruthy();
});

it("shows a Bucket's exact bytes as a tooltip only while the count is exact in JavaScript", async () => {
  // The wire's 2^53 + 1 parses to 2^53, so its digits would be wrong; the rounded size stays.
  const huge: number = JSON.parse("9007199254740993");
  renderSection(withBuckets([bucket(1, "archive", 1024 ** 3), bucket(2, "builds", huge)]));

  const section = await screen.findByRole("region", { name: "Storage" });
  const items = await within(section).findAllByRole("listitem");
  await waitFor(() => expect(items.map((item) => item.textContent)).toEqual(["devbox1 filesystem", "labboxno filesystems", "archive1.0 GiB", "builds8.0 PiB"]));
  expect(within(items[2]).getByTitle("1,073,741,824 bytes").textContent).toBe("1.0 GiB");
  expect(items[3].querySelector(".record-storage-fact [title]")).toBeNull();
});

it("folds more than six rows into one summary line, reading no Bucket until shown and each once a visit", async () => {
  const buckets = Array.from({ length: 5 }, (_, index) => bucket(index + 1, `bucket-${index + 1}`, (index + 1) * 1024));
  for (const root of Object.values(buckets[0][1]) as Array<typeof archiveRoot>) root.observation.subtree.unsized_files = 3;
  const onNote = vi.fn();
  const api = renderSection(withBuckets(buckets), onNote);

  const section = await screen.findByRole("region", { name: "Storage" });
  expect(await within(section).findByText("2 machines · 5 buckets")).toBeTruthy();
  expect(within(section).queryByRole("list")).toBeNull();
  expect(rootReads(api)).toEqual([]);

  fireEvent.click(within(section).getByRole("button", { name: "Show" }));
  expect(await within(section).findAllByRole("listitem")).toHaveLength(7);
  await waitFor(() => expect(rootReads(api)).toHaveLength(5));
  await waitFor(() => expect(onNote).toHaveBeenLastCalledWith("Sizes exclude 3 files with no recorded length."));

  // Folded again it shows no size, so what they leave out is the list's below to say.
  fireEvent.click(within(section).getByRole("button", { name: "Hide" }));
  expect(onNote).toHaveBeenLastCalledWith(undefined);
  fireEvent.click(within(section).getByRole("button", { name: "Show" }));
  await waitFor(() => expect(section.querySelectorAll(".overview-fill")).toHaveLength(5));
  expect(rootReads(api)).toHaveLength(5);
});

it("never reads a Bucket again in the visit after its read failed, when its row leaves the screen and returns", async () => {
  const observed = new Map<Element, IntersectionObserverCallback>();
  class FakeObserver {
    constructor(private readonly callback: IntersectionObserverCallback) {}
    observe(element: Element) { observed.set(element, this.callback); }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("IntersectionObserver", FakeObserver);
  const enterAll = () => act(() => {
    for (const [element, callback] of observed) callback([{ isIntersecting: true, target: element } as IntersectionObserverEntry], {} as IntersectionObserver);
  });
  const buckets = Array.from({ length: 5 }, (_, index) => bucket(index + 1, `bucket-${index + 1}`, index === 0 ? new Failure(501, "NOT_IMPLEMENTED") : 1024));
  const api = renderSection(withBuckets(buckets));

  const section = await screen.findByRole("region", { name: "Storage" });
  fireEvent.click(await within(section).findByRole("button", { name: "Show" }));
  await within(section).findAllByRole("listitem");
  enterAll();
  await waitFor(() => expect(section.querySelectorAll('[title="The size could not be read"]')).toHaveLength(1));
  expect(rootReads(api)).toHaveLength(5);

  fireEvent.click(within(section).getByRole("button", { name: "Hide" }));
  observed.clear();
  fireEvent.click(within(section).getByRole("button", { name: "Show" }));
  await within(section).findAllByRole("listitem");
  enterAll();
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
  expect(rootReads(api)).toHaveLength(5);
});

it("folds on a phone, so the list's controls stay in reach", async () => {
  vi.spyOn(window, "matchMedia").mockImplementation((query) => ({
    matches: query === "(max-width: 599px)", media: query, onchange: null,
    addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
  }));
  const api = renderSection(storyAnswers());

  const section = await screen.findByRole("region", { name: "Storage" });
  expect(await within(section).findByText("2 machines · 1 bucket")).toBeTruthy();
  expect(within(section).getByRole("button", { name: "Show" }).getAttribute("aria-expanded")).toBe("false");
  expect(rootReads(api)).toEqual([]);
});

it("is absent without a machine or a Bucket", async () => {
  const api = renderSection({ ...storyAnswers(), "/api/v1/storage": page([]), "/api/v1/machines": page([]), "/api/v1/record": { ...record, own_machine: null } });

  await waitFor(() => expect(api.fetcher).toHaveBeenCalledTimes(3));
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
  expect(screen.queryByRole("region", { name: "Storage" })).toBeNull();
});

it("shows a machine with no filesystems", async () => {
  renderSection({ ...storyAnswers(), "/api/v1/storage": page([]), "/api/v1/machines": page([{ ...devbox, filesystem_count: 0 }]) });

  const section = await screen.findByRole("region", { name: "Storage" });
  expect((await within(section).findByRole("listitem")).textContent).toBe("devboxno filesystems");
});

it.each([
  ["the storage list is not built", "/api/v1/storage", new Failure(501, "NOT_IMPLEMENTED")],
  ["the machine list is forbidden", "/api/v1/machines", new Failure(403, "FORBIDDEN")],
])("says why when %s, and keeps what it could read", async (_, path, failure) => {
  renderSection({ ...storyAnswers(), [path]: failure });

  const section = await screen.findByRole("region", { name: "Storage" });
  expect(await within(section).findByTitle(failure.code)).toBeTruthy();
  expect(within(section).getAllByRole("listitem").length).toBeGreaterThan(0);
});
