import { QueryClient } from "@tanstack/react-query";
import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Inventory } from "../api/v1/inventories";
import { APIFailure, type ErrorBody } from "../api/v1/request";
import { followListing, FailureLine, refusalSentence, type RunState } from "./ListingRun";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("FailureLine", () => {
  it("keeps the spaces of the server's message, which may hold a command to copy", () => {
    const message = "the marker names work. If this is that disk, move it: varve storage edit work --path '/mnt/a  b'";
    const { container } = render(<FailureLine added={false} state={{ step: "failed", at: "add", message }} />);
    const line = container.querySelector("p");
    expect(line?.textContent).toBe(`Not added: ${message}`);
    expect(line?.classList.contains("whitespace-pre-wrap")).toBe(true);
  });
});

describe("refusalSentence", () => {
  it("gives the fallback sentence for a code it has none for, even one named like an object's own property", () => {
    const error = new APIFailure({ code: "constructor", message: "", details: {}, request_id: null } as unknown as ErrorBody, 409);
    expect(refusalSentence(error)).toBe("The server refused it. (constructor)");
  });
});

describe("followListing", () => {
  /** failedWith follows one listing that the server reads back as `inventory`, and gives where the run stopped. */
  async function failedWith(inventory: Partial<Inventory>) {
    const client = new QueryClient();
    vi.spyOn(client, "fetchQuery").mockResolvedValue({ id: "inv_1", storage_id: "fs_1", progress: null, error: null, use_error: null, in_use: false, ...inventory });
    const states: RunState[] = [];
    await followListing(client, { id: "fs_1", inventoryID: "inv_1", since: 0 }, { alive: () => true, canFollow: true, canMeasure: true, setState: (state) => states.push(state) });
    return states.at(-1);
  }

  const provider = (code: string, reason?: string) => ({ code, message: "provider said: AccessDenied for arn:aws:iam::123", details: reason ? { reason } : {}, request_id: null });

  it("says why a listing failed in the inventory model's sentence, never the server's message", async () => {
    expect(await failedWith({ status: "failed", error: provider("LISTING_FAILED", "access_denied") as Inventory["error"] })).toEqual({ step: "failed", at: "listing", message: "The provider refused access or no credentials were found on the server.", id: "fs_1" });
    expect(await failedWith({ status: "failed", error: provider("LISTING_FAILED") as Inventory["error"] })).toEqual({ step: "failed", at: "listing", message: "The listing failed. (LISTING_FAILED)", id: "fs_1" });
  });

  it("says a fixed sentence, never the server's message, when reading the inventory or the root is refused", async () => {
    const refused = { error: provider("UNAVAILABLE") };
    const client = new QueryClient();
    vi.spyOn(client, "fetchQuery").mockRejectedValue(new APIFailure(refused.error as ErrorBody, 502));
    const states: RunState[] = [];
    await followListing(client, { id: "fs_1", inventoryID: "inv_1", since: 0 }, { alive: () => true, canFollow: true, canMeasure: true, setState: (state) => states.push(state) });
    const follow = states.at(-1);
    expect(follow).toEqual({ step: "failed", at: "follow", message: "Varve could not read its inventory; the listing may still be running.", id: "fs_1" });

    vi.stubGlobal("fetch", vi.fn(async () => Response.json(refused, { status: 500 })));
    const read = await failedWith({ status: "completed", in_use: true });
    expect(read).toEqual({ step: "failed", at: "read", message: "Varve could not read the root's observation.", id: "fs_1" });

    // The line as a page shows it, without the links to the Filesystem, which need a router.
    const lines = [follow, read].map((state) => render(<FailureLine added={false} state={{ ...state as Extract<RunState, { step: "failed" }>, id: undefined }} />).container.querySelector("p")?.textContent);
    expect(lines).toEqual([
      "following its listing failed: Varve could not read its inventory; the listing may still be running.",
      "reading its recorded total failed: Varve could not read the root's observation.",
    ]);
  });

  it("says why a listing was not put in use in the inventory model's sentence, never the server's message", async () => {
    expect(await failedWith({ status: "completed", use_error: provider("INVENTORY_NOT_USABLE", "volume_changed") as Inventory["use_error"] })).toEqual({ step: "failed", at: "measure", message: "Varve could not put this inventory in use. The root cannot be reached, or is on another disk than its listing records.", id: "fs_1" });
    expect(await failedWith({ status: "completed", use_error: provider("INVENTORY_NOT_USABLE") as Inventory["use_error"] })).toEqual({ step: "failed", at: "measure", message: "Varve could not put this inventory in use. (INVENTORY_NOT_USABLE)", id: "fs_1" });
  });
});
