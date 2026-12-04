import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { TooltipProvider } from "../components/ui/tooltip";
import { ColorSchemeProvider } from "../app/ColorSchemeProvider";
import { machineKeys } from "../api/v1/machines";
import { devbox } from "../test/v1";
import { SettingsPage } from "./SettingsPage";

const home = "/Users/u/.varveio";
const laptop = { ...devbox, slug: "laptop" };
const server = { name: "varve", version: "0.1.0", commit: null, built_at: null, api_version: "1.0.0-rc.1" };

type Sent = { method: string; url: string; body?: string };

beforeEach(() => {
  localStorage.removeItem("varve.color-scheme");
  vi.stubGlobal("matchMedia", vi.fn((media: string) => ({
    matches: false, media, onchange: null,
    addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
  })));
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  localStorage.removeItem("varve.color-scheme");
  document.documentElement.classList.remove("dark");
  document.documentElement.removeAttribute("data-color-scheme");
});

/**
 * serve answers the page's reads and the name it saves, and returns every request it saw. A
 * status in `failing` answers that path with it, under `code`.
 */
function serve(inventories: { items?: unknown[]; total: number } = { total: 0 }, failing: Record<string, number> = {}, code = "UNAVAILABLE") {
  const sent: Sent[] = [];
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const path = url.split("?", 1)[0];
    const method = init?.method ?? "GET";
    sent.push({ method, url, body: init?.body ? String(init.body) : undefined });
    const reply = (body: unknown) => new Response(JSON.stringify(body), { status: 200 });
    if (path in failing) return new Response(JSON.stringify({ error: { code, message: "down", details: {}, request_id: null } }), { status: failing[path] });
    if (path === "/api/v1/record") return reply({ home_path: home, own_machine: laptop, default_machine_slug: null, server });
    if (path === "/api/v1/record/machine" && method === "PATCH") return reply({ ...laptop, slug: JSON.parse(String(init?.body)).slug });
    if (path === "/api/v1/inventories") return reply({ items: [], ...inventories, next_cursor: null });
    throw new Error(`unexpected request ${method} ${url}`);
  }));
  return sent;
}

function renderPage(client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  vi.spyOn(window, "scrollTo").mockImplementation(() => undefined);
  const root = createRootRoute({ component: SettingsPage });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/settings"] }) });
  render(<QueryClientProvider client={client}><ColorSchemeProvider><TooltipProvider><RouterProvider router={router} /></TooltipProvider></ColorSchemeProvider></QueryClientProvider>);
}

it("says where the record lives, the machine, the server and its version, and varve's inventories", async () => {
  const sent = serve({ items: [{ stored_bytes: 3 * 1024 * 1024 }, { stored_bytes: null }, {}], total: 3 });
  renderPage();

  const record = await screen.findByRole("region", { name: "This record" });
  expect(await within(record).findByText(home)).toBeTruthy();
  expect(within(record).getByText("Home folder")).toBeTruthy();
  expect(within(record).getByRole("button", { name: `Copy ${home}` })).toBeTruthy();
  expect((await within(record).findByLabelText("This machine is recorded as") as HTMLInputElement).value).toBe("laptop");
  // The name is shown once, in its field.
  expect(within(record).queryByText("laptop", { exact: false })).toBeNull();
  expect(within(record).getByText("Server").nextElementSibling?.textContent).toBe(window.location.host);
  expect(within(record).getByText("Version").nextElementSibling?.textContent).toBe("varve 0.1.0 · API 1.0.0-rc.1");

  const inventories = screen.getByRole("region", { name: "Inventories" });
  await waitFor(() => expect(inventories.textContent).toContain("3 inventories · 3.0 MiB on disk across 1 measured inventory"));
  expect(within(inventories).getByRole("link", { name: "Every inventory" }).getAttribute("href")).toBe("/inventories");
  expect(within(inventories).getByRole("link", { name: "Find this machine's filesystems" }).getAttribute("href")).toBe("/setup");

  expect(sent.filter((request) => request.url.startsWith("/api/v1/inventories")).map((request) => request.url)).toEqual(["/api/v1/inventories?limit=500"]);
  expect(sent.some((request) => request.url.startsWith("/api/capabilities"))).toBe(false);
  expect(sent.every((request) => request.method === "GET")).toBe(true);
});

