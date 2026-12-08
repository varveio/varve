import { useQuery } from "@tanstack/react-query";
import { LocationLink } from "../components/LocationLink";
import { type ReactNode, useCallback, useEffect, useState } from "react";
import { useRouter } from "@tanstack/react-router";
import { inventoryQuery } from "../api/v1/inventories";
import { queryPaths } from "../api/v1/query";
import { storageListQuery, storageQuery } from "../api/v1/storage";
import { BROWSER_CAPABILITIES } from "../app/capabilities";
import { LoadingRegion } from "../components/ui/region";
import { pathRecordQuery } from "../explorer/legacyRows";
import { BrowseView, LocationDetails, locationSegments, type StorageResource } from "../explorer/StorageExplorer";
import { browseState, chosenView, inventoriesHref, rememberChosenView, overviewState, pathsState, recordHref, resourceHref, type LocationView, type RecordSearch } from "../navigation";
import { pathSelector } from "../components/PathRowParts";
import { AddTagProvider } from "../paths/addTag";
import type { AttachedRun } from "../paths/Observation";
import { LocationBreadcrumb } from "../paths/LocationBreadcrumb";
import { activeRecordFilterCount } from "../record/model";
import { RecordPage } from "../record/RecordPage";
import { RecordStorage } from "../record/RecordStorage";
import { MeasureSwitch, StorageOverview } from "../overview/StorageOverview";
import { FilePatternsPanel } from "../overview/FilePatternsPanel";
import { INVENTORY_DETAILS_ID, InventoryChipDetails, InventoryStrip } from "../inventories/InventoryBar";
import { MachineSetup } from "../storage/MachineSetup";
import { linkAddress, rowAddress } from "../storage/addresses";
import { storageRef } from "../storage/storageLabels";
import { useStorageDisplay } from "../views/model";
import { ViewsMenu, ViewsStrip } from "../views/Views";

/** LocationTarget addresses one storage resource and a canonical path inside it. */
export type LocationTarget = {
  kind: "filesystem" | "bucket";
  relativePath: string;
  resource: StorageResource;
};

/** LocationTab is one segment of a page's view control, a link that names its view. */
export function LocationTab({ active, children, href, onChoose }: {
  active: boolean;
  children: ReactNode;
  href: string;
  /** Called when the person picks this view, which is what a bare location URL later opens. */
  onChoose?(): void;
}) {
  return <LocationLink aria-current={active ? "page" : undefined} href={href} className="segment" onClick={onChoose}>{children}</LocationLink>;
}

/**
 * LocationPage renders one location: its breadcrumb, its own registered meaning, and one
 * of three views of what is inside. Browse, the default, walks one level; Registered paths
 * is the searchable flat population; Overview summarizes the attached run. Browse and
 * Overview keep themselves while walking; a Registered paths row opens its place in Browse.
 * A bare location URL opens the view the person last chose with the view control, or Browse
 * when that view has nothing to show here, and then names the view in the URL. The whole
 * record at `/` has only the flat population.
 */
