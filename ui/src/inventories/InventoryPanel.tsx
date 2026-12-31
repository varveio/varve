import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { activeInventoriesQuery, cancelInventory, createInventory, importListing, type Inventory, inventoryKeys, inventoryQuery, newestInventoriesQuery, resumeInventory } from "../api/v1/inventories";
import { usageKeys } from "../api/v1/usage";
import { pathKeys } from "../api/v1/paths";
import { type Storage, storageKeys, storageQuery, updateStorage } from "../api/v1/storage";
import { AppError } from "../app/App";
import { useCanWrite } from "../app/access";
import { LocationLink } from "../components/LocationLink";
import { Badge } from "../components/ui/badge";
import { Button, buttonVariants } from "../components/ui/button";
import { LabeledInput } from "../components/ui/field";
import { LoadingRegion } from "../components/ui/region";
import { rowKeys } from "../explorer/legacyRows";
import type { StorageResource } from "../explorer/StorageExplorer";
import { recordHref, type RecordSearch, resourceHref } from "../navigation";
import { printablePath } from "../lib/printable";
import { cn } from "../lib/utils";
import { sizeLabel } from "../overview/cost";
import { apparentSizeFact, formatBytes, savedSizeBound, type SizeBasis, sizeBasisFor, sizeFacts } from "../paths/metrics";
import { RelativeTime } from "../paths/RelativeTime";
import { recordKeys } from "../record/reads";
import { defaultInventoryID, inventoryState, isActive, isCommitted, listsFromHere, type InventoryAction, type InventoryState, type StorageKind } from "./model";
import { linkAddress } from "../storage/addresses";
import { ReportImportPanel } from "./ReportImport";
import { scopeAddress, ScopeNote } from "./scope";
import { type ReportRequest, startedReport } from "./startedReports";
import { bucketNoun } from "../storage/storageLabels";

/** POLL_INTERVAL is how often the panel reads an active inventory again. */
export const POLL_INTERVAL = 2_000;

/** RECENT_LIMIT is how many of the newest inventories the panel offers to switch to. */
const RECENT_LIMIT = 5;

type PanelProps = {
  /** The inventories page's URL without its query, which the selected inventory is added to. */
  base: string;
  /** The resource's own page, whose Files the Files action opens. */
  browseHref: string;
  kind: StorageKind;
  resource: StorageResource;
  search: RecordSearch;
};

/**
 * InventoryPanel follows a Filesystem's or a Bucket's inventories: it finds live work again on load with two
 * reads (the active inventories, and the newest few), shows the one the URL names or else the
 * live one or the newest, polls it while it is active, and offers the actions its state allows.
 * Nothing starts, stops or resumes without an explicit press. An inventory of other storage is
 * not shown, followed or acted on here. Which inventory is in use comes from the storage's own
 * read alone, never from an inventory's.
 */
