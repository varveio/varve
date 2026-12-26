import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { Path } from "../api/v1/paths";
import type { PathRow } from "../explorer/legacyRows";
import { resourceHref } from "../navigation";
import { answerRecord } from "../test/v1";
import { PathInspector } from "./PathInspector";
import { utcTime } from "./RelativeTime";
import { pathRecordQuery } from "../explorer/legacyRows";

const storageID = "fs_00000000000000000000";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function row(path: string, overrides: Partial<PathRow> = {}): PathRow {
  return {
    storage_id: storageID,
    path,
    registered: true,
    registered_at: "2026-08-24T07:00:00Z",
    description: `About ${path}`,
    attributes: { owner: "platform" },
    tags: { stage: { value: "raw", inherited_from: null } },
    kind: "directory",
    exact: null,
    coverage: "full",
    stats: { count: 3, bytes: 2048, modified_at: null },
    observed_at: "2026-08-25T10:00:00Z", current_through: "2026-08-25T10:00:00Z",
    exclusions: null,
    ...overrides,
  } as PathRow;
}

/** renderList opens the inspector from a row the way a list would, stepping through two paths. */
function renderList({ readable = true, rowOverrides }: { readable?: boolean; rowOverrides?: Partial<PathRow> } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const paths = ["runs/a", "runs/b"];
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  answerRecord(queryClient);
  if (readable) for (const path of paths) queryClient.setQueryData(pathRecordQuery(storageID, path).queryKey, row(path));

  function List() {
    const [selected, setSelected] = useState<number | null>(null);
    const [keyboard, setKeyboard] = useState(false);
    const rowRef = useRef<HTMLButtonElement>(null);
    const index = selected ?? 0;

    return <>
      <button ref={rowRef} onClick={(event) => { setSelected(0); setKeyboard(event.detail === 0); }}>Open runs/a</button>
      <PathInspector
        finalFocus={rowRef}
        keyboard={keyboard}
        locationHref={`/s/work/${paths[index]}`}
        onNext={index < paths.length - 1 ? () => setSelected(index + 1) : null}
        onOpenChange={(open) => { if (!open) setSelected(null); }}
        onPrevious={index > 0 ? () => setSelected(index - 1) : null}
        open={selected !== null}
        path={paths[index]}
        row={row(paths[index], { description: "From the row", ...rowOverrides })}
        storage={{ id: storageID, kind: "filesystem", name: "work", href: (path, search) => resourceHref("filesystem", "work", path, search) }}
      />
    </>;
  }

  const root = createRootRoute({ component: List });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  return render(<QueryClientProvider client={queryClient}><RouterProvider router={router} /></QueryClientProvider>);
}