export function LocationPage({ capabilities, location, now, search }: {
  capabilities: string[];
  location?: LocationTarget;
  now: () => number;
  search: RecordSearch;
}) {
  // A page reached by its storage's ID keeps that ID in its own address; any other page uses the
  // address that leads back to this row.
  const address = location && linkAddress(location.resource, location.relativePath);
  const base = location ? resourceHref(location.kind, address!, location.relativePath) : "/";
  const canBrowse = Boolean(location);
  const canOverview = Boolean(location) && capabilities.includes(location?.kind === "filesystem" ? "filesystems.usage" : "buckets.usage");
  // A search or record filter in the URL belongs to Registered paths, whatever the view says.
  const queried = Boolean(search.q?.trim() || search.group) || activeRecordFilterCount({ ...search, path: undefined, storage: undefined }) > 0;
  const explicit: LocationView | undefined = !location
    ? undefined
    : search.view === "overview" && canOverview
    ? "overview"
    : search.view === "paths" || queried || !canBrowse ? "paths" : search.view ? "browse" : undefined;

  // One storage's own read names its inventory in use, which decides what Browse lists unasked;
  // the inventory's own read says when its listing ended.
  const storage = useQuery({ ...storageQuery(location?.resource.id ?? ""), enabled: Boolean(location) });
  const inventoryID = storage.data ? storage.data.inventory_id : location?.resource.inventory_id ?? null;
  const hasRun = inventoryID !== null;
  const inventory = useQuery({ ...inventoryQuery(inventoryID ?? ""), enabled: hasRun });
  const listingEnded = inventory.data ? inventory.data.result?.listing_finished_at : undefined;
  const run: AttachedRun | undefined = hasRun && listingEnded ? { publishedAt: listingEnded } : undefined;
  const current = useQuery({ ...pathRecordQuery(location?.resource.id ?? "", location?.relativePath ?? ""), enabled: canBrowse });
  // A storage's pinned views are kept on its root, which is `current` on the root's own page.
  const display = useStorageDisplay(location?.relativePath === "" ? location.resource.id : undefined);
  // A storage's root with pinned views opens on the Overview, which lists them, unless the person
  // chose a view for this storage; it waits for the root's read to know.
  const ownChoice = location && explicit === undefined ? chosenView(location.resource.id, false) : undefined;
  const viewsUnknown = location?.relativePath === "" && ownChoice === undefined && !display.settled;
  const chosen = ownChoice ?? (location?.relativePath === "" && canOverview && display.views.length > 0 ? "overview" : location && explicit === undefined ? chosenView(location.resource.id) : undefined);
  // A record is empty only once its storage list has been read and is empty.
  const storageList = useQuery({ ...storageListQuery, enabled: !location });
  const noStorage = !location && storageList.isSuccess && storageList.data.length === 0;

  const pathsSearch = location ? pathsState(search) : { ...search, source: undefined, view: undefined };
  const countKey = recordHref({ ...pathsSearch, view: undefined }, base);
  const [population, setPopulation] = useState<{ key: string; count: number | undefined }>();
  // Another view keeps the count the registered list last reported; opened directly, it asks
  // the record how many registered paths are at or under the location.
  const reported = population?.key === countKey ? population.count : undefined;
  // A location's count leaves out its own row, so it needs a definite answer about that row:
  // a failed exact read is not evidence that the location is unregistered.
  const selfKnown = !location || current.isSuccess;
  // A bare URL follows the chosen view only once that view is known to have something here.
  const entering = Boolean(location) && explicit === undefined;
  const wanted = entering ? chosen ?? "browse" : undefined;
  const elsewhere = explicit === "browse" || explicit === "overview" || wanted === "paths";
  const countQuery = useQuery({
    ...locationCountQuery(location?.resource.id ?? "", location?.relativePath ?? ""),
    enabled: Boolean(location) && elsewhere && reported === undefined && selfKnown,
  });
  // The location's own row is in the server's total, but not in its list.
  const fetchedCount = countQuery.data ? Math.max(0, countQuery.data.total - (location && current.data?.registered ? 1 : 0)) : undefined;
  const populationCount = selfKnown ? reported ?? (elsewhere ? fetchedCount : undefined) : undefined;
  const updatePopulationCount = useCallback((count: number | undefined) => {
    setPopulation({ key: countKey, count });
  }, [countKey]);

  // Nothing to show, or no definite answer, opens Browse; the chosen view is left as it was.
  const entry: LocationView | undefined = !entering || viewsUnknown
    ? undefined
    : wanted === "overview"
    ? !canOverview || storage.isError || (storage.isSuccess && !hasRun) ? "browse" : hasRun ? "overview" : storage.fetchStatus === "idle" ? "browse" : undefined
    : wanted === "paths"
    ? countQuery.isError || current.isError ? "browse" : fetchedCount === undefined ? undefined : fetchedCount > 0 ? "paths" : "browse"
    : "browse";
  const requested = explicit ?? entry;
  const inventoryKnown = location?.resource.inventory_id !== undefined || storage.isSuccess;
  const view = requested === "overview" && location?.kind === "filesystem" && inventoryKnown && !hasRun ? "browse" : requested;
  // A resource's root names its inventory in use in its header line, and what needs attention under it.
  const showsInventory = Boolean(location) && location?.relativePath === "" && capabilities.includes("inventories.read");
  const [inventoryDetails, setInventoryDetails] = useState(false);
  const [setup, setSetup] = useState({ held: false, dismissed: false });
  const router = useRouter();
  useEffect(() => {
    if (entering && entry) void router.navigate({ href: recordHref({ ...search, view: entry }, base), replace: true });
  }, [base, entering, entry, router, search]);

  // Home has no trail: its one segment would only repeat the Record title beneath it.
  const walking = view === "overview" ? overviewState(search) : view === "paths" ? pathsSearch : browseState(search);
  const breadcrumb = location
    ? <LocationBreadcrumb
      copyValue={pathSelector(location.kind, rowAddress(location.resource, location.relativePath), location.relativePath, location.resource.id)}
      segments={locationSegments(location.kind, location.resource, location.relativePath, walking)}
    />
    : null;

  // From the first Scan the proposal holds the home, so the record's reads refetching during
  // the scan cannot replace it, until the person opens the record from its result. That
  // choice holds while the home stays open, even when nothing was added. Standing in for the
  // empty home, it is the guided first run.
  if (!location && capabilities.includes("machine.mounts") && !setup.dismissed && (noStorage || setup.held)) {
    return <MachineSetup onScanStart={() => setSetup({ held: true, dismissed: false })} onShowRecord={() => setSetup({ held: false, dismissed: true })} welcome />;
  }

  if (noStorage) {
    return <>
      {breadcrumb}
      {!location && <RecordStorage />}
      <RecordPage now={now} search={pathsSearch} />
    </>;
  }

  const paths = <RecordPage
    now={now}
    onPopulationCountChange={updatePopulationCount}
    scope={location ? { attributes: current.data?.attributes, base, byID: location.resource.byID, coverage: current.data?.coverage, description: current.data?.description, kind: current.data?.kind, path: location.relativePath, exact: current.data?.exact, observedAt: current.data?.observed_at, registeredAt: current.data?.registered_at, selfRegistered: current.data?.registered ?? false, stats: current.data?.stats, storageID: location.resource.id, tags: current.data?.tags, otherMachine: Boolean(location.resource.machine) } : undefined}
    search={pathsSearch}
  />;

  // Switching views starts the other view clean: each view's state is its own.
  const content = !location ? paths : <div className="flex min-w-0 flex-col gap-3">
    <div className="view-row">
      <nav aria-label="Location views" className="segmented">
        {canBrowse && <LocationTab active={view === "browse"} href={recordHref({ inventory: search.inventory, view: "browse" }, base)} onChoose={() => rememberChosenView(location.resource.id, "browse")}>Browse</LocationTab>}
        <LocationTab active={view === "paths"} href={recordHref({ inventory: search.inventory, view: "paths" }, base)} onChoose={() => rememberChosenView(location.resource.id, "paths")}>
          Registered paths
          {populationCount !== undefined && <span className="segment-count">{populationCount.toLocaleString()}</span>}
        </LocationTab>
        {canOverview && <LocationTab active={view === "overview"} href={recordHref({ inventory: search.inventory, view: "overview" }, base)} onChoose={() => rememberChosenView(location.resource.id, "overview")}>Overview</LocationTab>}
      </nav>
      <div className="view-row-end">
        {view === "overview" && <MeasureSwitch base={base} relativePath={location.relativePath} search={search} storageID={location.resource.id} />}
        {location.relativePath === "" && <ViewsMenu base={base} query={recordHref(walking, "").replace(/^\?/, "")} registered={display.registered} storageID={location.resource.id} taken={display.takenSlugs} views={display.views} />}
      </div>
    </div>

    <div className="min-w-0">
      {view === "overview" && location.relativePath === "" && display.views.length > 0 && <ViewsStrip base={base} views={display.views} />}
      {view === "overview"
        ? <BrowseView
          {...location}
          capabilities={capabilities}
          hasRun={hasRun}
          search={search}
          inventoryView={(controls, noInventory) => location.kind === "bucket"
            ? <StorageOverview {...location} controls={controls} search={search} sectionLabel="Overview" showPatterns={hasRun} />
            : <StorageOverview {...location} controls={controls} noInventory={noInventory} search={search} showPatterns={hasRun} />}
        />
        : view === undefined
        ? <LoadingRegion label="Opening">Loading…</LoadingRegion>
        : view === "browse"
        ? storage.isPending && storage.fetchStatus !== "idle" && location.resource.inventory_id === undefined
          ? <LoadingRegion label="Loading storage">Loading…</LoadingRegion>
          : <BrowseView capabilities={capabilities} hasRun={hasRun} kind={location.kind} relativePath={location.relativePath} resource={location.resource} search={search} />
        : paths}
      {hasRun && view !== "overview" && <FilePatternsPanel key={location.kind === "filesystem" ? JSON.stringify([location.resource.id, location.relativePath, view]) : view} kind={location.kind} overview={false} relativePath={location.relativePath} resource={location.resource} search={search} />}
    </div>
  </div>;

  return <AddTagProvider>
    {breadcrumb}
    <div className="flex min-w-0 flex-col gap-5">
      {location
        ? <LocationDetails
          below={showsInventory && <>
            {inventoryDetails && <InventoryChipDetails canOverview={canOverview} kind={location.kind} resource={location.resource} />}
            <InventoryStrip capabilities={capabilities} kind={location.kind} resource={location.resource} />
          </>}
          capabilities={capabilities}
          kind={location.kind}
          inventoriesHref={showsInventory ? inventoriesHref(storageRef(location.resource)) : undefined}
          listing={showsInventory && run ? { controls: INVENTORY_DETAILS_ID, expanded: inventoryDetails, onToggle: () => setInventoryDetails((shown) => !shown) } : undefined}
          overview={view === "overview" ? search : undefined}
          relativePath={location.relativePath}
          resource={location.resource}
          run={run}
          // A machine and a path name what is there now; the ID keeps naming this row. An ID
          // address is never redirected, so the stable link lands and stays on it.
          stableHref={typeof address === "string" ? undefined : resourceHref(location.kind, location.resource.id, location.relativePath)}
        />
        : <div>
          <h1 className="page-title">Record</h1>
          <p className="secondary text-sm">Every registered path, across all configured storage.</p>
        </div>}
      {!location && <RecordStorage />}
      {content}
    </div>
  </AddTagProvider>;
}

/**
 * locationCountQuery counts the registered paths at or under a location (`queryPaths`); the total
 * of a one-path page is the count. It is keyed under the record's reads, which every
 * registration marks stale.
 */
function locationCountQuery(storageID: string, path: string) {
  return {
    queryKey: ["record", "location-count", storageID, path] as const,
    queryFn: ({ signal }: { signal: AbortSignal }) => queryPaths({ filter: { storage_ids: [storageID], under_path: path || undefined }, limit: 1 }, signal),
  };
}

/** HomePage is the whole-record location. */
export function HomePage({ now, search }: { now: () => number; search: RecordSearch }) {
  return <LocationPage capabilities={BROWSER_CAPABILITIES} now={now} search={{ ...search, path: undefined, storage: undefined }} />;
}

/** StorageLocationPage is one storage's location. */
export function StorageLocationPage({ location, now, search }: { location: LocationTarget; now: () => number; search: RecordSearch }) {
  return <LocationPage capabilities={BROWSER_CAPABILITIES} location={location} now={now} search={search} />;
}