export function InventoryPanel({ base, browseHref, kind, resource, search }: PanelProps) {
  const active = useQuery(activeInventoriesQuery(resource.id));
  const newest = useQuery(newestInventoriesQuery(resource.id, RECENT_LIMIT));
  const listed = [...(active.data ?? []), ...(newest.data ?? [])];
  const selectedID = search.inventory ?? defaultInventoryID(active.data, newest.data);
  const fromList = listed.find((item) => item.id === selectedID);
  const selected = useQuery({
    ...inventoryQuery(selectedID ?? ""),
    enabled: Boolean(selectedID),
    // A listed inventory is fresh: following it needs no third read until it is polled.
    initialData: fromList,
    initialDataUpdatedAt: fromList ? Math.max(active.dataUpdatedAt, newest.dataUpdatedAt) : undefined,
    staleTime: POLL_INTERVAL,
    refetchInterval: (query) => query.state.data && ownInventory(query.state.data, resource) && isActive(query.state.data.status) ? POLL_INTERVAL : false,
  });
  const shown = selected.data && ownInventory(selected.data, resource) ? selected.data : undefined;
  // The storage's own read names the inventory in use, which may be none of the inventories
  // listed here (one older than the newest few). A cached read may predate an inventory put in
  // use elsewhere, so the panel reads the storage again as it opens.
  const storage = useQuery({ ...storageQuery(resource.id), refetchOnMount: "always" });
  const inUse = storage.data?.inventory_id ?? null;

  // Until the storage's read since opening answers, the panel cannot tell "no inventory" from
  // one in use.
  const listFailure = active.error ?? newest.error ?? storage.error;
  const loading = active.isPending || newest.isPending || !storage.isFetchedAfterMount || (selectedID !== undefined && selected.isPending && !selected.error);
  useSettlement(resource.id, shown);
  useInUse(resource.id, loading ? undefined : inUse ?? undefined);

  return <section aria-labelledby="inventory-title" className="inventory-panel">
    {listFailure
      ? <><InventoryHeading state={null} /><AppError error={listFailure} /></>
      : loading
      ? <><InventoryHeading state={null} /><LoadingRegion label="Loading inventories" /></>
      : selected.error
      ? <>
        <InventoryHeading state={null} />
        <AppError error={selected.error} />
        <LocationLink href={recordHref({ ...search, inventory: undefined }, base)}>Show the latest inventory</LocationLink>
      </>
      : selectedID && !shown
      ? <>
        <InventoryHeading state={null} />
        <p>This inventory is of other storage.</p>
        <LocationLink href={recordHref({ ...search, inventory: undefined }, base)}>Show the latest inventory</LocationLink>
      </>
      // Each inventory owns its action feedback; switching to another starts clean.
      : <InventoryBody base={base} browseHref={browseHref} inUse={inUse} inventory={shown ?? null} key={selectedID ?? ""} kind={kind} recent={newest.data ?? []} resource={resource} search={search} storage={storage.data} />}
  </section>;
}

/** ownInventory reports whether an inventory is one of this storage's own. */
function ownInventory(inventory: Inventory, resource: StorageResource) {
  return inventory.storage_id === resource.id;
}

/** asInUse gives an inventory the in-use flag of the storage's read, which the panel's claims follow. */
function asInUse(inventory: Inventory, inUse: string | null): Inventory {
  return { ...inventory, in_use: inventory.id === inUse };
}

/**
 * Seen is the inventory a client last knew in use on a storage. It is `confirmed` once the
 * storage's own read or a settled inventory named it, and not while only a Files read was listed
 * through it.
 */
type Seen = { id: string; confirmed: boolean };

/**
 * inUseSeen remembers, for each query client and storage, the inventory in use when the client
 * last brought its reads of that storage up to date. It outlives the panel, so an inventory put
 * in use while the panel was not shown is noticed when the panel next opens.
 */
const inUseSeen = new WeakMap<QueryClient, Map<string, Seen>>();

function seenFor(queryClient: QueryClient) {
  let seen = inUseSeen.get(queryClient);
  if (!seen) {
    seen = new Map();
    inUseSeen.set(queryClient, seen);
  }

  return seen;
}

/** useSettlement refreshes what reads the attached inventory once the followed inventory settles. */
export function useSettlement(storageID: string, inventory: Inventory | undefined) {
  const queryClient = useQueryClient();
  const previous = useRef<{ id: string; active: boolean }>(undefined);

  useEffect(() => {
    if (!inventory) return;
    const was = previous.current;
    const nowActive = isActive(inventory.status);
    previous.current = { id: inventory.id, active: nowActive };
    if (was?.id !== inventory.id || !was.active || nowActive) return;

    if (inventory.in_use) seenFor(queryClient).set(storageID, { id: inventory.id, confirmed: true });
    void invalidateAfterUse(queryClient, storageID);
  }, [inventory, queryClient, storageID]);
}

/**
 * useInUse rereads what an inventory in use changes when it is not the one this client last saw
 * in use on the storage, including one completed elsewhere. The first inventory seen in use on a
 * storage is only remembered: the page that shows it is reading the storage with it in use, and
 * rereading would cancel those reads and ask again. One a Files read was listed through is
 * reread on its first confirmation even when it is the same inventory: that Files read says
 * nothing of the storage's other reads, such as a root size read before it came into use.
 */