it("offers the slug the record's machine would be given while it has none", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => String(input).startsWith("/api/v1/record")
    ? Response.json({ home_path: home, own_machine: null, default_machine_slug: "c0ffee", server: { features: [] } })
    : Response.json({ items: [], total: 0, next_cursor: null })));
  renderPage();

  expect((await screen.findByLabelText("This machine will be recorded as") as HTMLInputElement).value).toBe("c0ffee");
});

it.each([
  [501, "NOT_IMPLEMENTED"],
  [403, "FORBIDDEN"],
])("says why the record could not be read when it answers %s, and shows neither home nor name", async (status, code) => {
  serve(undefined, { "/api/v1/record": status }, code);
  renderPage();

  const record = await screen.findByRole("region", { name: "This record" });
  expect(await within(record).findByText(`${code}:`)).toBeTruthy();
  expect(within(record).queryByText("Home folder")).toBeNull();
  expect(within(record).queryByLabelText("This machine is recorded as")).toBeNull();
});

it("saves the machine's name through the setup page's control", async () => {
  const user = userEvent.setup();
  const sent = serve();
  renderPage();

  const field = await screen.findByLabelText("This machine is recorded as");
  await user.clear(field);
  await user.type(field, "desk");
  await user.click(screen.getByRole("button", { name: "Save" }));

  await waitFor(() => expect(sent.find((request) => request.method === "PATCH")).toEqual({ method: "PATCH", url: "/api/v1/record/machine", body: '{"slug":"desk"}' }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Save" })).toBeNull());
});

it("leaves the version out where the record does not name the server's build", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => String(input).startsWith("/api/v1/record")
    ? Response.json({ home_path: home, own_machine: laptop, default_machine_slug: null, server: { features: [] } })
    : Response.json({ items: [], total: 0, next_cursor: null })));
  renderPage();

  const record = await screen.findByRole("region", { name: "This record" });
  expect(await within(record).findByText(home)).toBeTruthy();
  expect(within(record).queryByText("Version")).toBeNull();
});

it("names the version alone where the record names no server name or API version", async () => {
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => String(input).startsWith("/api/v1/record")
    ? Response.json({ home_path: home, own_machine: laptop, default_machine_slug: null, server: { features: [], version: "1.4.2" } })
    : Response.json({ items: [], total: 0, next_cursor: null })));
  renderPage();

  const record = await screen.findByRole("region", { name: "This record" });
  expect((await within(record).findByText("Version")).nextElementSibling?.textContent).toBe("1.4.2");
});

it("says a sum covers only the newest it read, and says when there are none", async () => {
  serve({ items: [{ stored_bytes: 1024 }], total: 700 });
  renderPage();
  const inventories = await screen.findByRole("region", { name: "Inventories" });
  await waitFor(() => expect(inventories.textContent).toContain("700 inventories · 1.0 KiB on disk across 1 measured inventory, of the newest 500"));

  cleanup();
  serve({ items: [{ stored_bytes: null }], total: 700 });
  renderPage();
  const unmeasured = await screen.findByRole("region", { name: "Inventories" });
  await waitFor(() => expect(unmeasured.textContent).toContain("700 inventories"));
  expect(unmeasured.textContent).not.toContain("on disk");

  cleanup();
  serve();
  renderPage();
  expect(await within(await screen.findByRole("region", { name: "Inventories" })).findByText("No inventories")).toBeTruthy();
});

it("says why the inventories could not be read", async () => {
  serve(undefined, { "/api/v1/inventories": 404 }, "NOT_FOUND");
  renderPage();

  expect(await within(await screen.findByRole("region", { name: "Inventories" })).findByText("NOT_FOUND:")).toBeTruthy();
});

it("says once, for the page, that the server cannot be reached, not under each section", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => { throw new TypeError("Failed to fetch"); }));
  renderPage();

  expect(await screen.findByText(/The Varve API could not be reached/)).toBeTruthy();
  await waitFor(() => expect(vi.mocked(fetch).mock.calls.map(([input]) => String(input).split("?", 1)[0]).sort()).toEqual(["/api/v1/inventories", "/api/v1/record"]));
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(within(screen.getByRole("region", { name: "This record" })).queryByRole("alert")).toBeNull();
  expect(within(screen.getByRole("region", { name: "Inventories" })).queryByRole("alert")).toBeNull();
});

