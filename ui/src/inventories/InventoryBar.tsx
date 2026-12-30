import { useQuery } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { type ReactNode, useEffect, useRef } from "react";
import { activeInventoriesQuery, type Inventory, inventoryQuery, newestInventoriesQuery } from "../api/v1/inventories";
import { usageQuery } from "../api/v1/usage";
import { storageQuery } from "../api/v1/storage";
import type { components } from "../api/v1.gen";
import { AppError } from "../app/App";
import { useCanWrite } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { Badge } from "../components/ui/badge";
import type { StorageResource } from "../explorer/StorageExplorer";
import { overviewPartsQuery } from "../overview/analysis";
import { inventoriesHref, resourceHref } from "../navigation";
import { apparentSizeFact, formatBytes, ON_DISK, type SizeBasis, sizeBasisFor, sizeFacts } from "../paths/metrics";
import { RelativeTime } from "../paths/RelativeTime";
import { ScanProgress } from "./ScanProgress";
import { ActionButton, offeredActions, POLL_INTERVAL, ProgressLine, useInUse, useInventoryActions, useSettlement } from "./InventoryPanel";
import { filesystemSize, inventoryState, isActive, listsFromHere, runningActivity, type StorageKind } from "./model";
import { linkAddress } from "../storage/addresses";
import { locatorPath, storageRef } from "../storage/storageLabels";
import { printablePath } from "../lib/printable";

type MeasuredSpace = components["schemas"]["MeasuredSpace"];

type UsageKind = components["schemas"]["UsageKind"];

/** What each origin says of who made an inventory's listing. */
const originFacts: Record<Inventory["origin"], string> = {
  server: "Server: listed by the server",
  client: "Client: listed and sent by a client",
  imported: "Imported: a listing that existed already",
};

/** What each files_kept says of whose an inventory's files are. */
const filesKeptFacts: Record<Inventory["files_kept"], string> = {
  in_record: "In record: Varve's own files",
  in_place: "In place: Varve only reads them",
};

/** INVENTORY_DETAILS_ID names the inventory's details, which the header line's words control. */
export const INVENTORY_DETAILS_ID = "inventory-chip-details";

/** BarProps names the Filesystem or Bucket whose root page the details and the strip are on. */
type BarProps = { kind: StorageKind; resource: StorageResource };

/**
 * InventoryChipDetails names the inventory in use: the storage's read says which it is, when its
 * listing was published and since when it is in use, and the inventory's own read says the rest.
 * Access shows only for a Bucket's inventory that varve listed. A Filesystem's say the space of
 * its volume as the listing in use measured it. A Bucket's details read the root's Overview, and
 * say when the inventory in use records no storage class for any object; a Filesystem's read the
 * root's with its entries by kind (`kinds`), and count them when that read is of the inventory in
 * use. Where the inventory's files are on the server shows only on a server that writes: a
 * read-only one does not show its paths.
 */
