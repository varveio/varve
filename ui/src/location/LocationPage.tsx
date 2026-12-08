import { useQuery } from "@tanstack/react-query";
import { LocationLink } from "../components/LocationLink";
import { type ReactNode, useEffect, useState } from "react";
import { useRouter } from "@tanstack/react-router";
import { inventoryQuery } from "../api/v1/inventories";
import { storageListQuery, storageQuery } from "../api/v1/storage";
import { BROWSER_CAPABILITIES } from "../app/capabilities";
import { LoadingRegion } from "../components/ui/region";
import { Skeleton } from "../components/ui/skeleton";
import { pathRecordQuery } from "../explorer/legacyRows";
import { FilesView, LocationDetails, locationSegments, type StorageResource } from "../explorer/StorageExplorer";
import { filesState, inventoriesHref, legacyAddress, overviewState, pathsState, recordHref, resourceHref, tagsToOverview, tagsToPaths, type LocationView, type RecordSearch } from "../navigation";
import { pathSelector } from "../components/PathRowParts";
import { AddTagProvider } from "../paths/addTag";
import type { AttachedRun } from "../paths/Observation";
import { LocationBreadcrumb } from "../paths/LocationBreadcrumb";
import { activeRecordFilterCount } from "../record/model";
import { RecordPage } from "../record/RecordPage";
import { locationWhere } from "./ScopeStrip";
import { scopeCountQuery } from "../record/reads";
import { RecordStorage } from "../record/RecordStorage";
import { MeasureSwitch, StorageOverview } from "../overview/StorageOverview";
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
export function LocationTab({ active, children, href }: { active: boolean; children: ReactNode; href: string }) {
  return <LocationLink aria-current={active ? "page" : undefined} href={href} className="segment">{children}</LocationLink>;
}

/** TabCount is a view tab's count badge, a skeleton of the same width until it is read, so the tabs do not move; its name is set apart, "Registered paths, 1,317". */
export function TabCount({ count }: { count: number | undefined }) {
  return count === undefined ? <Skeleton className="segment-count-skeleton" /> : <span className="segment-count"><span className="visually-hidden">, </span>{count.toLocaleString()}</span>;
}

