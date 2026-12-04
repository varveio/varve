import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useRouter } from "@tanstack/react-router";
import { useEffect } from "react";
import { type Machine, machineListQuery, machineQuery } from "../api/v1/machines";
import { APIFailure, lookupHandle } from "../api/v1/request";
import { type Storage, storageListQuery, storageQuery, storageSettings } from "../api/v1/storage";
import { machineHref, machinePathname, parseBucketPathname, parseMachinePathname, parseStoragePathname, StoragePathURLParseError, type RecordSearch, resourceHref } from "../navigation";
import { AppError } from "../app/App";
import { StorageNotFound } from "../explorer/StorageExplorer";
import { StorageLocationPage } from "../location/LocationPage";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { LoadingRegion, Notice } from "../components/ui/region";
import { resolveMachinePath } from "./addresses";
import { InventoryRetentionNote } from "./InventoryRetentionNote";
import { MachinePage } from "./MachinePage";
import { machineFilesystems, storageResource, useRecordMachine } from "./machines";
import { MarkerNotice } from "./marker";

/** failedWith reports whether a read failed with one of the contract's codes. */
function failedWith(error: unknown, code: string) {
  return error instanceof APIFailure && error.code === code;
}

/**
 * StoragePage resolves `/s/{segment}[/…]` by typed ID or by slug. Machines and storage share
 * a slug namespace, so a machine in the cached list can be opened directly. Other slugs look up
 * storage first, then a machine if the storage is missing.
 * A storage's kind picks how the path suffix is read; on a machine the suffix
 * is an absolute path: `/` is the machine's page, and any other path opens in the Filesystem of
 * that machine whose path is the deepest that contains it.
 */
export function StoragePage({ search, slug, pathname }: { search: RecordSearch; slug: string; pathname: string }) {
  // A segment each lookup cannot name is not asked for: a slug may name either, an ID only its own type.
  const storageHandle = lookupHandle("storage", slug);
  const machineHandle = lookupHandle("machine", slug);
  const sharedSlug = storageHandle !== null && machineHandle !== null;
  const queryClient = useQueryClient();
  const listedMachine = sharedSlug ? queryClient.getQueryData(machineListQuery.queryKey)?.find((item) => item.slug === slug) : undefined;
  const storage = useQuery({ ...storageQuery(storageHandle ?? ""), enabled: storageHandle !== null && !listedMachine });
  const noStorage = storageHandle === null || failedWith(storage.error, "STORAGE_NOT_FOUND");
  const machine = useQuery({ ...machineQuery(machineHandle ?? ""), enabled: machineHandle !== null && noStorage && !listedMachine });

  if (storageHandle === null && machineHandle === null) return <StorageNotFound slug={slug} />;
  if (listedMachine) return <MachinePath machine={listedMachine} pathname={pathname} search={search} segment={slug} />;
  if (!noStorage) {
    if (storage.isPending) return <LoadingRegion label="Loading storage" />;
    if (storage.error) return <AppError error={storage.error} />;
    return <StorageAt pathname={pathname} search={search} segment={slug} storage={storage.data} />;
  }

  if (!machine.isEnabled || failedWith(machine.error, "MACHINE_NOT_FOUND")) return <StorageNotFound slug={slug} />;
  if (machine.isPending) return <LoadingRegion label="Loading storage" />;
  if (machine.error) return <AppError error={machine.error} />;

  return <MachinePath machine={machine.data} pathname={pathname} search={search} segment={slug} />;
}

/**
 * StorageAt is one Filesystem's or Bucket's location. A Filesystem waits for the machines, which
 * name its own and say whether it is the record's, and for the storage list, whose other
 * Filesystems of that machine are the volumes met inside it.
 */
