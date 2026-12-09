import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { useQuery } from "@tanstack/react-query";
import { machineListQuery } from "../api/v1/machines";
import { APIFailure, getConnectionState, subscribeToConnection } from "../api/v1/request";
import { storageListQuery } from "../api/v1/storage";
import { appPathname } from "../basePath";
import { LoadingRegion, Notice } from "../components/ui/region";
import { SidebarProvider, SidebarTrigger } from "../components/ui/sidebar";
import { useServerAccess } from "./access";
import { ReadOnlyBadge, ServerStatus } from "./ServerStatus";
import { useIsRail } from "../lib/use-mobile";
import { addressTitle, type StorageLists, storageLists } from "../storage/addresses";
import { useRecordMachine } from "../storage/machines";
import { useFrame } from "./frame";
import { dismissRefusedSave, RefusedSave } from "./RefusedSave";
import { Sidebar, useSidebarCollapsed } from "./Sidebar";
import { SiteFooter, SiteNotice, SiteTopBar } from "./SiteBars";
import { VarveLogo } from "./VarveLogo";

/**
 * AppError renders an API or transport failure in the affected working region, with the
 * server's code and message as sent. `action` names what failed where the region alone does
 * not say, such as a button's press.
 */
export function AppError({ action, error }: { action?: string; error: unknown }) {
  const apiError = error instanceof APIFailure ? { code: error.code, requestID: error.body.request_id } : null;
  const shown = error instanceof Error ? error.message : "Unknown error";
  const message = apiError?.requestID ? `${shown} (request ${apiError.requestID})` : shown;
  const code = apiError?.code ?? "Error";
  return <Notice kind="error"><strong>{action ? `${action} · ${code}` : code}: </strong>{message}</Notice>;
}

/**
 * isUnreachable says that a failure is the server not being reached at all, not an answer it gave:
 * a request the browser could not send, or the browser's bridge answering 502 `UNAVAILABLE` because
 * it could not reach Varve (`ui/proxy-policy.mjs`, `varve ui --server`). Varve's own 503 is an answer.
 */
export function isUnreachable(error: unknown) {
  return error instanceof APIFailure && error.code === "UNAVAILABLE" && (error.status === null || error.status === 502);
}

/** useOffline says that the browser's latest API request did not reach the server. */
export function useOffline() {
  return useSyncExternalStore(subscribeToConnection, getConnectionState) === "offline";
}

/**
 * Unreachable is a page's one error while the server cannot be reached, in place of an error
 * under each of its controls or sections.
 */
export function Unreachable() {
  return <Notice kind="error"><strong>UNAVAILABLE: </strong>The Varve API could not be reached, so this page can neither read nor change the record until it can.</Notice>;
}

/** WRITE_PAGES are the pages a read-only server replaces with ReadOnlyPage (`unlessReadOnly`). */
const WRITE_PAGES = new Set(["/setup", "/settings", "/add-storage"]);

/**
 * titleFor names a page in the browser tab; a path on a machine reads `machine › /path`. On a
 * read-only server a page that would change the record is named as the page that stands in for it.
 */
function titleFor(pathname: string, lists: StorageLists, readOnly: boolean) {
  if (readOnly && WRITE_PAGES.has(pathname)) return "Read-only · Varve";
  if (pathname === "/") return "Record · Varve";
  if (pathname === "/setup") return "This machine's filesystems · Varve";
  if (pathname === "/settings") return "Settings · Varve";
  if (pathname === "/add-storage") return "Add storage · Varve";
  if (pathname === "/inventories" || pathname.startsWith("/inventories/")) return "Inventories · Varve";
  if (!pathname.startsWith("/s/")) return "Varve";

  const title = addressTitle(pathname, lists);
  return title ? `${title} · Varve` : "Storage · Varve";
}

/** useStorageLists reads the lists an address is named from: the record's storage and machines. */
function useStorageLists(): StorageLists {
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const own = useRecordMachine();

  return storageLists(storage.data ?? [], machines.data ?? [], own.machine);
}

/**
 * App supplies one responsive resource shell and restores focus after path navigation. The site
 * file's notice sits above the page and its footer under it. Until the frame is known (useFrame)
 * neither a sidebar nor the page is seen, so no sidebar shows and then goes; the page is there,
 * hidden, so its reads start at once.
 */
export function App() {
  const main = useRef<HTMLElement>(null);
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  // A typed `/s/<root>/` is rewritten without its slash on the page's first change, which is the
  // same page, so focus stays where it is.
  const page = pathname.replace(/(.)\/+$/, "$1");
  // The title reads the same raw address the page does, not the router's decoded one.
  const title = titleFor(appPathname(), useStorageLists(), useServerAccess() === "read-only");
  const [collapsed, setCollapsed] = useSidebarCollapsed();
  // The icon rail is persistent from 600 to 1023 px; expanding it is a transient overlay, not the saved preference.
  const rail = useIsRail();
  const [railOpen, setRailOpen] = useState(false);
  const frame = useFrame();
  const sidebar = frame.kind === "sidebar";

  useEffect(() => { main.current?.focus(); dismissRefusedSave(); }, [page]);
  useEffect(() => { document.title = title; }, [title]);

  return <SidebarProvider open={rail ? railOpen : !collapsed} onOpenChange={(open) => (rail ? setRailOpen(open) : setCollapsed(!open))}>
    {sidebar && <Sidebar />}
    <div className="app-column">
      {sidebar && <header className="mobile-top-bar">
        <SidebarTrigger aria-label="Open resource navigation" />
        <Link to="/" aria-label="Varve"><VarveLogo /></Link>
        <div className="mobile-status gap-2"><ReadOnlyBadge /><ServerStatus compact /></div>
      </header>}
      {sidebar && <SiteNotice />}
      {frame.kind === "only" && <SiteTopBar />}
      {frame.kind === "pending" && <div className="app-main"><LoadingRegion label="Loading" /></div>}
      <main id="main-content" ref={main} tabIndex={-1} className="app-main" hidden={frame.kind === "pending"}><Outlet /></main>
      <SiteFooter />
      <RefusedSave />
    </div>
  </SidebarProvider>;
}