export function useInUse(storageID: string, inventoryID: string | undefined) {
  const queryClient = useQueryClient();

  useEffect(() => {
    if (!inventoryID) return;
    const seen = seenFor(queryClient);
    const previous = seen.get(storageID);
    seen.set(storageID, { id: inventoryID, confirmed: true });
    if (previous && (previous.id !== inventoryID || !previous.confirmed)) void invalidateAfterUse(queryClient, storageID);
  }, [inventoryID, queryClient, storageID]);
}

/**
 * useReadThrough remembers the inventory a read of the storage was listed through when this
 * client has seen none in use there, so a page that opens later rereads what was read before it
 * learns which is in use. It never rereads: a page's cached read may be older than the inventory
 * the client last saw in use.
 */
export function useReadThrough(storageID: string, inventoryID: string | undefined) {
  const queryClient = useQueryClient();

  useEffect(() => {
    if (!inventoryID) return;
    const seen = seenFor(queryClient);
    if (!seen.has(storageID)) seen.set(storageID, { id: inventoryID, confirmed: false });
  }, [inventoryID, queryClient, storageID]);
}

/**
 * invalidateAfterUse rereads what putting an inventory in use on `storageID` changes: every read
 * of inventories, which says which one is in use; the storage's own read and the storage list,
 * which name it; the storage's registered paths and Files levels, which carry its observations;
 * every Overview, since a machine's counts its Filesystems'; the record's lists; and the
 * storage's patterns. A read still in flight may list through the inventory used before,
 * and invalidating alone would reuse it, so it is canceled first. Reads of anything else, such
 * as the record's machines, are left alone.
 */
export function invalidateAfterUse(queryClient: QueryClient, storageID: string) {
  const reads = [
    inventoryKeys.all,
    storageKeys.list,
    storageKeys.one(storageID),
    pathKeys.pathsForStorage(storageID),
    rowKeys.pathsForStorage(storageID),
    rowKeys.levelsForStorage(storageID),
    usageKeys.all,
    recordKeys.all,
    ["patterns", storageID],
  ];

  return Promise.all(reads.map(async (queryKey) => {
    await queryClient.cancelQueries({ queryKey });
    await queryClient.invalidateQueries({ queryKey });
  }));
}

function InventoryHeading({ state }: { state: InventoryState | null }) {
  return <div className="inventory-heading">
    <h2 className="section-title" id="inventory-title">Inventory</h2>
    {state?.status && <Badge variant={state.tone}>{state.status}</Badge>}
  </div>;
}

