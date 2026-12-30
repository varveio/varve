import { appPathname } from "../basePath";
import { ChevronsLeft, ChevronsRight, Layers, Monitor, Plus } from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { Link, useRouterState } from "@tanstack/react-router";
import { Fragment, type MouseEvent, useEffect, useRef, useState } from "react";
import { machineListQuery, type Machine } from "../api/v1/machines";
import { isBucket, isRemoteFilesystem, type Storage, storageListQuery } from "../api/v1/storage";
import { useIsRail } from "../lib/use-mobile";
import { ADD_STORAGE_HREF, machineHref, resourceHref, SETTINGS_HREF } from "../navigation";
import { useRecordMachine } from "../storage/machines";
import { Button, buttonVariants } from "../components/ui/button";
import { Sidebar as SidebarFrame, SidebarContent, SidebarFooter, SidebarHeader, SidebarMenu, SidebarMenuButton, SidebarMenuItem, useSidebar } from "../components/ui/sidebar";
import { StorageIcon } from "../components/Icons";
import { useCanWrite } from "./access";
import { ReadOnlyBadge, ServerStatus } from "./ServerStatus";
import { SettingsLink } from "./SettingsLink";
import { DOCS_URL } from "./SiteBars";
import { VarveLogo } from "./VarveLogo";

const COLLAPSED_KEY = "varve.sidebar.collapsed";
// A press on one of these keeps its own focus when it closes the rail's overlay.
const FOCUSABLE = "a[href], button, input, select, textarea, summary, [contenteditable], [tabindex]:not([tabindex='-1'])";

/** useSidebarCollapsed preserves the browser's existing navigation preference. */
export function useSidebarCollapsed() {
  const [collapsed, setCollapsed] = useState(() => {
    try { return window.localStorage.getItem(COLLAPSED_KEY) === "true"; } catch { return false; }
  });
  function update(next: boolean) {
    setCollapsed(next);
    try { window.localStorage.setItem(COLLAPSED_KEY, String(next)); } catch { /* Browser preferences are optional. */ }
  }
  return [collapsed, update] as const;
}

/**
 * Sidebar uses the same resource navigation in the desktop rail and mobile sheet. Add storage and
 * Settings are left out on a read-only server.
 */
