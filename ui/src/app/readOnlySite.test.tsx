import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { setSite, type Site } from "../api/site";
import { getRecord } from "../api/v1/machines";
import { updatePath } from "../api/v1/paths";
import type { Storage } from "../api/v1/storage";
import { TooltipProvider } from "../components/ui/tooltip";
import { archive, archiveRoot, page, work } from "../test/v1";
import { archiveInUse } from "../test/v1-inventories";
import { fakeRecordAPI, registered } from "../test/v1-record";
import { ColorSchemeProvider } from "./ColorSchemeProvider";
import { queryClient } from "./query";
import { dismissRefusedSave, REFUSED_SAVE } from "./RefusedSave";
import { createAppRouter } from "./router";

afterEach(() => {
  cleanup();
  setSite({});
  dismissRefusedSave();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

/** EDIT names a control that edits what the record says about a path: what `useCanEdit` gates. */
const EDIT = /\b(edit|add (description|tag|attribute)|register|save|feature)\b/i;

/** OTHER names a control `useCanWrite` gates: what a read-only server never offers. */
const OTHER = /\b(refresh|add storage|list .* live|take inventory|import|list again|start|stop|cancel|resume|delete|remove inventory|settings)\b/i;

const workRoot = registered(work, "", { description: "Scratch", tags: { site: "lab-2" } });

type Options = { readOnly?: boolean; storage?: Storage[]; site?: Site; holdStorage?: Promise<void>; root?: typeof workRoot };

/**
 * open shows `address` in the whole app over the record's story. Like a read-only server, the
 * fake refuses every request that would change the record as 403 `READ_ONLY`; `writes` lists
 * each one sent. `holdStorage` keeps the storage list unanswered until it resolves.
 */
function open(address: string, { readOnly = true, storage, site = {}, holdStorage, root = workRoot }: Options = {}) {
  setSite(site);
  window.history.replaceState(null, "", address);
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const api = fakeRecordAPI(undefined, {
    readOnly,
    storage,
    answers: {
      [`/api/v1/storage/${archive.id}`]: archive,
      [`/api/v1/storage/${archive.id}/path`]: archiveRoot,
      [`/api/v1/storage/${work.id}`]: work,
      [`/api/v1/storage/${work.id}/path`]: root,
      "/api/v1/inventories": (url: URL) => page(!url.searchParams.has("status") && url.searchParams.get("storage") === archive.id ? [archiveInUse] : []),
      [`/api/v1/inventories/${archiveInUse.id}`]: archiveInUse,
    },
  });
  const writes: string[] = [];
  const fetcher = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const path = String(input).split("?", 1)[0];
    const method = init?.method ?? "GET";
    if (method !== "GET" && path !== "/api/v1/paths/query") {
      writes.push(`${method} ${path} ${String(init?.body)}`);
      return Response.json({ error: { code: "READ_ONLY", message: "this server is read-only", details: {}, request_id: null } }, { status: 403 });
    }
    if (path === "/api/v1/storage" && holdStorage) await holdStorage;
    return api.fetcher(input, init);
  });
  vi.stubGlobal("fetch", fetcher);

  // The browser's own history: the pages read the address bar, which a memory history leaves alone.
  const router = createAppRouter();
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);
  return { fetcher, router, writes };
}

/** controls are the names of the page's buttons and links that `pattern` matches. */
function controls(pattern: RegExp) {
  return [...screen.queryAllByRole("button"), ...screen.queryAllByRole("link")]
    .map((control) => control.getAttribute("aria-label") ?? control.textContent ?? "")
    .filter((name) => pattern.test(name));
}

const SHOW: Site = { read_only: { controls: "show" } };

it.each([
  ["no site file", undefined],
  ["a site file without a read_only member", { notice: { text: "A public copy." } }],
  ["controls hidden", { read_only: { controls: "hide" } } as Site],
])("offers no control that writes on a read-only server with %s", async (_, site) => {
  const { writes } = open("/s/work/", { site });
  await screen.findByText("Scratch");
  await screen.findByRole("link", { name: /Registered paths/ });

  expect(controls(EDIT)).toEqual([]);
  expect(controls(OTHER)).toEqual([]);
  expect(writes).toEqual([]);
});