function InventoryBody({ base, browseHref, inUse, inventory: read, kind, recent: recentReads, resource, search, storage }: PanelProps & { inUse: string | null; inventory: Inventory | null; recent: Inventory[]; storage: Storage | undefined }) {
  const inventory = read && asInUse(read, inUse);
  const recent = recentReads.map((item) => asInUse(item, inUse));
  // The inventory in use when none of the listed inventories accounts for it: one older than
  // those listed. Files and Overview read it all the same.
  const unlisted = inUse && !(inventory?.in_use || recent.some((item) => item.in_use)) ? inUse : undefined;
  const state = !inventory && unlisted ? { ...inventoryState(null), status: "In use", tone: "success" as const } : inventoryState(inventory);
  const canWrite = useCanWrite();
  const canCreate = listsFromHere(kind, resource);
  const offered = offeredActions(state.actions, canCreate, canWrite);
  const router = useRouter();
  const select = (shown: Inventory) => void router.navigate({ href: recordHref({ ...search, inventory: shown.id }, base) });
  const actions = useInventoryActions(resource.id, select);
  const others = recent.filter((item) => item.id !== inventory?.id);
  // Only a Bucket has credentials to list without.
  const offersAnonymous = kind === "bucket" && offered.includes("start");
  // A Bucket recorded as public is always listed without credentials, whatever a request says, so
  // the choice shows that and cannot be changed here. Of any other Bucket, List again keeps the
  // shown inventory's access until the person changes it.
  const recorded = storage?.anonymous === true;
  const [chosen, setChosen] = useState(inventory?.anonymous === true);
  const anonymous = recorded || chosen;

  return <>
    <div className="inventory-title-row">
      <InventoryHeading state={state} />
      <div className="inventory-actions">
        {offersAnonymous && <label className="inventory-access window-choice">
          <input checked={anonymous} disabled={recorded || actions.pending !== null} onChange={(event) => setChosen(event.target.checked)} type="checkbox" />
          <span>List without credentials ({recorded && "recorded as a "}public {bucketNoun(resource.provider)})</span>
        </label>}
        {offered.map((action, index) => <ActionButton action={action} actions={actions} anonymous={offersAnonymous && anonymous} browseHref={browseHref} inventory={inventory} key={action} primary={index === 0} state={state} />)}
      </div>
    </div>

    {!inventory && !unlisted && <p className="secondary">
      This storage has no inventory yet.{offered.includes("start") && ` Start reads the storage to make an inventory for Files and Overview. The listing can omit entries it could not read.`}
    </p>}
    {!inventory && unlisted && <p>
      Files and Overview read the inventory in use.{offered.includes("start") && " Start lists it again; the new inventory replaces this one once it completes, if varve can put it in use."}
    </p>}
    {!canCreate && kind === "bucket" && <p className="meta">This {bucketNoun(resource.provider)} is read by the client that runs a command, so Varve cannot list it from here.{canWrite && " Run varve inventory create to list it."}</p>}
    {!canCreate && kind === "filesystem" && resource.inventorySource === "import_only" && <p className="meta">This external filesystem is import-only, so Varve cannot list it from here.{canWrite && " Run varve inventory import to import a Swath listing."}</p>}
    {!canCreate && kind === "filesystem" && resource.inventorySource === "client" && <p className="meta">This filesystem is read by the client that runs a command, so Varve cannot list it from here.{canWrite && " Run varve inventory create to list it."}</p>}
    {!canCreate && kind === "filesystem" && resource.inventorySource !== "import_only" && resource.inventorySource !== "client" && <p className="meta">This filesystem is on another machine, so Varve cannot list it from here.{canWrite && " Run varve inventory create on that machine to list it there."}</p>}
    {unlisted && <p className="meta inventory-facts">
      {inventory ? "In use instead: " : "In use: "}
      <LocationLink href={recordHref({ ...search, inventory: unlisted }, base)}><code className="inventory-id">{unlisted}</code></LocationLink>
    </p>}
    {state.shown && <p>{state.shown}</p>}
    {inventory && typeof inventory.scope_prefix === "string" && <p>
      This inventory covers only <LocationLink href={resourceHref(kind, linkAddress(resource, inventory.scope_prefix), inventory.scope_prefix)}><code className="inventory-id">{printablePath(scopeAddress(kind, resource, inventory.scope_prefix))}</code></LocationLink>, not the whole {kind === "filesystem" ? "filesystem" : bucketNoun(resource.provider)}.
    </p>}
    {inventory && state.showProgress && <ProgressLine basis={sizeBasisFor(kind, resource)} inventory={inventory} kind={kind} />}
    {inventory?.status === "completed" && <ResultLine basis={sizeBasisFor(kind, resource)} inventory={inventory} kind={kind} />}
    {state.detail && <p className="secondary inventory-detail">{state.detail}</p>}
    {state.stopNote && offered.includes("stop") && <p className="meta" id="inventory-stop-note">Stop {state.stopNote}</p>}
    {inventory && <InventoryFacts inventory={inventory} location={canWrite} />}
    {actions.error && <AppError error={actions.error} />}
    {canWrite && <ReportImportPanel canWrite={canWrite} kind={kind} onStarted={select} resource={resource} storage={storage} />}
    {canWrite && <ImportForm onImported={select} storageID={resource.id} />}
    {others.length > 0 && <RecentInventories base={base} items={recent} search={search} selectedID={inventory?.id} />}
  </>;
}

