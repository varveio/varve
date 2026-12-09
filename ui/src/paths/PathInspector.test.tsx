import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import type { Path } from "../api/v1/paths";
import type { PathRow } from "../explorer/legacyRows";
import { PathInspector } from "./PathInspector";
import { utcTime } from "./RelativeTime";
import { pathRecordQuery } from "../explorer/legacyRows";

const storageID = "fs_00000000000000000000";
const capabilities = ["paths.sparse", "descriptions.direct", "tags.direct", "paths.attributes"];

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
    observed_at: "2026-08-25T10:00:00Z",
    exclusions: null,
    ...overrides,
  } as PathRow;
}

/** renderList opens the inspector from a row the way a list would, stepping through two paths. */
function renderList({ readable = true }: { readable?: boolean } = {}) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const paths = ["runs/a", "runs/b"];
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  if (readable) for (const path of paths) queryClient.setQueryData(pathRecordQuery(storageID, path).queryKey, row(path));

  function List() {
    const [selected, setSelected] = useState<number | null>(null);
    const rowRef = useRef<HTMLButtonElement>(null);
    const index = selected ?? 0;

    return <>
      <button ref={rowRef} onClick={() => setSelected(0)}>Open runs/a</button>
      <PathInspector
        capabilities={capabilities}
        finalFocus={rowRef}
        locationHref={`/s/work/${paths[index]}`}
        onNext={index < paths.length - 1 ? () => setSelected(index + 1) : null}
        onOpenChange={(open) => { if (!open) setSelected(null); }}
        onPrevious={index > 0 ? () => setSelected(index - 1) : null}
        open={selected !== null}
        path={paths[index]}
        row={row(paths[index], { description: "From the row" })}
        storage={{ id: storageID, kind: "filesystem", name: "work" }}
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
  expect(within(sheet).getByRole("link", { name: "Open location →" }).getAttribute("href")).toBe("/s/work/runs/a");

  const facts = within(sheet).getByLabelText("Path facts");
  expect([...facts.querySelectorAll("dt")].map((term) => term.textContent)).toEqual(["Storage", "Registered", "Refreshed", "On disk", "Apparent size", "Files"]);
  expect(within(facts).getByText(utcTime("2026-08-24T07:00:00Z")!).getAttribute("datetime")).toBe("2026-08-24T07:00:00Z");
  // What the refresh found and how much it read are its details, the kind in plain words with the contract's in its title.
  const refresh = within(sheet).getByRole("region", { name: "Refresh details" });
  expect([...refresh.querySelectorAll("dt")].map((term) => term.textContent)).toEqual(["Found as", "Coverage"]);
  expect(within(refresh).getByText("folder").getAttribute("title")).toBe("directory");
  // A key keeps one line and names itself whole in its title.
  expect(within(sheet).getByText("stage", { selector: "dt" }).getAttribute("title")).toBe("stage");
  // The path's own read wins over the row it was opened from.
  expect(within(sheet).getByText("About runs/a")).toBeTruthy();
  expect(within(sheet).getByRole("button", { name: "Edit tag stage" })).toBeTruthy();
  expect(within(sheet).getByText("Observation details").closest("details")?.open).toBe(false);

  expect(within(sheet).getByRole("button", { name: "Previous path" }).getAttribute("aria-disabled")).toBe("true");
  await user.click(within(sheet).getByRole("button", { name: "Edit attribute owner" }));
  await user.type(within(sheet).getByLabelText("Value"), " team");
  const next = within(sheet).getByRole("button", { name: "Next path" });
  // An open editor holds stepping; once it is cancelled, Next steps and keeps focus.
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
  const read = { storage_id: storageID, path: "runs/a", registered_at: "2026-08-24T07:00:00Z", updated_at: "2026-08-24T07:00:00Z", description: "From the record", tags: {}, effective_tags: {}, attributes: {}, observation: null } satisfies Path;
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
  within(sheet).getByText("Observation details").focus();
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