it("shows a row's facts and metadata, steps between rows, and returns focus to the row on close", async () => {
  const user = userEvent.setup();
  renderList();

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  expect(sheet.contains(document.activeElement)).toBe(true);
  expect(within(sheet).getByRole("heading", { name: "runs/a" }).textContent).toBe("a");
  expect(sheet.querySelector(".inspector-trail .font-mono")?.textContent).toBe("runs/a");
  // Open leads the card's controls, before stepping and closing.
  const open = within(sheet).getByRole("link", { name: "Open" });
  expect(open.getAttribute("href")).toBe("/s/work/runs/a");
  expect(open.getAttribute("title")).toBe("Open runs/a");
  expect([...sheet.querySelectorAll(".inspector-controls > *")].map((control) => control.getAttribute("aria-label") ?? control.textContent)).toEqual(["Open", "Previous path", "Next path", "Close details"]);
  expect(within(sheet).getAllByRole("link", { name: /^Open/ })).toEqual([open]);

  const facts = within(sheet).getByLabelText("Facts");
  expect([...facts.querySelectorAll("dt")].map((term) => term.textContent)).toEqual(["On disk", "Apparent size", "Refreshed", "Registered"]);
  expect(within(facts).getByText("Apparent size").nextElementSibling?.textContent).toBe("2.0 KiB in 3 files");
  expect(within(facts).getByText(utcTime("2026-08-24T07:00:00Z")!).getAttribute("datetime")).toBe("2026-08-24T07:00:00Z");
  // Where it is stored and what the refresh found are its Refresh details, the kind in plain words with the contract's in its title.
  const refresh = within(sheet).getByText("Refresh details").closest("details")!;
  expect(refresh.open).toBe(false);
  expect([...refresh.querySelectorAll("dt")].slice(0, 3).map((term) => term.textContent)).toEqual(["Storage", "Found as", "Coverage"]);
  expect(within(refresh).getByText("folder").getAttribute("title")).toBe("directory");
  // A key keeps one line and names itself whole in its title, with a button that copies it.
  expect(within(sheet).getByText("owner", { selector: ".record-key" }).closest("dt")?.getAttribute("title")).toBe("owner");
  expect(within(sheet).getByRole("button", { name: "Copy key owner" })).toBeTruthy();
  // The path's own read wins over the row it was opened from.
  expect(within(sheet).getByText("About runs/a")).toBeTruthy();
  // A tag's value reads as a link to the paths with the same value, and says so; editing is behind one Edit per section.
  expect(within(sheet).getByRole("link", { name: "Show paths in work tagged stage:raw" }).getAttribute("href")).toBe("/s/work?view=paths&q=stage%3Araw");
  expect(within(sheet).getByRole("button", { name: "Edit tags" })).toBeTruthy();

  expect(within(sheet).getByRole("button", { name: "Previous path" }).getAttribute("aria-disabled")).toBe("true");
  await user.click(within(sheet).getByRole("button", { name: "Edit attributes" }));
  await user.click(within(sheet).getByRole("button", { name: "Edit attribute owner" }));
  await user.type(within(sheet).getByLabelText("Value"), " team");
  const next = within(sheet).getByRole("button", { name: "Next path" });
  // An open editor holds stepping; once it is canceled, Next steps and keeps focus.
  expect(next.getAttribute("aria-disabled")).toBe("true");
  await user.click(within(sheet).getByRole("button", { name: /^Cancel/ }));
  await user.click(next);

  expect(within(sheet).getByRole("heading", { name: "runs/b" })).toBeTruthy();
  expect(within(sheet).queryByLabelText("Key")).toBeNull();
  expect(within(sheet).getByRole("button", { name: "Next path" }).getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(next);

  await user.click(within(sheet).getByRole("button", { name: "Close details" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Open runs/a" })));
});

it("shows the server's read of the path once it arrives", async () => {
  const user = userEvent.setup();
  const read = { storage_id: storageID, path: "runs/a", registered_at: "2026-08-24T07:00:00Z", updated_at: "2026-08-24T07:00:00Z", description: "From the record", tags: {}, effective_tags: {}, attributes: {}, registration_method: "manual", observation: null } satisfies Path;
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(read)));
  renderList({ readable: false });

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  expect(await within(sheet).findByText("From the record")).toBeTruthy();
});

it("keeps the sheet open when Escape ends a description edit, then closes on the next Escape", async () => {
  const user = userEvent.setup();
  renderList();

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  await user.click(within(sheet).getByRole("button", { name: "Edit description" }));
  expect(within(sheet).getByText("Enter to save · Esc to cancel")).toBeTruthy();
  await user.keyboard("{Escape}");

  expect(within(sheet).queryByRole("textbox", { name: "Description" })).toBeNull();
  expect(screen.getByRole("dialog")).toBe(sheet);
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("keeps the sheet open when Escape leaves the description editor's actions, then closes on the next Escape", async () => {
  const user = userEvent.setup();
  renderList();

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  await user.click(within(sheet).getByRole("button", { name: "Edit description" }));
  within(sheet).getByRole("button", { name: "Cancel description edit" }).focus();
  await user.keyboard("{Escape}");

  expect(within(sheet).queryByRole("textbox", { name: "Description" })).toBeNull();
  expect(screen.getByRole("dialog")).toBe(sheet);
  await waitFor(() => expect(document.activeElement).toBe(within(sheet).getByRole("button", { name: "Edit description" })));
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("shows the row it was opened from while the path is read", async () => {
  const user = userEvent.setup();
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => undefined)));
  renderList({ readable: false });

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  expect(within(await screen.findByRole("dialog")).getByText("From the row")).toBeTruthy();
});

it("draws an unregistered row as unregistered, with no edit controls, while its read is pending or after it fails", async () => {
  const user = userEvent.setup();
  const unregistered = { attributes: {}, description: null, registered: false, registered_at: null, tags: { area: { value: "results", inherited_from: "" } } };
  vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => undefined)));
  renderList({ readable: false, rowOverrides: unregistered });

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  expect(within(sheet).getByText("This path is not registered")).toBeTruthy();
  expect(within(sheet).queryByRole("list", { name: "Facts" })).toBeNull();
  expect(within(sheet).getAllByRole("button").map((button) => button.getAttribute("aria-label") ?? button.textContent)).toEqual(["Previous path", "Next path", "Close details"]);
  // The tags it inherits show read only.
  expect(within(sheet).getByRole("link", { name: "Show paths in work tagged area:results. Inherited from the root" })).toBeTruthy();

  cleanup();
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ error: { code: "INTERNAL", message: "the record is unavailable", details: null, request_id: null } }, { status: 500 })));
  renderList({ readable: false, rowOverrides: unregistered });
  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const failed = await screen.findByRole("dialog");
  expect(await within(failed).findByText("The record is unavailable")).toBeTruthy();
  expect(within(failed).getByText("This path is not registered")).toBeTruthy();
  expect(within(failed).queryByRole("button", { name: /^(Edit|Add) / })).toBeNull();
});

