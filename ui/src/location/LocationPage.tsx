import { useQuery } from "@tanstack/react-query";
import { RotateCcw } from "lucide-react";
import { LocationLink } from "../components/LocationLink";
import { type ReactNode, useEffect, useId, useState } from "react";
import { useRouter } from "@tanstack/react-router";
import { inventoryQuery } from "../api/v1/inventories";
import { storageListQuery, storageQuery } from "../api/v1/storage";
import { useCanEdit, useCanWrite } from "../app/access";
import { buttonVariants } from "../components/ui/button";
import { LoadingRegion } from "../components/ui/region";
import { Skeleton } from "../components/ui/skeleton";
import { pathRecordQuery } from "../explorer/legacyRows";
import { FilesView, LocationDetails, locationSegments, type StorageResource } from "../explorer/StorageExplorer";
import { filesState, inventoriesHref, overviewState, pathsState, recordHref, resourceHref, tagsToOverview, tagsToPaths, type LocationView, type RecordSearch } from "../navigation";
import { pathSelector } from "../components/PathRowParts";
import { AddTagProvider } from "../paths/addTag";
import type { AttachedRun } from "../paths/Observation";
import { LocationBreadcrumb } from "../paths/LocationBreadcrumb";
import { defaultMeasure, parseMeasure } from "../record/group";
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
import { AboutPath, useAboutSide } from "./AboutPath";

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

/**
 * ResetView leads to the page's bare address, which keeps only what the page is about: its path,
 * and the inventory chosen for it. That address opens the view a page opens with. Where the row
 * is narrow and holds a measure as well, as the Overview's does, its words are left to its name
 * and its title (`wordsMayHide`), so the tabs keep one line.
 */
function ResetView({ href, wordsMayHide }: { href: string; wordsMayHide: boolean }) {
  return <LocationLink className={buttonVariants({ className: "filter-select-trigger", variant: "ghost" })} href={href} title={wordsMayHide ? "Reset view" : undefined}><RotateCcw aria-hidden /><span className="reset-view-label">Reset view</span></LocationLink>;
}

/**
 * viewChoices are the parts of an address the view it shows reads, each as written where it is
 * not the view's default: Files reads its order alone; the Overview its query, timeline unit and
 * measure; Registered paths its query, order, columns, value row, Nested and grouping, and a
 * grouping's measure, whose default is size where an inventory counts the storage's files.
 */