/**
 * offeredActions are the actions of an inventory's state the page offers: Files always, the
 * others only on a server that writes (`canWrite`), and Start, Resume and Import again only on
 * storage this server lists (`canList`).
 */
export function offeredActions(actions: InventoryAction[], canList: boolean, canWrite: boolean) {
  return actions.filter((action) => action === "browse" || (canWrite && (canList || !["start", "resume", "import"].includes(action))));
}

/**
 * ActionButton renders one offered action. The first committing action is the ink button;
 * Stop and Files are never the committing action, so they stay outlined. Start lists
 * without credentials when `anonymous`.
 */
export function ActionButton({ action, actions, anonymous, browseHref, inventory, primary, state }: {
  action: InventoryAction;
  actions: ReturnType<typeof useInventoryActions>;
  anonymous: boolean;
  browseHref: string;
  inventory: Inventory | null;
  primary: boolean;
  state: InventoryState;
}) {
  const busy = actions.pending !== null;
  const variant = primary ? "default" : "outline";

  switch (action) {
    case "start":
      return <Button disabled={busy} onClick={() => actions.start(anonymous)} variant={variant}>{actions.pending === "start" ? "Starting…" : state.startLabel}</Button>;
    case "import": {
      const report = inventory && startedReport(inventory.id);
      return <Button disabled={busy || !report} onClick={() => report && actions.importAgain(report)} variant={variant}>{actions.pending === "import" ? "Importing…" : "Import again"}</Button>;
    }
    case "stop":
      return <Button aria-describedby={state.stopNote ? "inventory-stop-note" : undefined} disabled={busy} onClick={() => inventory && actions.stop(inventory.id)} variant="outline">{actions.pending === "stop" ? "Stopping…" : "Stop"}</Button>;
    case "resume":
      return <Button disabled={busy} onClick={() => inventory && actions.resume(inventory.id)} variant={variant}>{actions.pending === "resume" ? "Resuming…" : "Resume"}</Button>;
    case "use":
      return <Button disabled={busy} onClick={() => inventory && actions.use(inventory.id)} variant={variant}>{actions.pending === "use" ? "Putting in use…" : state.useLabel}</Button>;
    case "browse":
      // Files navigates, so it is a link drawn as a supporting button.
      return <LocationLink className={cn(buttonVariants({ variant: "outline" }))} data-slot="button" href={recordHref({ view: "files" }, browseHref)}>Files</LocationLink>;
  }
}

/**
 * useInventoryActions runs an inventory's mutations. A response that carries the inventory
 * replaces the followed one at once; `onStarted` is told of a newly started one, a listing or a
 * report import.
 */
export function useInventoryActions(storageID: string, onStarted?: (inventory: Inventory) => void) {
  const queryClient = useQueryClient();
  const relist = () => queryClient.invalidateQueries({ queryKey: inventoryKeys.forStorage(storageID) });

  function follow(inventory: Inventory) {
    queryClient.setQueryData(inventoryKeys.one(inventory.id), inventory);
    void relist();
  }

  const start = useMutation({
    mutationFn: (request: boolean | { report: ReportRequest }) => createInventory(storageID, request),
    onSuccess: ({ inventory }) => {
      follow(inventory);
      onStarted?.(inventory);
    },
    onError: () => void relist(),
  });
  const stop = useMutation({ mutationFn: (id: string) => cancelInventory(id), onSuccess: ({ inventory }) => follow(inventory) });
  const resume = useMutation({ mutationFn: (id: string) => resumeInventory(id), onSuccess: ({ inventory }) => follow(inventory) });
  // Putting an inventory in use rereads every read of the record; a refusal is recorded on the
  // inventory as its use_error, so its reads are reread either way.
  const use = useMutation({
    mutationFn: (id: string) => updateStorage(storageID, { inventory_id: id }),
    onSuccess: (_storage, id) => {
      seenFor(queryClient).set(storageID, { id, confirmed: true });
      void invalidateAfterUse(queryClient, storageID);
    },
    onError: () => void queryClient.invalidateQueries({ queryKey: inventoryKeys.all }),
  });

  const pending = start.isPending ? (typeof start.variables === "boolean" ? "start" : "import") : stop.isPending ? "stop" : resume.isPending ? "resume" : use.isPending ? "use" : null;
  const reset = () => { start.reset(); stop.reset(); resume.reset(); use.reset(); };

  return {
    importAgain: (report: ReportRequest) => { reset(); start.mutate({ report }); },
    error: start.error ?? stop.error ?? resume.error ?? use.error,
    pending,
    resume: (id: string) => { reset(); resume.mutate(id); },
    start: (anonymous: boolean) => { reset(); start.mutate(anonymous); },
    stop: (id: string) => { reset(); stop.mutate(id); },
    use: (id: string) => { reset(); use.mutate(id); },
  };
}