it("says once, for the page, when the browser's bridge answers that it cannot reach Varve, and nothing once a read succeeds", async () => {
  // The bridge's own answer when Varve does not answer it (ui/proxy-policy.mjs).
  const bridge = { error: { code: "UNAVAILABLE", message: "Varve API is unavailable", details: {}, request_id: null } };
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(bridge), { status: 502, headers: { "content-type": "application/json" } })));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  renderPage(client);

  expect(await screen.findByText(/The Varve API could not be reached/)).toBeTruthy();
  await waitFor(() => expect(client.getQueryCache().getAll().every((query) => query.state.status === "error")).toBe(true));
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  expect(within(screen.getByRole("region", { name: "This record" })).queryByRole("alert")).toBeNull();
  expect(within(screen.getByRole("region", { name: "Inventories" })).queryByRole("alert")).toBeNull();

  // Varve answers again: the next reads clear the page's error.
  serve({ total: 2 });
  await act(async () => { await client.refetchQueries(); });
  expect(await screen.findByText(home)).toBeTruthy();
  expect(screen.queryByText(/The Varve API could not be reached/)).toBeNull();
  expect(screen.queryAllByRole("alert")).toHaveLength(0);
});

it("changes the color scheme as the sidebar's switch did", async () => {
  const user = userEvent.setup();
  serve();
  renderPage();

  const appearance = await screen.findByRole("region", { name: "Appearance" });
  await user.click(within(appearance).getByRole("button", { name: "Color scheme: System" }));
  await user.click(within(await screen.findByRole("menu")).getByRole("menuitemradio", { name: "Dark" }));
  expect(within(appearance).getByRole("button", { name: "Color scheme: Dark" })).toBeTruthy();
  expect(document.documentElement.dataset.colorScheme).toBe("dark");
  expect(localStorage.getItem("varve.color-scheme")).toBe("dark");
});

/** warmClient holds a home from an earlier read, as a client does after Settings was open before. */
function warmClient() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(machineKeys.record, { home_path: "/stale/.varveio", own_machine: laptop, default_machine_slug: null, server: { features: [] } });
  return client;
}

it("shows no remembered home when the current read fails", async () => {
  const sent = serve(undefined, { "/api/v1/record": 503 });
  renderPage(warmClient());

  await waitFor(() => expect(sent.some((request) => request.url === "/api/v1/record")).toBe(true));
  await screen.findByText("UNAVAILABLE:");
  await waitFor(() => expect(screen.queryByText("/stale/.varveio")).toBeNull());
  expect(screen.queryByText("Home folder")).toBeNull();
});

it("reads the home again on every opening, so a visit soon after another still shows it", async () => {
  const sent = serve();
  // The app's client keeps a read fresh for a while; a home read moments ago is still re-read.
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 15_000 } } });
  client.setQueryData(machineKeys.record, { home_path: "/stale/.varveio", own_machine: laptop, default_machine_slug: null, server: { features: [] } });
  renderPage(client);

  await waitFor(() => expect(sent.some((request) => request.url === "/api/v1/record")).toBe(true));
  expect(await screen.findByText("Home folder")).toBeTruthy();
  expect(screen.queryByText("/stale/.varveio")).toBeNull();
});

it("reads the inventories once, even where the client retries other reads", async () => {
  const sent = serve(undefined, { "/api/v1/inventories": 503 });
  renderPage(new QueryClient({ defaultOptions: { queries: { retry: 3, retryDelay: 0 } } }));

  const inventories = await screen.findByRole("region", { name: "Inventories" });
  await within(inventories).findByText(/UNAVAILABLE/);
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(sent.filter((request) => request.url.startsWith("/api/v1/inventories"))).toHaveLength(1);
});

it("says which color scheme is chosen, in words", async () => {
  const user = userEvent.setup();
  serve();
  renderPage();

  const appearance = await screen.findByRole("region", { name: "Appearance" });
  expect(within(appearance).getByText("System")).toBeTruthy();
  await user.click(within(appearance).getByRole("button", { name: "Color scheme: System" }));
  await user.click(within(await screen.findByRole("menu")).getByRole("menuitemradio", { name: "Light" }));
  expect(within(appearance).getByText("Light")).toBeTruthy();
  expect(within(appearance).getByRole("button", { name: "Color scheme: Light" })).toBeTruthy();
});