export function Sidebar() {
  const location = useRouterState({ select: (state) => state.location });
  const pathname = location.pathname;
  const { state, isMobile, setOpen, setOpenMobile, toggleSidebar } = useSidebar();
  const rail = useIsRail();
  const collapsed = state === "collapsed" && !isMobile;
  const collapseRef = useRef<HTMLButtonElement>(null);
  const expandRef = useRef<HTMLButtonElement>(null);
  const toggled = useRef(false);
  const returnFocus = useRef<"now" | "after-press" | null>(null);
  const storage = useQuery(storageListQuery);
  const machines = useQuery(machineListQuery);
  const own = useRecordMachine();
  // A read-only server adds no storage and has no Settings; until the record's read says this one writes, both wait.
  const canWrite = useCanWrite();
  const storageItems = storage.data ?? [];
  // A Filesystem of a machine is under its machine's page; every other storage is listed itself.
  const groups = [
    { kind: "bucket" as const, label: "Buckets", noun: "bucket", items: storageItems.filter(isBucket) },
    { kind: "filesystem" as const, label: "Other filesystems", noun: "filesystem", items: storageItems.filter(isRemoteFilesystem) },
  ].filter((group) => group.items.length > 0);
  // Until the record's own machine is read, it cannot be put first and marked.
  const entries = own.pending || machines.isPending ? [] : machineEntries(machines.data ?? [], own.machine);
  const activeMachine = addressedMachine(appPathname(), storageItems);

  useEffect(() => { setOpenMobile(false); }, [location.href, setOpenMobile]);

  // In the rail range an expanded sidebar overlays the page, so it closes like a popover and
  // focus returns to Expand, unless an outside press landed on a control of its own.
  useEffect(() => {
    if (!rail || state !== "expanded") return;
    const close = (event: Event) => {
      const keyboard = event instanceof KeyboardEvent;
      const target = event.target as Element | null;
      if (keyboard ? event.key !== "Escape" : target?.closest('[data-slot="sidebar"]')) return;
      returnFocus.current = keyboard ? "now" : target?.closest(FOCUSABLE) ? null : "after-press";
      setOpen(false);
    };
    document.addEventListener("keydown", close);
    document.addEventListener("pointerdown", close);
    return () => { document.removeEventListener("keydown", close); document.removeEventListener("pointerdown", close); };
  }, [rail, state, setOpen]);

  // Each toggle unmounts itself, so focus moves to the one that replaces it.
  useEffect(() => {
    const dismissed = returnFocus.current;
    returnFocus.current = null;
    if (collapsed && dismissed === "now") expandRef.current?.focus();
    // The press focuses what it landed on (the page's main region) after this commit, so Expand takes focus after it.
    if (collapsed && dismissed === "after-press") window.setTimeout(() => expandRef.current?.focus());
    if (!toggled.current) return;

    toggled.current = false;
    (collapsed ? expandRef : collapseRef).current?.focus();
  }, [collapsed]);

  function toggle() {
    toggled.current = true;
    toggleSidebar();
  }

  function closeOnSelection(event: MouseEvent<HTMLAnchorElement>) {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    setOpenMobile(false);
    if (rail) setOpen(false);
  }

  return <SidebarFrame collapsible="icon" aria-label="Sidebar">
      <SidebarHeader className={collapsed ? "resource-logo collapsed" : "resource-logo"}>
        <Link to="/" aria-label="Varve" onClick={closeOnSelection}><VarveLogo markOnly={collapsed} /></Link>
        {!isMobile && !collapsed && <Button ref={collapseRef} variant="ghost" size="icon-sm" aria-label="Collapse sidebar" onClick={toggle}><ChevronsLeft /></Button>}
      </SidebarHeader>
      <SidebarContent>
        <nav aria-label="Record navigation" className="resource-navigation">
          <SidebarMenu>
            <SidebarMenuItem><SidebarMenuButton isActive={pathname === "/"} tooltip="Record" render={<Link to="/" aria-label="Record: all registered paths" onClick={closeOnSelection} />}><Layers /><span>Record</span></SidebarMenuButton></SidebarMenuItem>
          </SidebarMenu>
          {entries.map((entry, index) => <Fragment key={entry.machine.id}>
            {collapsed && index > 0 && <hr aria-hidden className="resource-divider" />}
            <MachineGroup active={activeMachine === entry.machine.id} entry={entry} onClick={closeOnSelection} pathname={pathname} />
          </Fragment>)}
          {groups.map((group, index) => <Fragment key={group.kind}>
            {collapsed && entries.length + index > 0 && <hr aria-hidden className="resource-divider" />}
            <h2 className={collapsed ? "sr-only" : "resource-label"}>{group.label}</h2>
            <SidebarMenu>
              {group.items.map((item) => {
                const name = item.slug ?? item.id;
                const href = resourceHref(group.kind, name, "");
                return <SidebarMenuItem key={item.id}>
                  <StorageLink active={pathname === href || pathname.startsWith(`${href}/`)} collapsed={collapsed} href={href} kind={group.kind} label={`Open ${group.noun} ${name}`} name={name} onClick={closeOnSelection} />
                </SidebarMenuItem>;
              })}
            </SidebarMenu>
          </Fragment>)}
          {(storage.isError || machines.isError) && <p className="meta">Storage could not be loaded.</p>}
          {canWrite && <SidebarMenu className="resource-add">
            <SidebarMenuItem><SidebarMenuButton isActive={pathname === ADD_STORAGE_HREF} tooltip="Add storage" render={<Link to={ADD_STORAGE_HREF} onClick={closeOnSelection} />}><Plus /><span>Add storage</span></SidebarMenuButton></SidebarMenuItem>
          </SidebarMenu>}
        </nav>
      </SidebarContent>
      <SidebarFooter className={collapsed ? "resource-footer collapsed" : "resource-footer flex-wrap"}>
        {/* A line of its own above the address, which it would otherwise shorten. */}
        <ReadOnlyBadge className={collapsed ? "flex" : "flex basis-full"} icon={collapsed} />
        <ServerStatus compact={collapsed} />
        <a className={buttonVariants({ variant: "link", size: "xs" })} data-slot="button"
          href={DOCS_URL} target="_blank" rel="noopener noreferrer">Docs</a>
        {canWrite && <SettingsLink current={pathname === SETTINGS_HREF} onClick={closeOnSelection} />}
        {collapsed && <Button ref={expandRef} variant="ghost" size="icon-sm" aria-label="Expand sidebar" onClick={toggle}><ChevronsRight /></Button>}
      </SidebarFooter>
  </SidebarFrame>;
}