function StorageAt({ pathname, search, segment, storage }: { pathname: string; search: RecordSearch; segment: string; storage: Storage }) {
  const filesystem = storage.kind === "filesystem";
  const machines = useQuery({ ...machineListQuery, enabled: filesystem });
  const list = useQuery({ ...storageListQuery, enabled: filesystem });
  const own = useRecordMachine();
  if (filesystem && (machines.isPending || list.isPending || own.pending)) return <LoadingRegion label="Loading storage" />;

  let relativePath: string;
  try {
    relativePath = filesystem ? parseStoragePathname(pathname, segment) : parseBucketPathname(pathname, segment);
  } catch (error) {
    if (!(error instanceof StoragePathURLParseError)) throw error;
    return <MalformedPath message={error.message} slug={segment} />;
  }

  // A page reached by an ID keeps linking by it, so that address is never redirected.
  const byID = segment.toLowerCase() === storage.id;
  const parent = machines.data?.find((machine) => machine.id === storageSettings(storage, "filesystem")?.machine_id);
  const filesystems = parent && list.data ? machineFilesystems(list.data, parent) : undefined;
  const location = { kind: storage.kind, relativePath, resource: { ...storageResource(storage, machines.data ?? [], own.machine, own.features), byID, filesystems } };
  // A Filesystem's path is normalized; a Bucket's key is literal, so its address stays as it is.
  return <>
    {filesystem && <NormalizedAddress canonical={resourceHref("filesystem", segment, relativePath)} pathname={pathname} />}
    {filesystem && relativePath === "" && <MarkerNotice id={storage.id} />}
    {relativePath === "" && <InventoryRetentionNote storage={storage} />}
    <StorageLocationPage location={location} now={Date.now} search={search} />
  </>;
}

/**
 * NormalizedAddress puts a Filesystem or machine page's normalized address in the address bar in
 * place of the one it was opened by, so the address shown is the path the page reads and writes.
 */
function NormalizedAddress({ canonical, pathname }: { canonical: string; pathname: string }) {
  if (canonical === pathname) return null;
  return <ReplaceAddress href={canonical} />;
}

function ReplaceAddress({ href }: { href: string }) {
  const router = useRouter();
  useEffect(() => {
    void router.navigate({ href: `${href}${window.location.search}${window.location.hash}`, replace: true });
  }, [href, router]);

  return null;
}

/**
 * MachinePath opens an absolute path on a machine: `/` is the machine's page; any other path opens
 * in the Filesystem of the machine that contains it, or the page says that none of them does.
 */
function MachinePath({ machine, pathname, search, segment }: { machine: Machine; pathname: string; search: RecordSearch; segment: string }) {
  const storage = useQuery(storageListQuery);
  const own = useRecordMachine();

  let path: string;
  try {
    path = parseMachinePathname(pathname, segment);
  } catch (error) {
    if (!(error instanceof StoragePathURLParseError)) throw error;
    return <MalformedPath message={error.message} slug={segment} />;
  }

  const normalized = <NormalizedAddress canonical={machinePathname(segment, path)} pathname={pathname} />;
  const found = storage.data && resolveMachinePath(machineFilesystems(storage.data, machine), machine.slug, path);
  const opened = found ? storage.data?.find((item) => item.id === found.filesystem.id) : undefined;
  if (path === "/") return <>{normalized}{opened && <MarkerNotice id={opened.id} />}<MachinePage machine={machine} /></>;

  if (storage.isPending || own.pending) return <LoadingRegion label="Loading storage" />;
  if (storage.error) return <AppError error={storage.error} />;
  if (!found || !opened) return <>{normalized}<NoFilesystemAt machine={machine.slug} path={path} /></>;

  const location = { kind: "filesystem" as const, relativePath: found.relativePath, resource: { ...storageResource(opened, [machine], own.machine, own.features), filesystems: machineFilesystems(storage.data, machine) } };
  return <>
    {normalized}
    {found.relativePath === "" && <MarkerNotice id={opened.id} />}
    {found.relativePath === "" && <InventoryRetentionNote storage={opened} />}
    <StorageLocationPage location={location} now={Date.now} search={search} />
  </>;
}

/** NoFilesystemAt says that no Filesystem of a machine contains a path, and offers the machine's page. */
function NoFilesystemAt({ machine, path }: { machine: string; path: string }) {
  return <div aria-label={`No filesystem on ${machine} contains ${path}`} role="group" className="panel empty-region">
    <h2>No filesystem on {machine} contains <code>{path}</code></h2>
    <Button nativeButton={false} render={<LocationLink href={machineHref(machine)} />}>Open {machine}</Button>
    <p className="meta">Its page lists the filesystems added on it.</p>
  </div>;
}

function MalformedPath({ message, slug }: { message: string; slug: string }) {
  const shown = message.replaceAll("Filesystem", "folder").replaceAll("Bucket", "bucket");

  return <div className="flex flex-col items-start gap-3">
    <h1 className="page-title">Malformed path</h1>
    <Notice aria-label={message} kind="warning"><span aria-hidden>{shown}</span></Notice>
    <Link aria-label="Back to storage root" to="/s/$slug" params={{ slug }}><span aria-hidden>Back to root</span></Link>
  </div>;
}