/**
 * LocationPage renders one location: its breadcrumb, its own registered meaning, and one of
 * three views of what is inside. Registered paths is the searchable flat population; Files
 * walks one level; Overview summarizes the attached run. Files and Overview keep themselves while
 * walking; a Registered paths row opens its own location. A bare location URL opens Registered
 * paths when it asks a query or anything is registered inside, else Files, and then names the
 * view in the URL. The whole record at `/` has only the flat population.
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
  const canOverview = Boolean(location) && capabilities.includes(location?.kind === "filesystem" ? "filesystems.usage" : "buckets.usage");

  // One storage's own read names its inventory in use, which decides what Files lists unasked;
  // the inventory's own read says when its listing ended.
  const storage = useQuery({ ...storageQuery(location?.resource.id ?? ""), enabled: Boolean(location) });
  const inventoryID = storage.data ? storage.data.inventory_id : location?.resource.inventory_id ?? null;
  const hasRun = inventoryID !== null;
  const inventory = useQuery({ ...inventoryQuery(inventoryID ?? ""), enabled: hasRun });
  const listingEnded = inventory.data ? inventory.data.result?.listing_finished_at : undefined;
  const run: AttachedRun | undefined = hasRun && listingEnded ? { publishedAt: listingEnded } : undefined;
  const current = useQuery({ ...pathRecordQuery(location?.resource.id ?? "", location?.relativePath ?? ""), enabled: Boolean(location) });
  // A storage's pinned views are kept on its root, which is `current` on the root's own page.
  const display = useStorageDisplay(location?.relativePath === "" ? location.resource.id : undefined);
  // A record is empty only once its storage list has been read and is empty.
  const storageList = useQuery({ ...storageListQuery, enabled: !location });
  const noStorage = !location && storageList.isSuccess && storageList.data.length === 0;
  // How many paths are registered inside, with no query: the tab's badge, and where a bare URL lands.
  const count = useQuery({ ...scopeCountQuery({ pathPrefix: location?.relativePath, storageIDs: location && [location.resource.id] }), enabled: Boolean(location) });

  // A Filesystem with no inventory has no Overview to show.
  const inventoryKnown = location?.resource.inventory_id !== undefined || storage.isSuccess;
  const overviewShown = canOverview && !(location?.kind === "filesystem" && inventoryKnown && !hasRun);
  const explicit: LocationView | undefined = search.view === "paths" || search.view === "files" || (search.view === "overview" && overviewShown) ? search.view : undefined;
  // A query or a record filter in the URL belongs to Registered paths, a files query alone to the Overview.
  const queried = Boolean(search.q?.trim() || search.group) || activeRecordFilterCount({ ...search, path: undefined, storage: undefined }) > 0;
  const landing: LocationView | undefined = queried ? "paths" : search["o.q"]?.trim() && overviewShown ? "overview" : count.isError ? "files" : count.data === undefined ? undefined : count.data > 0 ? "paths" : "files";
  const view = location ? explicit ?? landing : "paths";
  const pathsSearch = location ? pathsState(search) : { ...search, source: undefined, view: undefined };
  // A resource's root names its inventory in use in its header line, and what needs attention under it.
  const showsInventory = Boolean(location) && location?.relativePath === "" && capabilities.includes("inventories.read");
  const [inventoryDetails, setInventoryDetails] = useState(false);
  const [setup, setSetup] = useState({ held: false, dismissed: false });
  const router = useRouter();
  // A bare address names its view once it is known; an address in an earlier spelling is written
  // anew, once, in the current one.
  const searchStr = router.state.location.searchStr;
  const entry = location && !explicit ? landing : undefined;
  useEffect(() => {
    if (entry || legacyAddress(searchStr)) void router.navigate({ href: recordHref({ ...search, view: entry ?? search.view }, base), replace: true });
  }, [base, entry, router, search, searchStr]);

  // Home has no trail: its one segment would only repeat the Record title beneath it.
  const walking = view === "overview" ? overviewState(search) : view === "paths" ? pathsSearch : filesState(search);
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
    scope={location ? { attributes: current.data?.attributes, base, byID: location.resource.byID, coverage: current.data?.coverage, description: current.data?.description, kind: current.data?.kind, path: location.relativePath, exact: current.data?.exact, observedAt: current.data?.observed_at, registeredAt: current.data?.registered_at, selfRegistered: current.data?.registered ?? false, stats: current.data?.stats, storageID: location.resource.id, tags: current.data?.tags, otherMachine: Boolean(location.resource.machine) } : undefined}
    search={pathsSearch}
    views={location?.relativePath === "" && !search.q && !search.group && (display.settled ? display.views.length > 0 && <ViewsStrip base={base} views={display.views} /> : <Skeleton className="views-strip-skeleton" />)}
    where={location && locationWhere(location.kind, location.resource, location.relativePath)}
  />;

  // A tab keeps the whole search, both queries included, so moving between views and back loses
  // nothing; between Registered paths and the Overview the tag terms are copied across.
  const content = !location ? paths : <div className="flex min-w-0 flex-col gap-3">
    <div className="view-row">
      <nav aria-label="Location views" className="segmented">
        <LocationTab active={view === "paths"} href={recordHref(pathsState(view === "paths" ? search : tagsToPaths(search)), base)}>
          Registered paths
          <TabCount count={count.data} />
        </LocationTab>
        <LocationTab active={view === "files"} href={recordHref({ ...search, view: "files" }, base)}>Files</LocationTab>
        {canOverview && <LocationTab active={view === "overview"} href={recordHref(overviewState(view === "overview" ? search : tagsToOverview(search)), base)}>Overview</LocationTab>}
      </nav>
      <div className="view-row-end">
        {view === "overview" && <MeasureSwitch base={base} relativePath={location.relativePath} search={search} storageID={location.resource.id} />}
        {location.relativePath === "" && <ViewsMenu base={base} query={recordHref({ ...walking, [view === "overview" ? "q" : "o.q"]: undefined }, "").replace(/^\?/, "")} registered={display.registered} storageID={location.resource.id} taken={display.takenSlugs} views={display.views} />}
      </div>
    </div>

    <div className="min-w-0">
      {view === "overview"
        ? <FilesView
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
        : view === "files"
        ? storage.isPending && storage.fetchStatus !== "idle" && location.resource.inventory_id === undefined
          ? <LoadingRegion label="Loading storage">Loading…</LoadingRegion>
          : <FilesView capabilities={capabilities} hasRun={hasRun} kind={location.kind} relativePath={location.relativePath} resource={location.resource} search={search} />
        : paths}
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

/** HomePage is the whole-record location. */
export function HomePage({ now, search }: { now: () => number; search: RecordSearch }) {
  return <LocationPage capabilities={BROWSER_CAPABILITIES} now={now} search={{ ...search, path: undefined, storage: undefined }} />;
}

/** StorageLocationPage is one storage's location. */
export function StorageLocationPage({ location, now, search }: { location: LocationTarget; now: () => number; search: RecordSearch }) {
  return <LocationPage capabilities={BROWSER_CAPABILITIES} location={location} now={now} search={search} />;
}
