import { queryOptions, useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { type InventoryPage, inventoryKeys, listInventories } from "../api/v1/inventories";
import { recordQuery, type RecordInfo } from "../api/v1/machines";
import { AppError, isUnreachable, Unreachable } from "../app/App";
import { COLOR_SCHEME_LABELS, ColorSchemeControl } from "../app/ColorSchemeControl";
import { useColorScheme } from "../app/ColorSchemeProvider";
import { LocationLink } from "../components/LocationLink";
import { CopySelector } from "../components/PathRowParts";
import { InventoriesSummary } from "../inventories/AllInventoriesPage";
import { ALL_INVENTORIES_HREF, SETUP_HREF } from "../navigation";
import { MachineNameLine, useRecordMachineName } from "../storage/MachineName";

/** SETTINGS_INVENTORY_LIMIT bounds the one read whose sizes the inventories line adds up. */
const SETTINGS_INVENTORY_LIMIT = 500;

/**
 * newestInventoriesPageQuery reads the newest inventories of every storage, one page of `limit`,
 * once each time it is shown: a read may settle a listing that has stopped, so a failure is
 * shown, never retried.
 */
const newestInventoriesPageQuery = (limit: number) => queryOptions({
  queryKey: [...inventoryKeys.all, "settings", limit] as const,
  queryFn: ({ signal }) => listInventories({}, limit, undefined, signal),
  retry: false,
  staleTime: 0,
});

/**
 * SettingsPage is `/settings`, about this installation: where the record lives and the
 * machine it is on, the server and its version, varve's inventories, and the color scheme. It sends only
 * reads; reading the inventories may settle a listing that has finished. A server that cannot be
 * reached is said once, for the page, and not under each section.
 */
export function SettingsPage() {
  const record = useQuery({ ...recordQuery, refetchOnMount: "always", staleTime: 0 });
  const inventories = useQuery(newestInventoriesPageQuery(SETTINGS_INVENTORY_LIMIT));
  const unreachable = isUnreachable(record.error) || isUnreachable(inventories.error);

  return <div className="flex min-w-0 flex-col gap-6">
    <h1 className="page-title">Settings</h1>
    {unreachable && <Unreachable />}
    <SettingsSection title="This record">
      <RecordLines record={record} />
    </SettingsSection>
    <SettingsSection title="Inventories">
      <InventoriesLines page={inventories} />
      <p><LocationLink href={SETUP_HREF}>Find this machine's filesystems</LocationLink></p>
    </SettingsSection>
    <SettingsSection title="Appearance">
      <SchemeLine />
    </SettingsSection>
  </div>;
}

/** SettingsSection is one short section: a heading and its lines, on the canvas. */
function SettingsSection({ children, title }: { children: ReactNode; title: string }) {
  return <section aria-label={title} className="flex min-w-0 flex-col gap-2 text-sm">
    <h2 className="section-title">{title}</h2>
    {children}
  </section>;
}

/**
 * RecordLines are the home folder and the machine's name (`getRecord`), the server's address,
 * and its version where the record names the server's build, one line each. A record that cannot
 * be read says why in their place, unless the server was not reached, which the page says.
 */
function RecordLines({ record }: { record: UseQueryResult<RecordInfo> }) {
  const name = useRecordMachineName();
  // A cached home is never shown: only a read made since the page opened, which succeeded.
  // So every opening reads, whatever the cache holds. A read-only server names no home (null).
  const home = record.status === "success" && record.isFetchedAfterMount ? record.data.home_path ?? undefined : undefined;

  return <>
    {record.error && !isUnreachable(record.error) && <AppError error={record.error} />}
    {home !== undefined && <div className="flex min-w-0 flex-wrap items-center gap-x-2" data-settings-line="home">
      <span className="facts-label">Home folder</span>
      <span className="flex min-w-0 items-center gap-1 font-mono text-[13px] break-all">{home}<CopySelector value={home} /></span>
    </div>}
    <MachineNameLine container={false} editable field={name} />
    <div className="flex min-w-0 flex-wrap items-center gap-x-2">
      <span className="facts-label">Server</span>
      <span>{window.location.host}</span>
    </div>
    {record.data?.server?.version && <div className="flex min-w-0 flex-wrap items-center gap-x-2">
      <span className="facts-label">Version</span>
      <span>{record.data.server.name && `${record.data.server.name} `}{record.data.server.version}{record.data.server.api_version && ` · API ${record.data.server.api_version}`}</span>
    </div>}
  </>;
}

/** SchemeLine says which color scheme is chosen, in words, beside the control that changes it. */
function SchemeLine() {
  const { mode } = useColorScheme();
  return <div className="flex items-center gap-2">
    <span className="facts-label">Color scheme</span>
    <span>{COLOR_SCHEME_LABELS[mode]}</span>
    <ColorSchemeControl />
  </div>;
}

/** InventoriesLines count varve's inventories and add up the disk of one read of them, then link to the full list. */
function InventoriesLines({ page }: { page: UseQueryResult<InventoryPage> }) {
  return <>
    {page.error
      ? !isUnreachable(page.error) && <AppError error={page.error} />
      : page.data && <div data-settings-line="inventories">
        {page.data.total === 0
          ? <p className="secondary">No inventories</p>
          : <InventoriesSummary items={page.data.items} partial={`of the newest ${SETTINGS_INVENTORY_LIMIT}`} total={page.data.total} />}
      </div>}
    <p><LocationLink href={ALL_INVENTORIES_HREF}>Every inventory</LocationLink></p>
  </>;
}
