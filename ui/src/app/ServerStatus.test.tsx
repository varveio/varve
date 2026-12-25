import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { recordQuery } from "../api/v1/machines";
import { get, post, route } from "../api/v1/request";
import { TooltipProvider } from "../components/ui/tooltip";
import { record } from "../test/v1";
import { ReadOnlyBadge, ServerStatus } from "./ServerStatus";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("reports the latest API contact after a refused mutation and subsequent answers", async () => {
  const fetcher = vi.fn()
    .mockResolvedValueOnce(Response.json(record))
    .mockRejectedValueOnce(new TypeError("Failed to fetch"))
    .mockResolvedValueOnce(Response.json(record))
    .mockRejectedValueOnce(new TypeError("Failed to fetch"))
    .mockResolvedValueOnce(new Response(null, { status: 503 }));
  vi.stubGlobal("fetch", fetcher);
  render(<QueryClientProvider client={new QueryClient()}><TooltipProvider><ServerStatus /></TooltipProvider></QueryClientProvider>);

  const connected = `Connected to ${window.location.origin}`;
  const lost = `Connection to ${window.location.origin} lost`;
  await act(async () => {
    await expect(get(route`/record`)).resolves.toEqual(record);
  });
  expect(screen.getByRole("status", { name: connected })).toBeTruthy();

  await act(async () => {
    await expect(post(route`/storage/${"archive"}/paths`, { path: "a/" })).rejects.toMatchObject({ code: "UNAVAILABLE", status: null });
  });
  expect(screen.getByRole("status", { name: lost })).toBeTruthy();

  await act(async () => {
    await expect(get(route`/record`)).resolves.toEqual(record);
  });
  expect(screen.getByRole("status", { name: connected })).toBeTruthy();

  await act(async () => {
    await expect(post(route`/storage/${"archive"}/paths`, { path: "a/" })).rejects.toMatchObject({ code: "UNAVAILABLE", status: null });
  });
  expect(screen.getByRole("status", { name: lost })).toBeTruthy();

  await act(async () => {
    await expect(post(route`/storage/${"archive"}/paths`, { path: "a/" })).rejects.toMatchObject({ code: "UNAVAILABLE", status: 503 });
  });
  expect(screen.getByRole("status", { name: connected })).toBeTruthy();
});

it("names the server's version and the API's once the record read names the server's build, and sends no read of its own", async () => {
  const server = { name: "varve", version: "0.1.0", commit: null, built_at: null, api_version: "1.0.0-rc.1", features: [], read_only: false, default_bucket_reader: "server" as const, drop_offs: [] };
  const fetcher = vi.fn().mockResolvedValue(Response.json(record));
  vi.stubGlobal("fetch", fetcher);
  const client = new QueryClient();
  render(<QueryClientProvider client={client}><TooltipProvider><ServerStatus /></TooltipProvider></QueryClientProvider>);

  await act(async () => {
    await expect(get(route`/record`)).resolves.toEqual(record);
  });
  expect(screen.getByRole("status", { name: `Connected to ${window.location.origin}` })).toBeTruthy();
  expect(fetcher).toHaveBeenCalledTimes(1);

  act(() => client.setQueryData(recordQuery.queryKey, { ...record, server }));
  expect(await screen.findByRole("status", { name: `Connected to ${window.location.origin} (varve 0.1.0, API 1.0.0-rc.1)` })).toBeTruthy();
  expect(fetcher).toHaveBeenCalledTimes(1);

  // A build that names only its version is named by that alone.
  act(() => client.setQueryData(recordQuery.queryKey, { ...record, server: { features: [], read_only: false, default_bucket_reader: "server", drop_offs: [], version: "1.4.2" } }));
  expect(await screen.findByRole("status", { name: `Connected to ${window.location.origin} (1.4.2)` })).toBeTruthy();
});

it("marks a read-only server with one badge, or in the icon rail a lock of the same name, which says what that means", async () => {
  const fetcher = vi.fn().mockResolvedValue(Response.json(record));
  vi.stubGlobal("fetch", fetcher);
  const client = new QueryClient();
  const note = "This Varve server is read-only. Nothing here can be changed, and it does not read the storage.";
  const { rerender } = render(<QueryClientProvider client={client}><TooltipProvider><ReadOnlyBadge /></TooltipProvider></QueryClientProvider>);
  act(() => client.setQueryData(recordQuery.queryKey, record));
  expect(screen.queryByText("Read-only")).toBeNull();

  act(() => client.setQueryData(recordQuery.queryKey, { ...record, server: { features: [], read_only: true, default_bucket_reader: "server", drop_offs: [] } }));
  const badge = await screen.findByText("Read-only");
  act(() => badge.focus());
  expect((await screen.findByRole("tooltip")).textContent).toBe(note);
  expect(badge.getAttribute("aria-describedby")).toBe(screen.getByRole("tooltip").id);

  rerender(<QueryClientProvider client={client}><TooltipProvider><ReadOnlyBadge icon /></TooltipProvider></QueryClientProvider>);
  const lock = screen.getByRole("img", { name: "Read-only" });
  act(() => lock.focus());
  expect((await screen.findByRole("tooltip")).textContent).toBe(note);
  expect(fetcher).not.toHaveBeenCalled();
});
