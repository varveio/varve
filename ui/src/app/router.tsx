import { createRootRoute, createRoute, createRouter, type RouterHistory } from "@tanstack/react-router";
import { HomePage } from "../location/LocationPage";
import { parseRecordSearch, parseSearch, stringifySearch } from "../navigation";
import { AllInventoriesPage } from "../inventories/AllInventoriesPage";
import { InventoriesPage } from "../inventories/InventoriesPage";
import { AddStoragePage } from "../storage/AddStorage";
import { MachineSetupPage } from "../storage/MachineSetup";
import { SettingsPage } from "../settings/SettingsPage";
import { StoragePage } from "../storage/StoragePage";
import { appPathname, basePath } from "../basePath";
import { App } from "./App";
import { ADD_STORAGE_MOVED, INVENTORIES_MOVED, OldAddress } from "./OldAddress";
import { PageNotFound } from "./PageNotFound";
import { unlessReadOnly } from "./ReadOnlyPage";

/** NotFound sends any unmatched `/s/{name}/…` path to StoragePage, which explains a malformed suffix. */
function NotFound() {
  const pathname = appPathname();
  const match = /^\/s\/([^/]+)\//.exec(pathname);
  if (!match) return <PageNotFound />;

  let slug: string;
  try { slug = decodeURIComponent(match[1]); } catch { return <PageNotFound />; }
  return <StoragePage pathname={pathname} search={{}} slug={slug} />;
}

const rootRoute = createRootRoute({ component: App, notFoundComponent: NotFound });
const homeRoute = createRoute({ getParentRoute: () => rootRoute, path: "/", validateSearch: parseRecordSearch, component: () => <HomePage now={Date.now} search={homeRoute.useSearch()} /> });
// The browser's own pages are outside `/s/`, so no storage slug can name one now. A read-only
// server has no setup, no settings and adds no storage.
const setupRoute = createRoute({ getParentRoute: () => rootRoute, path: "/setup", component: unlessReadOnly(MachineSetupPage) });
const settingsRoute = createRoute({ getParentRoute: () => rootRoute, path: "/settings", component: unlessReadOnly(SettingsPage) });
const addStorageRoute = createRoute({ getParentRoute: () => rootRoute, path: "/add-storage", component: unlessReadOnly(AddStoragePage) });
const allInventoriesRoute = createRoute({ getParentRoute: () => rootRoute, path: "/inventories", component: AllInventoriesPage });
const inventoriesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/inventories/$slug",
  validateSearch: parseRecordSearch,
  component: () => <InventoriesPage search={inventoriesRoute.useSearch()} slug={inventoriesRoute.useParams().slug} />,
});
// Bookmarks of the pages' addresses from before they moved out of `/s/`; these static routes rank
// above `/s/$slug`, and OldAddress opens the storage where one is named like the old word.
const oldAddStorageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/s/new",
  validateSearch: parseRecordSearch,
  component: () => <OldAddress moved={ADD_STORAGE_MOVED} search={oldAddStorageRoute.useSearch()} slug="new" />,
});
const oldAllInventoriesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/s/inventories",
  validateSearch: parseRecordSearch,
  component: () => <OldAddress moved={INVENTORIES_MOVED} search={oldAllInventoriesRoute.useSearch()} slug="inventories" />,
});
const oldInventoriesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/s/inventories/$slug",
  validateSearch: parseRecordSearch,
  component: () => <OldAddress moved={INVENTORIES_MOVED} search={oldInventoriesRoute.useSearch()} slug="inventories" />,
});
const storageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/s/$slug",
  validateSearch: parseRecordSearch,
  component: () => <StoragePage pathname={appPathname()} search={storageRoute.useSearch()} slug={storageRoute.useParams().slug} />,
});
const storagePathRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/s/$slug/$",
  validateSearch: parseRecordSearch,
  component: () => <StoragePage pathname={appPathname()} search={storagePathRoute.useSearch()} slug={storagePathRoute.useParams().slug} />,
});
const routeTree = rootRoute.addChildren([homeRoute, setupRoute, settingsRoute, addStorageRoute, allInventoriesRoute, inventoriesRoute, oldAddStorageRoute, oldAllInventoriesRoute, oldInventoriesRoute, storageRoute, storagePathRoute]);

/**
 * createAppRouter builds the app's router on the browser's history; a test may pass a memory
 * history. Its addresses' parameters are plain text, never JSON. Under a base path the routes keep
 * their own addresses: the router strips the base from the address bar and adds it to each link.
 */
export function createAppRouter(history?: RouterHistory) {
  return createRouter({ basepath: basePath || "/", history, parseSearch, routeTree, stringifySearch, trailingSlash: "preserve" });
}

export const router = createAppRouter();

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