/**
 * ProgressLine is the latest report of an active listing, or of the server's read of one that was committed: a Bucket's objects and their size, or a
 * Filesystem's entries, which include its folders, and the size it shows (`basis`).
 */
export function ProgressLine({ basis, inventory, kind }: { basis: SizeBasis; inventory: Inventory; kind: StorageKind }) {
  const progress = inventory.progress;
  if (!progress) return <p className="secondary">No progress reported yet.</p>;

  return <div className="inventory-progress">
    <span className="inventory-number">{progress.entry_count.toLocaleString()}</span> {entryWord(kind, progress.entry_count)} {isCommitted(inventory) ? "read" : "listed"}
    <> · <span className="inventory-number" title={basis === "allocated" ? sizeFacts(basis, formatBytes(progress.size_bytes), formatBytes(progress.allocated_bytes ?? null)) : undefined}>{basis === "logical" ? formatBytes(progress.size_bytes) : formatBytes(progress.allocated_bytes ?? null)}</span></>
    {basis === "allocated" && <span className="phone-facts"> · {apparentSizeFact(formatBytes(progress.size_bytes))}</span>}
    <span className="meta"> · sampled <RelativeTime value={progress.updated_at} /></span>
  </div>;
}

function entryWord(kind: StorageKind, count: number) {
  if (kind === "bucket") return count === 1 ? "object" : "objects";
  return count === 1 ? "entry" : "entries";
}

/** ResultLine is a completed listing's totals: its files, or a Bucket's objects, and the size the storage shows (`basis`). */
function ResultLine({ basis, inventory, kind }: { basis: SizeBasis; inventory: Inventory; kind: StorageKind }) {
  const result = inventory.result;
  if (!result) return null;

  const bound = savedSizeBound(result);
  const size = sizeLabel(result.size_bytes, bound);
  const onDisk = sizeLabel(result.allocated_bytes ?? null, bound);
  const noun = kind === "bucket" ? ["object", "objects"] : ["file", "files"];
  return <div className="inventory-progress">
    <span className="inventory-number">{result.file_count.toLocaleString()}</span> {noun[result.file_count === 1 ? 0 : 1]}
    <> · <span className="inventory-number" title={sizeFacts(basis, size, onDisk)}>{basis === "logical" ? size : onDisk}</span></>
    {basis === "allocated" && <span className="phone-facts"> · {apparentSizeFact(size)}</span>}
    {result.coverage === "truncated" && " · partial listing"}
    <span className="meta"> · {result.report ? "current" : "observed"} through <RelativeTime value={result.current_through} /></span>
  </div>;
}

/**
 * InventoryFacts names the inventory, who made its listing, where its files are kept, with `location` where they are on the
 * server, whether they are there to read, and its clocks, so a person can find it again in the
 * CLI. An imported inventory shows when it was imported and, where its result records it, when
 * its listing ended, which may be long before.
 */