// Every control that edits the record is named here or in EDITING below. A new one belongs in the
// list, behind useCanEdit: one this test does not find on the page is behind the wrong hook.
it("shows every control that edits the record on a read-only server whose site file shows them, and none of the others", async () => {
  const { fetcher } = open("/s/work/?view=paths&row=kind", { site: SHOW });
  await screen.findByText("Scratch");

  await waitFor(() => expect([...new Set(controls(EDIT))].sort()).toEqual(["+ Add attribute", "Edit description", "Edit tags"]));
  // Saving a view and featuring a key each write an attribute on the storage's root.
  await userEvent.click(screen.getByRole("button", { name: "Views" }));
  expect(await screen.findByRole("menuitem", { name: "Save this view…" })).toBeTruthy();
  await userEvent.keyboard("{Escape}");
  await userEvent.click(await screen.findByRole("button", { name: "Row of kind values; choose another key" }));
  expect(await screen.findByRole("button", { name: "Feature this key" })).toBeTruthy();
  await userEvent.keyboard("{Escape}");

  expect(controls(OTHER)).toEqual([]);
  expect(screen.queryByRole("link", { name: "Add storage" })).toBeNull();
  expect(screen.queryByRole("link", { name: "Settings" })).toBeNull();
  const sent = fetcher.mock.calls.map(([input, init]) => `${init?.method ?? "GET"} ${String(input).split("?", 1)[0]}`);
  expect(sent.filter((request) => !request.startsWith("GET ") && request !== "POST /api/v1/paths/query")).toEqual([]);
  expect(sent.filter((request) => request.includes("/cloud-accounts") || /\/machines\/[^/]+\/usage$/.test(request))).toEqual([]);

  // A path the record holds nothing of offers to add each.
  cleanup();
  open("/s/archive/", { site: SHOW });
  await waitFor(() => expect([...new Set(controls(EDIT))].sort()).toEqual(["+ Add attribute", "+ Add description", "+ Add tag"]));
});

it.each(["/settings", "/add-storage", "/setup"])("still stands in for %s on a read-only server that shows its editing controls", async (address) => {
  open(address, { site: SHOW });

  expect(await screen.findByRole("heading", { name: "This server is read-only" })).toBeTruthy();
});

/** refusal is the page's one explanation of a refused save, or null while there is none. */
function refusal() {
  return document.querySelector(".refused-save > p");
}

it("explains a refused Save once, in the app's own line, and keeps the form and the stored value", async () => {
  const { writes } = open("/s/work/", { site: SHOW });
  await screen.findByText("Scratch");

  await userEvent.click(await screen.findByRole("button", { name: "Edit description" }));
  expect(refusal()).toBeNull();
  const input = screen.getByRole("textbox", { name: "Description" });
  // It opens ready to add to what is written.
  expect([(input as HTMLTextAreaElement).selectionStart, (input as HTMLTextAreaElement).selectionEnd]).toEqual([7, 7]);
  await userEvent.clear(input);
  await userEvent.type(input, "A visitor's own words");
  await userEvent.click(screen.getByRole("button", { name: "Save description" }));

  // The server is asked, and it is the one that refuses.
  await waitFor(() => expect(writes).toEqual([`PATCH /api/v1/storage/${work.id}/path {"description":"A visitor's own words"}`]));
  await waitFor(() => expect(refusal()?.textContent).toBe(REFUSED_SAVE));
  // It is said once: the editor, which knows nothing of read-only servers, adds no error of its own, nor the server's words.
  expect(screen.getAllByText(REFUSED_SAVE)).toHaveLength(1);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(document.body.textContent).not.toContain("this server is read-only");
  expect(refusal()?.parentElement?.getAttribute("aria-live")).toBe("polite");
  // The form stays open with what was typed, and leaving it shows what the record holds.
  expect((screen.getByRole("textbox", { name: "Description" }) as HTMLTextAreaElement).value).toBe("A visitor's own words");
  await userEvent.click(screen.getByRole("button", { name: "Cancel description edit" }));
  expect(await screen.findByText("Scratch")).toBeTruthy();
  expect(screen.queryByText("A visitor's own words")).toBeNull();

  await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(refusal()).toBeNull();
});