it("steps with ↓ and ↑ unless a field is using the arrow keys", async () => {
  const user = userEvent.setup();
  renderList();

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  // The sheet takes focus after it mounts; a key pressed before that goes to the row.
  await waitFor(() => expect(sheet.contains(document.activeElement)).toBe(true));
  await user.keyboard("{ArrowDown}");
  expect(within(sheet).getByRole("heading", { name: "runs/b" })).toBeTruthy();
  // The last row has no next path, so ↓ stays put.
  await user.keyboard("{ArrowDown}");
  expect(within(sheet).getByRole("heading", { name: "runs/b" })).toBeTruthy();

  await user.click(within(sheet).getByRole("button", { name: "Edit description" }));
  await user.keyboard("{ArrowUp}");
  expect(within(sheet).getByRole("heading", { name: "runs/b" })).toBeTruthy();
  await user.keyboard("{Escape}");

  // Focus inside the remounting details moves to the sheet, so the keys keep stepping.
  within(sheet).getByText("Refresh details").focus();
  await user.keyboard("{ArrowUp}");
  expect(within(sheet).getByRole("heading", { name: "runs/a" })).toBeTruthy();
  expect(sheet.contains(document.activeElement)).toBe(true);
});

it("holds stepping while an editor is open, so its draft is kept", async () => {
  const user = userEvent.setup();
  renderList();

  await user.click(await screen.findByRole("button", { name: "Open runs/a" }));
  const sheet = await screen.findByRole("dialog");
  await user.click(within(sheet).getByRole("button", { name: "Edit description" }));
  const field = within(sheet).getByRole("textbox");
  await user.clear(field);
  await user.type(field, "unsaved draft");

  // ↓ from the editor's own buttons and a click on Next both wait for Save or Cancel.
  within(sheet).getByRole("button", { name: /^Cancel/ }).focus();
  await user.keyboard("{ArrowDown}");
  const next = within(sheet).getByRole("button", { name: "Next path" });
  expect(next.getAttribute("aria-disabled")).toBe("true");
  await user.click(next);
  expect(within(sheet).getByRole("heading", { name: "runs/a" })).toBeTruthy();
  expect((within(sheet).getByRole("textbox") as HTMLTextAreaElement).value).toBe("unsaved draft");

  await user.click(within(sheet).getByRole("button", { name: /^Cancel/ }));
  await user.click(within(sheet).getByRole("button", { name: "Next path" }));
  expect(within(sheet).getByRole("heading", { name: "runs/b" })).toBeTruthy();
});

it("focuses Open first after a keyboard open, so a second Enter opens the path's page", async () => {
  const user = userEvent.setup();
  renderList();

  (await screen.findByRole("button", { name: "Open runs/a" })).focus();
  await user.keyboard("{Enter}");
  const sheet = await screen.findByRole("dialog");
  await waitFor(() => expect(document.activeElement).toBe(within(sheet).getByRole("link", { name: "Open" })));
  // ↑ and ↓ still step from there.
  await user.keyboard("{ArrowDown}");
  expect(within(sheet).getByRole("heading", { name: "runs/b" })).toBeTruthy();
});