export function InventoryChipDetails({ kind, resource }: BarProps) {
  const basis = sizeBasisFor(kind, resource);
  const canWrite = useCanWrite();
  const storage = useQuery(storageQuery(resource.id));
  const inventoryID = storage.data?.inventory_id ?? undefined;
  const read = useQuery({ ...inventoryQuery(inventoryID ?? ""), enabled: Boolean(inventoryID) });
  const root = useQuery({ ...usageQuery(resource.id, ""), enabled: kind === "bucket" && Boolean(inventoryID) });
  const entries = useQuery({ ...overviewPartsQuery(resource.id, "", ["kinds"]), enabled: kind === "filesystem" && Boolean(inventoryID), retry: false });
  if (!inventoryID) return null;

  // An Overview read from another inventory says nothing of the classes of the one in use.
  const counted = root.data?.inventory_id === inventoryID ? root.data : undefined;
  const unclassified = counted !== undefined && !counted.classes.some((item) => item.storage_class !== null);
  const kinds = entries.data?.inventory_id === inventoryID ? entries.data.kinds : undefined;

  const inventory = read.data;
  const result = inventory?.result ?? null;
  const use = storage.data?.inventory_use ?? null;
  const published = use ? use.published_at : null;
  return <section aria-label="Inventory in use" className="inventory-chip-details" id={INVENTORY_DETAILS_ID}>
    <dl className="inventory-chip-facts">
      <Fact label="Inventory"><code className="inventory-id">{inventoryID}</code></Fact>
      {typeof inventory?.scope_prefix === "string" && <Fact label={kind === "bucket" ? "Prefix" : "Folder"}><code className="inventory-id">{printablePath(inventory.scope_prefix)}</code></Fact>}
      {inventory && <Fact label="Origin">{originFacts[inventory.origin]}</Fact>}
      {inventory && <Fact label="Files kept">{filesKeptFacts[inventory.files_kept]}</Fact>}
      {inventory?.location && canWrite && <Fact label="Location"><code className="inventory-id">{inventory.location}</code></Fact>}
      {published && <Fact label={vocabulary["published"].term}><RelativeTime value={published} /></Fact>}
      {result?.report && <Fact label="Report">{result.report.format} from <RelativeTime value={result.report.reported_at} /></Fact>}
      {result && <Fact label="Current through"><RelativeTime value={result.current_through} /></Fact>}
      {result && <Fact label={kind === "filesystem" ? "Files" : "Objects"}>{result.file_count.toLocaleString()}</Fact>}
      {result && basis === "logical" && <Fact label="Size">{formatBytes(result.size_bytes)}</Fact>}
      {result && basis === "allocated" && <Fact label={ON_DISK}><span title={filesystemSize(result.size_bytes, result.allocated_bytes).title}>{formatBytes(result.allocated_bytes ?? null)}</span></Fact>}
      {kind === "bucket" && inventory?.origin === "server" && <Fact label="Access">{inventory.anonymous ? "Listed without credentials" : "Listed with the credentials found on the server"}</Fact>}
      {use?.space && <Fact label="Volume space"><VolumeSpace mount={mountPath(resource)} space={use.space} /></Fact>}
      {kinds && kinds.length > 0 && <Fact label="Entries">{kindSummary(kinds)}</Fact>}
      {kind === "bucket" && <Fact label="Overview counts">Current files only{unclassified && " · no storage class in this run"}</Fact>}
      {use && <Fact label="In use since"><RelativeTime value={use.put_in_use_at} /></Fact>}
    </dl>
    {storage.error && <p className="meta">This is the inventory last read; checking again failed.</p>}
    {read.isPending && <p className="meta">Loading the inventory's details…</p>}
    {read.error && <AppError error={read.error} />}
    <LocationLink href={inventoriesHref(storageRef(resource), inventoryID)}>All inventories</LocationLink>
  </section>;
}

/** mountPath is the path a Filesystem is registered at, which names the volume holding its root. */
function mountPath(resource: StorageResource) {
  return resource.locator ? locatorPath(resource.locator) : resource.mountedAt?.path;
}

/**
 * VolumeSpace is the space of the volume holding a Filesystem's root, as its listing measured it,
 * named by where the Filesystem is mounted. It is the listing's measurement, not the storage now,
 * and is never summed across Filesystems, which may share one pool.
 */
function VolumeSpace({ mount, space }: { mount: string | undefined; space: MeasuredSpace }) {
  return <>
    {mount && <>Volume mounted at <code>{mount}</code> · </>}
    {formatBytes(space.available_bytes)} available of {formatBytes(space.total_bytes)}
  </>;
}

const KIND_NAMES: Partial<Record<UsageKind["kind"], [string, string]>> = {
  directory: ["directory", "directories"],
  file: ["file", "files"],
  other: ["other entry", "other entries"],
  symlink: ["symlink", "symlinks"],
};

/** kindSummary counts a Filesystem's entries by kind, the files first. */
function kindSummary(kinds: UsageKind[]) {
  const named = kinds.filter((kind) => KIND_NAMES[kind.kind]);
  const ordered = named.sort((left, right) => Number(right.kind === "file") - Number(left.kind === "file"));

  return ordered.map((kind) => `${kind.entry_count.toLocaleString()} ${KIND_NAMES[kind.kind]![kind.entry_count === 1 ? 0 : 1]}`).join(", ");
}

function Fact({ children, label }: { children: ReactNode; label: string }) {
  return <div className="inventory-chip-fact-row"><dt className="facts-label">{label}</dt><dd>{children}</dd></div>;
}

/**
 * attention picks the inventory the strip is about: the live one, else the newest when it
 * ended in trouble (interrupted, failed, or complete with a refused use). A newer inventory
 * supersedes an older one's trouble, so history alone never raises the strip.
 */
export function attention(active: Inventory[] | undefined, newest: Inventory[] | undefined): Inventory | undefined {
  if (active?.[0]) return active[0];

  const latest = newest?.[0];
  if (!latest) return undefined;
  if (latest.status === "interrupted" || latest.status === "failed") return latest;
  if (latest.status === "completed" && latest.use_error) return latest;
  return undefined;
}

/**
 * InventoryStrip is one line under the title row while an inventory of the resource needs
 * attention, with that inventory's actions. It finds live work by status, independently of the
 * newest inventory, so a completed import never hides an older listing still running. It also
 * rereads Files and Overview when the followed inventory settles or another comes into use.
 * Nothing starts, stops or resumes without an explicit press. Storage this server cannot list, a
 * Filesystem on another machine, offers neither Start nor Resume, and a read-only server offers
 * no action.
 */
export function InventoryStrip({ kind, resource }: BarProps) {
  const canWrite = useCanWrite();
  const active = useQuery(activeInventoriesQuery(resource.id));
  const newest = useQuery(newestInventoriesQuery(resource.id, 1));
  const subject = attention(active.data, newest.data);
  const followed = useQuery({
    ...inventoryQuery(subject?.id ?? ""),
    enabled: Boolean(subject),
    initialData: subject,
    initialDataUpdatedAt: subject ? Math.max(active.dataUpdatedAt, newest.dataUpdatedAt) : undefined,
    staleTime: POLL_INTERVAL,
    refetchInterval: (query) => query.state.data && isActive(query.state.data.status) ? POLL_INTERVAL : false,
  });
  const inventory = subject ? followed.data : undefined;
  // The storage's read says which inventory is in use, whatever page of history it is on. It is
  // read again each time the page opens: another inventory may have come into use meanwhile, and
  // nothing else here polls an idle resource.
  const storage = useQuery({ ...storageQuery(resource.id), refetchOnMount: "always" });
  const handleID = storage.data?.inventory_id ?? undefined;
  const listedID = newest.data?.find((item) => item.in_use)?.id;
  // A list read after the storage may report another inventory in use (a listing that completed
  // while the page loaded): the storage is read once more, and the reread follows its answer.
  const rechecked = useRef<string>(undefined);
  const refetchStorage = storage.refetch;
  useEffect(() => {
    if (!listedID || !handleID || listedID === handleID || rechecked.current === listedID) return;
    rechecked.current = listedID;
    void refetchStorage();
  }, [handleID, listedID, refetchStorage]);
  useSettlement(resource.id, inventory);
  useInUse(resource.id, handleID ?? listedID);
  const actions = useInventoryActions(resource.id);
  if (!inventory) return null;

  const state = inventoryState(inventory);
  const offered = offeredActions(state.actions, listsFromHere(kind, resource), canWrite).filter((action) => action !== "browse");
  return <section aria-label="Inventory needing attention" className="inventory-strip">
    <div className="inventory-strip-line inventory-progress">
      {state.status && <Badge variant={state.tone}>{state.status}</Badge>}
      {state.showProgress && (isActive(inventory.status) && inventory.progress
        ? <RunningLine basis={sizeBasisFor(kind, resource)} inventory={inventory} kind={kind} />
        : <ProgressLine basis={sizeBasisFor(kind, resource)} inventory={inventory} kind={kind} />)}
      {(state.shown || state.detail) && <p>{state.shown}{state.shown && state.detail && " "}{state.detail}</p>}
      <div className="inventory-actions">
        {offered.map((action) => <ActionButton action={action} actions={actions} anonymous={inventory.anonymous} browseHref={resourceHref(kind, linkAddress(resource, ""), "")} inventory={inventory} key={action} primary={false} state={state} />)}
        <LocationLink href={inventoriesHref(storageRef(resource), inventory.id)}>Details</LocationLink>
      </div>
    </div>
    {state.stopNote && offered.includes("stop") && <p className="meta" id="inventory-stop-note">Stop {state.stopNote}</p>}
    {actions.error && <AppError error={actions.error} />}
  </section>;
}

/**
 * RunningLine is a running listing's progress in the shared scan style, led by the word the badge
 * uses for what its lister reports doing: entries (a Bucket's objects) and their size so far,
 * space on disk where the storage shows it (`basis`), time since the attempt began to list, and the average rate.
 */
function RunningLine({ basis, inventory, kind }: { basis: SizeBasis; inventory: Inventory; kind: StorageKind }) {
  const progress = inventory.progress!;
  const started = Date.parse(inventory.attempt_started_at ?? inventory.created_at);
  const size = formatBytes(progress.size_bytes);
  const onDisk = formatBytes(progress.allocated_bytes ?? null);
  return <ScanProgress
    entries={progress.entry_count}
    label={runningActivity(inventory)}
    noun={kind === "bucket" ? "objects" : "entries"}
    running
    size={basis === "logical" ? size : onDisk}
    sizeTitle={basis === "allocated" ? sizeFacts(basis, size, onDisk) : undefined}
    phoneFacts={basis === "allocated" ? apparentSizeFact(size) : undefined}
    startedAt={started}
  />;
}
