import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { FeaturedKeys } from "./keyOrder";
import { recordKeys } from "./reads";
import { attributeKeysQuery, prefetchKeys, useKeys } from "./useKeys";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function wrapper(queryClient: QueryClient) {
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

it("reads the tag keys under the shared key and leaves out display settings", async () => {
  const queryClient = new QueryClient();
  queryClient.setQueryData(recordKeys.tagKeys, [{ key: "project", path_count: 3, value_count: 2 }, { key: "ui.view.big", path_count: 1, value_count: 1 }]);
  queryClient.setQueryData(attributeKeysQuery({}).queryKey, []);

  const { result } = renderHook(() => useKeys({}), { wrapper: wrapper(queryClient) });

  expect(result.current.status).toBe("success");
  expect(result.current.tags).toEqual([{ kind: "tag", key: "project", pathCount: 3 }]);
  expect(result.current.attributes).toEqual([]);
});

it("lists the page's featured keys first, then the rest by paths", () => {
  const queryClient = new QueryClient();
  queryClient.setQueryData(recordKeys.tagKeys, [{ key: "project", path_count: 3, value_count: 2 }, { key: "area", path_count: 1, value_count: 1 }, { key: "tool", path_count: 2, value_count: 1 }]);
  queryClient.setQueryData(attributeKeysQuery({}).queryKey, []);
  const Wrapper = wrapper(queryClient);

  const { result } = renderHook(() => useKeys({}), { wrapper: ({ children }) => <Wrapper><FeaturedKeys value={["area"]}>{children}</FeaturedKeys></Wrapper> });

  expect(result.current.tags.map((entry) => entry.key)).toEqual(["area", "project", "tool"]);
});

it("prefetches what a picker then reads without asking again, attribute keys of the scope alone", async () => {
  const fetcher = vi.fn(async (input: string | URL | Request, _init?: RequestInit) => Response.json(String(input).includes("/paths/query")
    ? { items: [], total: 0, next_cursor: null, groups: {}, attribute_keys: [
      { key: "task.realtime-s", path_count: 4, number_count: 4, string_count: 0, array_count: 0, min: 1, max: 9 },
      { key: "data.formats", path_count: 3, number_count: 0, string_count: 1, array_count: 2, min: null, max: null },
      { key: "ui.header-attributes", path_count: 1, number_count: 0, string_count: 1, array_count: 0, min: null, max: null },
    ] }
    : { items: [{ key: "sample", path_count: 1, value_count: 1 }], next_cursor: null }));
  vi.stubGlobal("fetch", fetcher);
  const queryClient = new QueryClient();
  const filters = { storageIDs: ["bk_1"], pathPrefix: "runs/", tags: { project: ["atlas"] } };

  await prefetchKeys(queryClient, filters);
  const { result } = renderHook(() => useKeys({ ...filters }), { wrapper: wrapper(queryClient) });

  await waitFor(() => expect(result.current.status).toBe("success"));
  expect(result.current.tags.map((entry) => entry.key)).toEqual(["sample"]);
  expect(result.current.attributes).toEqual([
    { kind: "attribute", key: "task.realtime-s", pathCount: 4, numbers: 4, strings: 0, arrays: 0, min: 1, max: 9 },
    { kind: "attribute", key: "data.formats", pathCount: 3, numbers: 0, strings: 1, arrays: 2, min: null, max: null },
  ]);
  expect(fetcher).toHaveBeenCalledTimes(2);
  expect(JSON.parse(String(fetcher.mock.calls.find(([input]) => String(input).includes("/paths/query"))![1]!.body))).toEqual({ filter: { storage_ids: ["bk_1"], under_path: "runs/", strictly_under: true }, include: ["attribute_keys"] });
});