/** MachineEntry is one machine of the record, marked when it is the record's own. */
type MachineEntry = { label: string; machine: Machine; own: boolean };

/** machineEntries lists every machine: the record's own first and marked as this machine, then the others by slug. */
function machineEntries(machines: Machine[], own: Machine | null | undefined): MachineEntry[] {
  return [...machines]
    .sort((left, right) => Number(right.id === own?.id) - Number(left.id === own?.id) || left.slug.localeCompare(right.slug))
    .map((machine) => {
      const isOwn = machine.id === own?.id;
      return { label: isOwn ? `${machine.slug} (the record’s own machine)` : machine.slug, machine, own: isOwn };
    });
}

/**
 * addressedMachine is the machine of the Filesystem a `/s/…` address opens by its slug or ID, or
 * undefined for any other address. A machine's own address is matched by its link.
 */
function addressedMachine(pathname: string, storage: Storage[]) {
  const raw = pathname.startsWith("/s/") ? pathname.split("/")[2] : undefined;
  if (!raw) return undefined;

  let segment: string;
  try { segment = decodeURIComponent(raw); } catch { return undefined; }
  const opened = storage.find((item) => item.slug === segment || item.id === segment.toLowerCase());

  return opened ? opened.filesystem?.machine_id : undefined;
}

/**
 * MachineGroup is one machine, a link to its page with a dot when it is the record's own, and no
 * Filesystem entries: its page is the tree of them all. The entry is current on that page, on any
 * folder on the machine, and on any page of one of its Filesystems (`active`).
 */
function MachineGroup({ active, entry, onClick, pathname }: {
  active: boolean;
  entry: MachineEntry;
  onClick: (event: MouseEvent<HTMLAnchorElement>) => void;
  pathname: string;
}) {
  const href = machineHref(entry.machine.slug);
  const current = active || pathname === href || pathname.startsWith(`${href}/`);

  return <section aria-label={entry.label} className="resource-machine">
    <SidebarMenu><SidebarMenuItem>
      <SidebarMenuButton
        isActive={current}
        tooltip={entry.label}
        render={<Link to={href} aria-label={`Open machine ${entry.label}`} onClick={onClick} />}
      >
        <Monitor /><span>{entry.machine.slug}{entry.own && <span className="resource-own-dot" role="img" aria-label="the record’s own machine" title="The record’s own machine" />}</span>
      </SidebarMenuButton>
    </SidebarMenuItem></SidebarMenu>
  </section>;
}

/**
 * StorageLink names one Bucket, or one Filesystem of no machine, on one line by its slug. The tooltip, the whole name, appears when
 * the rail hides the name or the line shortens it.
 */
function StorageLink({ active, collapsed, href, kind, label, name, onClick }: {
  active: boolean;
  collapsed: boolean;
  href: string;
  kind: "filesystem" | "bucket";
  /** The link's accessible name. */
  label: string;
  name: string;
  onClick: (event: MouseEvent<HTMLAnchorElement>) => void;
}) {
  const text = useRef<HTMLSpanElement>(null);
  const [truncated, setTruncated] = useState(false);
  const measure = () => setTruncated(!!text.current && text.current.scrollWidth > text.current.clientWidth);
  return <SidebarMenuButton
    isActive={active}
    tooltip={{ children: name, hidden: !collapsed && !truncated }}
    onPointerEnter={measure}
    onFocus={measure}
    render={<Link to={href} aria-label={label} onClick={onClick} />}
  >
    <StorageIcon kind={kind} />
    <span ref={text}>{name}</span>
  </SidebarMenuButton>;
}