it("explains every refused edit with the site file's own message, and keeps nothing", async () => {
  const message = "This copy is read-only. Install Varve to edit your own record.";
  const { writes } = open("/s/work/?view=paths&row=kind", { site: { read_only: { controls: "show", save_message: message } } });
  await screen.findByText("Scratch");
  const refused = async (write: string) => {
    await waitFor(() => expect(writes.at(-1)).toContain(write));
    await waitFor(() => expect(refusal()?.textContent).toBe(message));
    await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  };

  // A one-press action: the tag the record holds is still listed.
  await userEvent.click(await screen.findByRole("button", { name: "Edit tags" }));
  await userEvent.click(screen.getByRole("button", { name: "Remove tag site" }));
  await refused('{"tags":{"site":null}}');
  expect(screen.getByRole("button", { name: "Edit tag site" }).textContent).toContain("lab-2");
  await userEvent.keyboard("{Escape}");

  // A dialog, which stays open with its title.
  await userEvent.click(screen.getByRole("button", { name: "Views" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Save this view…" }));
  const dialog = await screen.findByRole("dialog");
  await userEvent.type(within(dialog).getByRole("textbox", { name: "Title" }), "Lab runs");
  await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
  await refused("ui.view.");
  expect((within(dialog).getByRole("textbox", { name: "Title" }) as HTMLInputElement).value).toBe("Lab runs");
  await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));

  // Feature this key: the row stays on the key the address names, as if nothing was pressed.
  await userEvent.click(await screen.findByRole("button", { name: "Row of kind values; choose another key" }));
  await userEvent.click(await screen.findByRole("button", { name: "Feature this key" }));
  await refused("ui.featured-tags");
  expect(new URLSearchParams(window.location.search).get("row")).toBe("kind");
});

/** viewed is the work root with one saved view on it. */
const viewed = registered(work, "", { description: "Scratch", attributes: { "ui.view.big": JSON.stringify({ title: "Largest folders", note: "What to look at first", query: "view=paths&sort=-size" }) } });

it("lists a storage's saved views on a read-only server and offers to save, edit or remove none, unless its site file shows the controls", async () => {
  const { writes } = open("/s/work/", { root: viewed });
  await screen.findByText("Scratch");

  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  expect((await screen.findAllByRole("menuitem")).map((item) => item.textContent)).toEqual(["Largest folders"]);
  expect(screen.queryByRole("dialog")).toBeNull();
  await userEvent.keyboard("{Escape}");
  expect(writes).toEqual([]);
  cleanup();

  open("/s/work/", { root: viewed, site: { read_only: { controls: "hide" } } });
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  expect((await screen.findAllByRole("menuitem")).map((item) => item.textContent)).toEqual(["Largest folders"]);
  cleanup();

  open("/s/work/", { root: viewed, site: SHOW });
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  expect((await screen.findAllByRole("menuitem")).map((item) => item.textContent)).toEqual(["Largest folders", "Save this view…", "Edit or remove"]);
});

it("ends saving and removing a saved view in the one refusal, as editing a description does, and keeps the view", async () => {
  const message = "This copy is read-only. Install Varve to edit your own record.";
  const { writes } = open("/s/work/", { root: viewed, site: { read_only: { controls: "show", save_message: message } } });
  await screen.findByText("Scratch");

  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  await userEvent.click(await screen.findByRole("menuitem", { name: "Edit or remove" }));
  await userEvent.click(within(await screen.findByRole("menu", { name: "Edit or remove" })).getByRole("menuitem", { name: "Largest folders" }));
  const dialog = await screen.findByRole("dialog", { name: "Edit saved view" });

  await userEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
  await waitFor(() => expect(writes).toEqual([`PATCH /api/v1/storage/${work.id}/path {"attributes":{"ui.view.big":null}}`]));
  await waitFor(() => expect(refusal()?.textContent).toBe(message));
  // The dialog stays open and adds nothing of its own: the sentence is on the page once.
  expect(screen.getAllByText(message)).toHaveLength(1);
  expect(within(dialog).queryByRole("alert")).toBeNull();
  expect(document.body.textContent).not.toContain("this server is read-only");

  await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  await waitFor(() => expect(refusal()?.textContent).toBe(message));
  expect(writes[1]).toContain("ui.view.big");

  // The view is still listed.
  await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  await userEvent.click(await screen.findByRole("button", { name: "Views, 1 saved" }));
  expect(await screen.findByRole("menuitem", { name: "Largest folders" })).toBeTruthy();
});

it("explains a write refused as read-only whatever sent it, and no read", async () => {
  open("/s/work/", { readOnly: false });
  await screen.findByText("Scratch");

  // A read a read-only server refuses is the page's own to show.
  vi.stubGlobal("fetch", async () => Response.json({ error: { code: "READ_ONLY", message: "this server is read-only", details: {}, request_id: null } }, { status: 403 }));
  await expect(getRecord()).rejects.toThrow();
  expect(refusal()).toBeNull();

  // A write from code that knows nothing of read-only servers.
  await expect(updatePath(work.id, "", { description: "x" })).rejects.toThrow();
  await waitFor(() => expect(refusal()?.textContent).toBe(REFUSED_SAVE));
  queryClient.clear();
});

// The request layer and RefusedSave handle a refused write. A component that names the error code
// or the site's message would be handling it a second time.
it("leaves the refusal of a write to the request layer: no component names READ_ONLY or save_message", () => {
  const sources = import.meta.glob("../**/*.{ts,tsx}", { eager: true, query: "?raw", import: "default" }) as Record<string, string>;
  const naming = (word: string) => Object.keys(sources).filter((file) => !/\.(test|gen)\.tsx?$/.test(file) && !file.includes("/test/") && sources[file].includes(word)).sort();

  // StorageOverview reads the code of a refused read, of a machine's folders, which is not a write.
  expect(naming('"READ_ONLY"')).toEqual(["../api/v1/request.ts", "../overview/StorageOverview.tsx"]);
  expect(naming("save_message")).toEqual(["../api/site.ts", "./RefusedSave.tsx"]);
  expect(naming("whenRefusedReadOnly")).toEqual(["../api/v1/request.ts", "./query.ts"]);
  // EDITING: where the controls that edit the record are offered, each by asking useCanEdit and nothing more.
  expect(naming("useCanEdit()")).toEqual([
    "../explorer/StorageExplorer.tsx", // Register
    "../location/LocationPage.tsx", // Save this view
    "../location/RecordLead.tsx", // a path's description
    "../location/RegisteredCard.tsx", // a path's description, tags and attributes
    "../overview/FileTags.tsx", // Add tag
    "../overview/TagsPanel.tsx", // Add tag
    "../paths/PathInspector.tsx", // the same in the inspector
    "../record/RecordPage.tsx", // Feature this key
    "../storage/MachinePage.tsx", // a machine's description and tags
    "../storage/NestedFilesystems.tsx", // Add the folder's tags here
    "./access.ts",
  ]);
});

/** sidebar is the record's navigation, which only the sidebar holds. */
function sidebar() {
  return screen.queryByRole("navigation", { name: "Record navigation" });
}

it("shows no sidebar on a read-only server with one storage, and opens that storage at home", async () => {
  const entries = window.history.length;
  const { router } = open("/?view=inside", { storage: [archive] });

  expect(await screen.findByRole("complementary", { name: "Registered: archive" })).toBeTruthy();
  expect(router.state.location.pathname).toBe("/s/archive");
  expect(router.state.location.search).toEqual({ view: "inside" });
  expect(sidebar()).toBeNull();
  expect(screen.queryByRole("button", { name: /sidebar|resource navigation/i })).toBeNull();
  // The trail has no step to the whole record, which is this storage: at the storage's root that leaves no trail.
  expect(screen.queryByRole("navigation", { name: "Path location" })).toBeNull();
  expect(screen.queryByRole("link", { name: "Record" })).toBeNull();
  // One top bar carries the logo, which opens home, and what the sidebar's foot shows. Without a site file there is no footer.
  const bar = screen.getByRole("banner");
  // The logo opens home, which here is the storage's own page, so pressing it adds no entry that home would replace.
  expect(within(bar).getByRole("link", { name: "Varve" }).getAttribute("href")).toBe("/s/archive");
  expect(within(bar).getByText("Read-only")).toBeTruthy();
  // The bar says nothing of a connection that holds.
  expect(within(bar).queryByRole("status")).toBeNull();
  // Without a site file the bar's navigation is the Docs link alone: no button and no menu.
  const navigation = within(bar).getByRole("navigation", { name: "Site" });
  expect(within(navigation).getAllByRole("link")).toHaveLength(1);
  expect(within(bar).queryByRole("button")).toBeNull();
  const docs = within(navigation).getByRole("link", { name: "Docs" });
  expect(docs.getAttribute("href")).toBe("https://varve.io/docs");
  expect(docs.getAttribute("rel")).toBe("noopener noreferrer");
  expect(docs.getAttribute("target")).toBe("_blank");
  expect(within(bar).queryByRole("note")).toBeNull();
  expect(screen.queryByRole("contentinfo")).toBeNull();
  // Home replaced its own entry, so Back does not return to it.
  expect(window.history.length).toBe(entries);
});

it("keeps a deep link inside the one storage, without a sidebar", async () => {
  const { router } = open("/s/archive/atlas/2026/", { storage: [archive] });

  await waitFor(() => expect(document.title).toContain("archive"));
  expect(await screen.findByRole("link", { name: "Varve" })).toBeTruthy();
  expect(router.state.location.pathname).toBe("/s/archive/atlas/2026/");
  expect(sidebar()).toBeNull();
});

it.each([
  ["a read-only server with two storages", true, [archive, work], "/"],
  ["a read-only server with no storage", true, [], "/"],
  ["a server that writes with one storage", false, [archive], "/"],
])("keeps the sidebar and the record at home on %s", async (_, readOnly, storage, address) => {
  const { router } = open(address, { readOnly, storage });

  await waitFor(() => expect(sidebar()).not.toBeNull());
  expect(await screen.findByRole("link", { name: "Record: all registered paths" })).toBeTruthy();
  expect(router.state.location.pathname).toBe("/");
  // The trail of a page keeps its step to the whole record.
  if (storage.length > 0) {
    await router.navigate({ href: `/s/${storage[0].slug}` });
    expect(await within(await screen.findByRole("navigation", { name: "Path location" })).findByRole("link", { name: "Record" })).toBeTruthy();
  }
  // The site file gave no footer, and the sidebar carries the badge and the Docs link.
  expect(screen.queryByRole("contentinfo")).toBeNull();
});

it("shows neither a sidebar nor a page until the storage list says which frame a read-only server has", async () => {
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  const { fetcher, router } = open("/", { storage: [archive], holdStorage: held });

  // The record's read has answered and the storage list has not: nothing is drawn that might go.
  await waitFor(() => expect(fetcher.mock.calls.some(([input]) => String(input).split("?", 1)[0] === "/api/v1/storage")).toBe(true));
  await screen.findByRole("status", { name: "Loading" });
  expect(sidebar()).toBeNull();
  expect(screen.queryByRole("heading", { level: 1 })).toBeNull();

  const seen: boolean[] = [];
  const observer = new MutationObserver(() => seen.push(sidebar() !== null));
  observer.observe(document.body, { childList: true, subtree: true });
  release();
  expect(await screen.findByRole("complementary", { name: "Registered: archive" })).toBeTruthy();
  observer.disconnect();

  expect(seen.includes(true)).toBe(false);
  expect(router.state.location.pathname).toBe("/s/archive");
});

it("shows the sidebar of a server that writes without waiting for the storage list", async () => {
  const held = new Promise<void>(() => {});
  open("/", { readOnly: false, storage: [archive], holdStorage: held });

  await waitFor(() => expect(sidebar()).not.toBeNull());
});

it("shows the site file's notice and footer on every page: the notice in a strip beside the sidebar, and its text under the top bar without one", async () => {
  const site = { notice: { text: "A public copy.", links: [{ label: "About", url: "https://example.org/about" }] }, footer: { text: "Hosted by Example." } };
  open("/s/work/", { site });
  const strip = await screen.findByRole("note", { name: "Notice" });
  expect(strip.textContent).toBe("A public copy.About");
  expect(strip.className).toBe("site-notice");
  expect(screen.getByRole("contentinfo").textContent).toBe("Hosted by Example.");
  await waitFor(() => expect(sidebar()).not.toBeNull());
  // The logo is the sidebar's, and in the slim row that opens the sidebar on a phone.
  expect(screen.getAllByRole("link", { name: "Varve" }).every((logo) => logo.closest('[data-slot="sidebar"], .mobile-top-bar'))).toBe(true);
  cleanup();

  open("/", { site, storage: [archive] });
  await screen.findByRole("complementary", { name: "Registered: archive" });
  // One note, the text alone, in a strip under the bar that holds the logo: the bar carries the links.
  const note = screen.getByRole("note", { name: "Notice" });
  expect(note.textContent).toBe("A public copy.");
  expect(note.className).toBe("site-notice");
  expect(within(note).queryByRole("link")).toBeNull();
  const bar = screen.getByRole("banner");
  expect(bar.nextElementSibling).toBe(note);
  expect(within(bar).getByRole("link", { name: "About" }).getAttribute("href")).toBe("https://example.org/about");
  expect(screen.getAllByRole("banner")).toHaveLength(1);
  expect(screen.getAllByRole("link", { name: "Varve" })).toHaveLength(1);
  // The footer is the site file's alone.
  expect(screen.getByRole("contentinfo").textContent).toBe("Hosted by Example.");
  expect(sidebar()).toBeNull();
});

it("shows the notice's links as the top bar's navigation after Docs, then its button, and all of them in the menu a narrow screen shows", async () => {
  const links = [{ label: "About", url: "https://example.org/about" }, { label: "Source", url: "https://example.org/source" }];
  open("/", { site: { notice: { text: "A public copy.", links, button: { label: "Install", url: "https://example.org/install" } } }, storage: [archive] });
  await screen.findByRole("complementary", { name: "Registered: archive" });

  const bar = screen.getByRole("banner");
  const shown = within(within(bar).getByRole("navigation", { name: "Site" })).getAllByRole("link");
  expect(shown.map((link) => link.textContent)).toEqual(["Docs", "About", "Source", "Install"]);
  expect(shown.map((link) => link.className)).toEqual(["site-top-link", "site-top-link", "site-top-link", "site-top-button"]);

  // The style sheet shows the menu, and hides what it holds from the bar, by the screen's width.
  await userEvent.click(within(bar).getByRole("button", { name: "Menu" }));
  const items = within(await screen.findByRole("menu")).getAllByRole("menuitem");
  // The button stays in the bar at every width, so the menu holds the links alone.
  expect(items.map((item) => item.textContent)).toEqual(["Docs", "About", "Source"]);
  expect(items.map((item) => item.getAttribute("href"))).toEqual(["https://varve.io/docs", "https://example.org/about", "https://example.org/source"]);
  for (const link of [...shown, ...items]) {
    expect(link.getAttribute("rel")).toBe("noopener noreferrer");
    expect(link.getAttribute("target")).toBe("_blank");
  }
});

it("shows no button in the top bar for a notice that names none", async () => {
  open("/", { site: { notice: { text: "A public copy.", links: [{ label: "About", url: "https://example.org/about" }] } }, storage: [archive] });
  await screen.findByRole("complementary", { name: "Registered: archive" });

  expect(document.querySelector(".site-top-button")).toBeNull();
});

it.each([
  ["/", {}],
  ["/?q=project%3Aatlas", { q: ["project:atlas"] }],
  ["/?view=inside", { view: ["inside"] }],
  ["/?q=kind%3Arun&view=overview&sort=size", { q: ["kind:run"], sort: ["size"], view: ["overview"] }],
  // What names another place in the record is not carried to the storage's page.
  ["/?q=a&storage=bk_other&path=x&machine=m", { q: ["a"] }],
])("opens the one storage from %s with each parameter of the address once", async (address, kept) => {
  open(address, { storage: [archive] });

  await screen.findByRole("complementary", { name: "Registered: archive" });
  // The storage's page adds nothing to the address, a view included: every parameter is the address's own.
  const parameters = () => {
    const search = new URLSearchParams(window.location.search);
    return Object.fromEntries([...new Set(search.keys())].map((key) => [key, search.getAll(key)]));
  };
  await waitFor(() => expect(window.location.pathname).toBe("/s/archive"));
  await waitFor(() => expect(parameters()).toEqual(kept));
  expect(window.location.href).not.toMatch(/\?.*\?/);
});
