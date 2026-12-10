import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { TooltipProvider } from "../components/ui/tooltip";
import { archive, archiveRoot, page, work } from "../test/v1";
import { archiveInUse } from "../test/v1-inventories";
import { fakeRecordAPI, registered } from "../test/v1-record";
import { ColorSchemeProvider } from "./ColorSchemeProvider";
import { createAppRouter } from "./router";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

/** WRITE is the name of any control that writes, reads storage live, or leads to a page that does. */
const WRITE = /\b(refresh|edit|add|register|pin|unpin|list .* live|import|list again|start|stop|cancel|resume|delete|feature|settings)\b/i;

/** open shows `address` in the whole app, over the record's story, as a server that writes or a read-only one tells it. */
function open(address: string, readOnly: boolean) {
  window.history.replaceState(null, "", address);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const api = fakeRecordAPI(undefined, {
    readOnly,
    answers: {
      [`/api/v1/storage/${archive.id}`]: archive,
      [`/api/v1/storage/${archive.id}/path`]: archiveRoot,
      [`/api/v1/storage/${work.id}`]: work,
      [`/api/v1/storage/${work.id}/path`]: registered(work, "", { description: "Scratch", tags: { site: "lab-2" } }),
      // Nothing is listing; archive's newest inventory is the one in use.
      "/api/v1/inventories": (url: URL) => page(!url.searchParams.has("status") && url.searchParams.get("storage") === archive.id ? [archiveInUse] : []),
      [`/api/v1/inventories/${archiveInUse.id}`]: archiveInUse,
    },
  });
  const router = createAppRouter(createMemoryHistory({ initialEntries: [address] }));
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);
  return api;
}

/** writeControls are the page's buttons and links whose names say they write. */
function writeControls() {
  return [...screen.queryAllByRole("button"), ...screen.queryAllByRole("link")]
    .map((control) => control.getAttribute("aria-label") ?? control.textContent ?? "")
    .filter((name) => WRITE.test(name));
}

const pages: [string, string, () => Promise<unknown>][] = [
  ["the whole record and the sidebar", "/", () => screen.findByRole("link", { name: "work:atlas" })],
  ["a Bucket's root", "/s/archive/", () => screen.findByRole("complementary", { name: "Registered: archive" })],
  ["a Filesystem's root", "/s/work/", () => screen.findByText("Scratch")],
  ["a machine", "/s/devbox/", () => screen.findByText("The lab's shared dev box")],
  ["a storage's inventories", "/inventories/archive", () => screen.findByText(archiveInUse.id)],
];

it.each(pages)("offers nothing that writes on %s of a read-only server, and sends only reads", async (_, address, shown) => {
  const { fetcher } = open(address, true);
  await shown();
  await waitFor(() => expect(fetcher.mock.calls.some(([input]) => String(input).startsWith("/api/v1/record"))).toBe(true));

  expect(writeControls()).toEqual([]);
  // Nor does it show where the server keeps an inventory's files, with the inventory's details open.
  if (address === "/s/archive/") {
    await userEvent.click(screen.getByRole("button", { expanded: false, name: /^inventory of/ }));
    const details = await screen.findByRole("region", { name: "Inventory in use" });
    await waitFor(() => expect(details.textContent).toContain("Managed: Varve's own files"));
  }
  expect(document.body.textContent).not.toContain(archiveInUse.location);
  const sent = fetcher.mock.calls.map(([input, init]) => `${init?.method ?? "GET"} ${String(input).split("?", 1)[0]}`);
  expect(sent.filter((request) => !request.startsWith("GET ") && request !== "POST /api/v1/paths/query")).toEqual([]);
  // Nor the reads it refuses: the cloud accounts (archive belongs to one) and a machine's Overview.
  expect(sent.filter((request) => request.includes("/cloud-accounts") || /\/machines\/[^/]+\/usage$/.test(request))).toEqual([]);
});

it.each(pages)("offers its writes on %s of a server that writes", async (_, address, shown) => {
  open(address, false);
  await shown();

  await waitFor(() => expect(writeControls()).toContain("Settings"));
  expect(writeControls().length).toBeGreaterThan(address === "/" ? 1 : 2);
});