function InventoryFacts({ inventory, location }: { inventory: Inventory; location: boolean }) {
  // A listing a client made or imported existed before the server read it.
  const committed = inventory.origin !== "server";
  const attempt = inventory.attempt;
  const finished = inventory.finished_at;
  const result = inventory.result;
  // An import's finished_at is when the server had read it; the listing's own end is in its result.
  const listingEnded = committed ? result?.listing_finished_at : undefined;
  const report = result?.report;
  return <p className="meta inventory-facts">
    <code className="inventory-id">{inventory.id}</code>
    <> · {inventory.origin}</>
    <> · kept {inventory.files_kept === "in_place" ? "in place" : "in record"}</>
    {location && inventory.location && <> · <code className="inventory-id">{inventory.location}</code></>}
    {result?.artifact_state && <> · files {result.artifact_state}</>}
    {inventory.anonymous && <> · without credentials</>}
    <> · {committed ? (inventory.origin === "client" ? "committed" : "imported") : "requested"} <RelativeTime value={inventory.created_at} /></>
    {attempt !== null && attempt > 1 && <> · attempt {attempt}</>}
    {!committed && finished && <> · ended <RelativeTime value={finished} /></>}
    {listingEnded && <> · listing ended <RelativeTime value={listingEnded} /></>}
    {report && <> · {report.format} report from <RelativeTime value={report.reported_at} /></>}
  </p>;
}

/**
 * ImportForm imports an existing Swath listing in an object store as one of the resource's
 * inventories, by its address, sent as typed. The server answers before it has read the listing, so
 * `onImported` is told of an inventory to follow, as of a listing that was started. The browser
 * sends no listing in a folder.
 */
function ImportForm({ onImported, storageID }: { onImported(inventory: Inventory): void; storageID: string }) {
  const [location, setLocation] = useState("");
  const queryClient = useQueryClient();
  const add = useMutation({
    mutationFn: () => importListing(storageID, location),
    onSuccess: ({ inventory }) => {
      queryClient.setQueryData(inventoryKeys.one(inventory.id), inventory);
      setLocation("");
      void queryClient.invalidateQueries({ queryKey: inventoryKeys.forStorage(storageID) });
      onImported(inventory);
    },
  });

  return <form aria-labelledby="inventory-import-title" className="inventory-import" noValidate onSubmit={(event) => { event.preventDefault(); if (location) add.mutate(); }}>
    <h3 className="facts-label" id="inventory-import-title">Import an existing inventory</h3>
    <p className="meta">A Swath listing at an <code>s3://</code>, <code>gs://</code> or <code>az://</code> prefix. {vocabulary["import"].sentence} Import one in a folder with <code>varve inventory import</code>.</p>
    <div className="inventory-import-row">
      <LabeledInput autoComplete="off" className="font-mono" label="Dataset location" onChange={(event) => setLocation(event.target.value)} placeholder="s3://example-inventories/archive/2026-11-20/" spellCheck={false} value={location} />
      <Button disabled={add.isPending || !location} type="submit" variant="outline">{add.isPending ? "Importing…" : "Import"}</Button>
    </div>
    {add.error && <AppError error={add.error} />}
  </form>;
}

/** RecentInventories lists the newest inventories; choosing one puts its ID in the page URL. */
function RecentInventories({ base, items, search, selectedID }: { base: string; items: Inventory[]; search: RecordSearch; selectedID?: string }) {
  return <div className="inventory-recent">
    <h3 className="facts-label">Recent inventories</h3>
    <ul>
      {items.map((item) => {
        const word = inventoryState(item).status;
        const current = item.id === selectedID;
        return <li key={item.id}>
          <LocationLink aria-current={current ? "true" : undefined} aria-label={`${word}, ${item.id}${current ? ", shown" : ""}`} className="inventory-recent-link" href={recordHref({ ...search, inventory: item.id }, base)}>
            <span className="inventory-recent-status">{word}</span>
            <code className="inventory-id">{item.id}</code>
          </LocationLink>
          <span className="meta"><RelativeTime value={item.created_at} /></span>
          <ScopeNote inventory={item} />
        </li>;
      })}
    </ul>
  </div>;
}