function viewChoices(search: RecordSearch, view: LocationView, storageFigures: boolean): (string | undefined)[] {
  if (view === "files") return [search.sort];
  if (view === "overview") return [search["o.q"], search["o.res"], search.measure === "files" || search.measure === "cost" ? search.measure : undefined];
  const measure = parseMeasure(search.measure);
  const groupMeasure = search.group && measure && measure.kind !== defaultMeasure(storageFigures) ? search.measure : undefined;
  return [search.q, search.sort, search.cols, search.row, search.nest, search.group, search.group && search.across, groupMeasure];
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
 * view in the URL. The whole record at `/` has only the flat population. A registered path's
 * own record, About, comes before the views, beside them where the page is wide enough; a
 * registered file has nothing inside it, so its page is About alone.
 */
export function LocationPage({ location, now, search }: {
  location?: LocationTarget;
  now: () => number;
  search: RecordSearch;
}) {
  // A page reached by its storage's ID keeps that ID in its own address; any other page uses the
  // address that leads back to this row.
  const address = location && linkAddress(location.resource, location.relativePath);
  const base = location ? resourceHref(location.kind, address!, location.relativePath) : "/";
  const canWrite = useCanWrite();
  const canEdit = useCanEdit();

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
  const overviewShown = Boolean(location) && !(location?.kind === "filesystem" && inventoryKnown && !hasRun);
  const explicit: LocationView | undefined = search.view === "paths" || search.view === "files" || (search.view === "overview" && overviewShown) ? search.view : undefined;
  // A query or a record filter in the URL belongs to Registered paths, a files query alone to the Overview.
  const queried = Boolean(search.q?.trim() || search.group) || activeRecordFilterCount({ ...search, path: undefined, storage: undefined }) > 0;
  const landing: LocationView | undefined = queried ? "paths" : search["o.q"]?.trim() && overviewShown ? "overview" : count.isError ? "files" : count.data === undefined ? undefined : count.data > 0 ? "paths" : "files";
  const view = location ? explicit ?? landing : "paths";
  // Reset view is offered once the view differs from the one the bare address opens: another tab,
  // or a choice the view shown reads. A parameter it does not read changes nothing there.
  const bareLanding: LocationView | undefined = count.isError ? "files" : count.data === undefined ? undefined : count.data > 0 ? "paths" : "files";
  const resetHref = recordHref({ inventory: search.inventory }, base);
  const viewChanged = view !== undefined && ((bareLanding !== undefined && view !== bareLanding) || viewChoices(search, view, hasRun).some((choice) => choice?.trim()));
  const pathsSearch = location ? pathsState(search) : { ...search, source: undefined, view: undefined };
  // A resource's root names its inventory in use in its header line, and what needs attention under it.
  const showsInventory = location?.relativePath === "";
  const [inventoryDetails, setInventoryDetails] = useState(false);
  // A registered path's own record, About, sits beside what is inside it, or above.
  const about = useAboutSide();
  const detailsID = useId();
  const viewsID = useId();
  const aboutRow = location && current.data?.registered ? current.data : undefined;
  // A registered file has nothing inside it: its page is its record alone, with no views. A key
  // ending in a slash is a folder's address, even where only its marker object was found.
  const file = (aboutRow?.kind === "file" || aboutRow?.kind === "object") && !aboutRow.path.endsWith("/");
  const [setup, setSetup] = useState({ held: false, dismissed: false });
  const router = useRouter();
  // A bare address names its view once it is known, and once the path's read says it is no file.
  const entry = location && !explicit && !current.isPending && !file ? landing : undefined;
  useEffect(() => {
    if (entry) void router.navigate({ href: recordHref({ ...search, view: entry }, base), replace: true });
  }, [base, entry, router, search]);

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
  if (!location && canWrite && !setup.dismissed && (noStorage || setup.held)) {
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
      <nav aria-label="Location views" className="segmented" id={viewsID}>
        <LocationTab active={view === "paths"} href={recordHref(pathsState(view === "paths" ? search : tagsToPaths(search)), base)}>
          Registered paths
          <TabCount count={count.data} />
        </LocationTab>
        <LocationTab active={view === "files"} href={recordHref({ ...search, view: "files" }, base)}>Files</LocationTab>
        <LocationTab active={view === "overview"} href={recordHref(overviewState(view === "overview" ? search : tagsToOverview(search)), base)}>Overview</LocationTab>
      </nav>
      <div className="view-row-end">
        {view === "overview" && <MeasureSwitch base={base} relativePath={location.relativePath} search={search} storageID={location.resource.id} />}
        {viewChanged && <ResetView href={resetHref} wordsMayHide={view === "overview"} />}
        {location.relativePath === "" && <ViewsMenu base={base} canPin={canEdit} query={recordHref({ ...walking, [view === "overview" ? "q" : "o.q"]: undefined }, "").replace(/^\?/, "")} registered={display.registered} storageID={location.resource.id} taken={display.takenSlugs} views={display.views} />}
      </div>
    </div>

    <div className="min-w-0">
      {view === "overview"
        ? <FilesView
          {...location}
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
          : <FilesView hasRun={hasRun} kind={location.kind} relativePath={location.relativePath} resource={location.resource} search={search} />
        : paths}
    </div>
  </div>;

  // The stable link is the same place by its storage's ID, where the page is addressed otherwise.
  // An ID address is never redirected, so the stable link lands and stays on it.
  const stableHref = location && typeof address !== "string" ? resourceHref(location.kind, location.resource.id, location.relativePath) : undefined;

  return <AddTagProvider>
    {breadcrumb}
    <div className="location-page flex min-w-0 flex-col gap-5">
      {location
        ? <LocationDetails
          about={aboutRow && { detailsID, side: file ? undefined : { pressed: about.side, onToggle: about.toggle } }}
          below={showsInventory && <>
            {inventoryDetails && <InventoryChipDetails kind={location.kind} resource={location.resource} />}
            <InventoryStrip kind={location.kind} resource={location.resource} />
          </>}
          kind={location.kind}
          inventoriesHref={showsInventory ? inventoriesHref(storageRef(location.resource)) : undefined}
          listing={showsInventory && run ? { controls: INVENTORY_DETAILS_ID, expanded: inventoryDetails, onToggle: () => setInventoryDetails((shown) => !shown) } : undefined}
          relativePath={location.relativePath}
          resource={location.resource}
          run={run}
          stableHref={stableHref}
        />
        : <div>
          <h1 className="page-title">Record</h1>
          <p className="secondary text-sm">Every registered path, across all configured storage.</p>
        </div>}
      {!location && <RecordStorage />}
      {/* About comes before the contents in reading order at every width; only the grid places it beside them.
          The body stays while a path is read, so moving between paths keeps the views mounted. */}
      {location
        ? <div className="location-body" data-about={!aboutRow ? "none" : file ? "alone" : about.side ? undefined : "top"}>
          {aboutRow && <AboutPath
            contentsID={file ? undefined : viewsID}
            detailsID={detailsID}
            inventoriesHref={showsInventory ? inventoriesHref(storageRef(location.resource)) : undefined}
            kind={location.kind}
            relativePath={location.relativePath}
            resource={location.resource}
            row={aboutRow}
            run={run}
            stableHref={stableHref}
          />}
          {!file && content}
        </div>
        : content}
    </div>
  </AddTagProvider>;
}

/** HomePage is the whole-record location. */
export function HomePage({ now, search }: { now: () => number; search: RecordSearch }) {
  return <LocationPage now={now} search={{ ...search, path: undefined, storage: undefined }} />;
}

/** StorageLocationPage is one storage's location. */
export function StorageLocationPage({ location, now, search }: { location: LocationTarget; now: () => number; search: RecordSearch }) {
  return <LocationPage location={location} now={now} search={search} />;
}
