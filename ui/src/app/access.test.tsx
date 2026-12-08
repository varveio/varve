import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { machineKeys } from "../api/v1/machines";
import { Failure, fakeAPI, readOnlyRecord, record } from "../test/v1";
import { useCanWrite, useServerAccess } from "./access";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

/** renderAccess reads the server's access, the record's read answered by `answer` each time it is asked. */
function renderAccess(answer: () => unknown) {
  fakeAPI({ "/api/v1/record": () => answer() });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return { client, ...renderHook(() => [useServerAccess(), useCanWrite()] as const, { wrapper }) };
}

it("offers nothing that writes while the record's read is pending, after it failed and on a read-only server", async () => {
  const failed = renderAccess(() => new Failure(503, "UNAVAILABLE"));
  expect(failed.result.current).toEqual(["pending", false]);
  await waitFor(() => expect(failed.result.current).toEqual(["failed", false]));
  cleanup();

  const readOnly = renderAccess(() => readOnlyRecord);
  expect(readOnly.result.current).toEqual(["pending", false]);
  await waitFor(() => expect(readOnly.result.current).toEqual(["read-only", false]));
});

it("offers writes once the server says it writes, and keeps saying so when a later read fails", async () => {
  let answer: () => unknown = () => record;
  const { client, result } = renderAccess(() => answer());
  await waitFor(() => expect(result.current).toEqual(["writes", true]));

  answer = () => new Failure(503, "UNAVAILABLE");
  await act(() => client.refetchQueries({ queryKey: machineKeys.record }));
  expect(client.getQueryState(machineKeys.record)?.status).toBe("error");
  expect(result.current).toEqual(["writes", true]);
});
