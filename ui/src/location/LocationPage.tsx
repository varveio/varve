import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Bookmark, ChartColumn, Folder, RotateCcw, Shapes } from "lucide-react";
import { LocationLink } from "../components/LocationLink";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { inventoryQuery } from "../api/v1/inventories";
import { APIFailure } from "../api/v1/request";
import { useInUse } from "../inventories/InventoryPanel";
import { storageListQuery, storageQuery } from "../api/v1/storage";
import { sizeBasisFor, unsizedNote } from "../paths/metrics";
import { useCanEdit, useCanWrite } from "../app/access";
import { useTitleLead } from "../app/pageTitle";
import { buttonVariants } from "../components/ui/button";
import { LoadingRegion } from "../components/ui/region";
import { Skeleton } from "../components/ui/skeleton";
import { pathRecordQuery, registeredAutomatically } from "../explorer/legacyRows";
import { FilesView, LocationDetails, locationSegments, type StorageResource } from "../explorer/StorageExplorer";
import { filesState, inventoriesHref, overviewState, pathsState, patternsState, recordHref, resourceHref, tagsToOverview, tagsToPaths, type LocationView, type RecordSearch } from "../navigation";
import { AddTagProvider } from "../paths/addTag";
import { attachedRun, type AttachedRun, countedInUse } from "../paths/Observation";
import { LocationBreadcrumb } from "../paths/LocationBreadcrumb";
import { defaultMeasure, parseMeasure } from "../record/group";
import { parseSort } from "../record/sort";
import { isBigOverview, overSummaryLimit, pageQuery } from "../overview/analysis";
import { useRecordMachine } from "../storage/machines";
import { headerCost } from "../overview/cost";
import { activeRecordFilterCount } from "../record/model";
import { RecordPage } from "../record/RecordPage";
import { locationWhere } from "./ScopeStrip";
import { scopeCountQuery } from "../record/reads";
import { RecordStorage } from "../record/RecordStorage";
import { MeasureSwitch, StorageOverview } from "../overview/StorageOverview";
import { INVENTORY_DETAILS_ID, InventoryChipDetails, InventoryStrip } from "../inventories/InventoryBar";
import { MachineSetup } from "../storage/MachineSetup";
import { linkAddress } from "../storage/addresses";
import { storageRef } from "../storage/storageLabels";
import { useStorageDisplay } from "../views/model";
import { OpenedView, openedView, ViewsMenu, ViewsStrip } from "../views/Views";
import { PanelToggle, RegisteredCard, useRegisteredPanel } from "./RegisteredCard";
import { FactsLine } from "./FactsLine";
import { RecordLead } from "./RecordLead";
import { SavedViews } from "./SavedViews";
import { listsNothing } from "../api/v1/usage";
import { AbsentPath } from "./AbsentPath";
import { useReplaceAddress } from "./replaceAddress";
import { InventoryFigures, shownSubtree } from "./InventoryFigures";
import { unlistedCost, UnlistedCostNote } from "./PathCost";
import { largeRefusal, pathPatternsQuery, PatternsLens } from "./PatternsLens";
import { PatternsLine } from "./PatternsLine";

/** LocationTarget addresses one storage resource and a canonical path inside it. */
export type LocationTarget = {
  kind: "filesystem" | "bucket";
  relativePath: string;
  resource: StorageResource;
};

/** LocationTab is one segment of a page's view control, a link that names its view; with `lens` it is one tab of a location's lens strip. */
export function LocationTab({ active, children, href, lens = false }: { active: boolean; children: ReactNode; href: string; lens?: boolean }) {
  return <LocationLink aria-current={active ? "page" : undefined} href={href} className={lens ? "lens" : "segment"}>{children}</LocationLink>;
}

/**
 * ResetView leads to the lens shown with nothing chosen in it: the page's path, the lens where the
 * address names it, and the inventory chosen. Where the row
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
  if (view === "patterns") return [];
  if (view === "overview") return [search["o.q"], search["o.res"], search.measure === "files" || search.measure === "cost" ? search.measure : undefined];
  const measure = parseMeasure(search.measure);
  const groupMeasure = search.group && measure && measure.kind !== defaultMeasure(storageFigures) ? search.measure : undefined;
  // The path ascending is Registered paths' own order, however the address spells it.
  return [search.q, search.sort === "path" ? undefined : search.sort, search.cols, search.row, search.nest, search.group, search.group && search.across, groupMeasure];
}

/** TabCount is a view tab's count badge, a skeleton of the same width until it is read, so the tabs do not move; its name is set apart, "Registered paths, 1,317". */
/** refusedFor is the path a refusal names as the one it answered for (`details.path`), if any. */
function refusedFor(error: unknown): string | undefined {
  const path = error instanceof APIFailure ? error.body.details?.path : undefined;
  return typeof path === "string" ? path : undefined;
}

export function TabCount({ count }: { count: number | undefined }) {
  return count === undefined ? <Skeleton className="segment-count-skeleton" /> : <span className="segment-count"><span className="visually-hidden">, </span>{count.toLocaleString()}</span>;
}

/**
 * LocationPage renders one location: its header (breadcrumb, title, one line of figures), what
 * the record says of it (the Registered card), and one of four lenses on what is inside. Inside
 * is the folder's direct contents, one level at a time; Patterns is the shapes its file names
 * repeat; Registered paths is the
 * searchable flat population; Overview summarizes the inventory in use. Inside, Patterns and Overview keep
 * themselves while walking; a Registered paths row opens its own location. A bare location URL
 * opens Inside, at a storage's root as at any folder, unless it asks something of Registered paths (a query, a filter, a grouping, its
 * columns or a sort Inside does not have) or a files query of the Overview. The whole record at `/` has
 * only the flat population. The Registered card starts level with the header and stays beside the
 * lenses where the page is wide enough, else it folds above them; a registered file has nothing
 * inside it, so its page is its header and its record alone.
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
  // A folder's page confirms the inventory in use as a root's does, so a change of it rereads
  // every read made through the one before: no page shows figures of two inventories together.
  useInUse(location?.resource.id ?? "", storage.data?.inventory_id ?? undefined);
  const run: AttachedRun | undefined = hasRun ? attachedRun(inventory.data?.result) : undefined;
  const current = useQuery({ ...pathRecordQuery(location?.resource.id ?? "", location?.relativePath ?? ""), enabled: Boolean(location) });
  // A storage's saved views are kept on its root, which is `current` on the root's own page.
  const display = useStorageDisplay(location?.relativePath === "" ? location.resource.id : undefined);
  // A record is empty only once its storage list has been read and is empty.
  const storageList = useQuery({ ...storageListQuery, enabled: !location });
  const noStorage = !location && storageList.isSuccess && storageList.data.length === 0;
  // How many paths are registered inside, with no query: the tab's badge, and where a bare URL lands.
  const count = useQuery({ ...scopeCountQuery({ pathPrefix: location?.relativePath, storageIDs: location && [location.resource.id] }), enabled: Boolean(location) });

  // A Filesystem with no inventory has no Overview to show.
  const inventoryKnown = location?.resource.inventory_id !== undefined || storage.isSuccess;
  const overviewShown = Boolean(location) && !(location?.kind === "filesystem" && inventoryKnown && !hasRun);
  // Patterns are read from an inventory, by a server that looks for them.
  const { features } = useRecordMachine();
  const patternsShown = Boolean(location) && (!inventoryKnown || hasRun) && features.includes("path-patterns");
  const explicit: LocationView | undefined = search.view === "paths" || search.view === "files" || (search.view === "patterns" && patternsShown) || (search.view === "overview" && overviewShown) ? search.view : undefined;
  // A query, a record filter, a grouping, a choice of columns or a sort by anything but name, size
  // or modified time belongs to Registered paths; a files query alone to the Overview.
  const listSort = parseSort(search.sort);
  const pathsSort = listSort !== undefined && !["path", "size", "modified"].includes(listSort.field);
  const queried = Boolean(search.q?.trim() || search.group || search.cols || search.row || search.nest) || pathsSort || activeRecordFilterCount({ ...search, path: undefined, storage: undefined }) > 0;
  // Unasked, a storage's root opens on its Overview, where it has one, and any folder below it on Inside.
  const bareLanding: LocationView = "files";
  const landing: LocationView = queried ? "paths" : search["o.q"]?.trim() && overviewShown ? "overview" : bareLanding;
  const view: LocationView = location ? explicit ?? landing : "paths";
  // Reset view is offered once a choice the lens shown reads differs from its default; it keeps the
  // lens, and the inventory chosen. A parameter the lens does not read changes nothing there.
  const resetHref = recordHref({ inventory: search.inventory, view: view === bareLanding ? explicit : view }, base);
  const viewChanged = viewChoices(search, view, hasRun).some((choice) => choice?.trim());
  const pathsSearch = location ? pathsState(search) : { ...search, source: undefined, view: undefined };
  // The saved view Registered paths shows, where the address is one's: its note is said above the list.
  const saved = location?.relativePath === "" ? openedView(display.views, search) : undefined;
  const opened = view === "paths" ? saved : undefined;
  // A saved view is named in the tab's title, whichever lens it opens.
  useTitleLead(saved?.title);
  // A resource's root names its inventory in use in its header line, and what needs attention under it.
  const showsInventory = location?.relativePath === "";
  const [inventoryDetails, setInventoryDetails] = useState(false);
  const detailsID = useId();
  const viewsID = useId();
  // Where the lenses scroll sideways, on a narrow screen, the one shown is brought into view.
  const lenses = useRef<HTMLElement>(null);
  useEffect(() => {
    // Only the strip moves, sideways: the page itself is never scrolled to it.
    const strip = lenses.current;
    const shown = strip?.querySelector<HTMLElement>('[aria-current="page"]');
    if (strip && shown && (shown.offsetLeft < strip.scrollLeft || shown.offsetLeft + shown.offsetWidth > strip.scrollLeft + strip.clientWidth)) strip.scrollLeft = shown.offsetLeft - 8;
    // The count of registered paths widens its lens once read, which can push the one shown out again.
  }, [view, count.data]);
  const panelID = useId();
  const [storageNote, setStorageNote] = useState<string>();
  const panel = useRegisteredPanel(location?.relativePath === "");
  const aboutRow = location && current.data?.registered ? current.data : undefined;
  // A file has nothing inside it: its page is its record alone, with no views. A key ending in a
  // slash is a folder's address, even where only its marker object was found.
  const registeredFile = (aboutRow?.kind === "file" || aboutRow?.kind === "object") && !aboutRow.path.endsWith("/");
  const [setup, setSetup] = useState({ held: false, dismissed: false });
  // What Inside and the header line read, asked together with the listing: the path's usage, which
  // prices what is under it, and its summary, which Inside and Patterns show.
  const usage = useQuery({ ...pageQuery(location?.resource.id ?? "", location?.relativePath ?? ""), enabled: Boolean(location) && hasRun && !registeredFile });
  // A file that is not registered is known from the inventory in use, whose usage read names what is at the path itself.
  const listedFile = Boolean(location) && !aboutRow && (usage.data?.kind === "file" || usage.data?.kind === "object") && usage.data.entry !== null && !location!.relativePath.endsWith("/");
  const file = registeredFile || listedFile;
  // A Bucket key with no closing slash is an object or nothing: never a prefix to list or sum up.
  // Until its usage says which, the page asks for neither, so a file's page makes no request a file refuses.
  const bareKey = location?.kind === "bucket" && location.relativePath !== "" && !location.relativePath.endsWith("/") && hasRun;
  // A Bucket key with no closing slash whose folder is what exists is answered for the folder, by
  // the usage read or the record's read, which name it, in an answer or in a refusal (a folder too
  // large to size): every lens of the page is the folder's, so the page moves to the folder's
  // address before it shows a lens or a write. Until both reads have answered, the lenses wait and
  // the Registered card offers no write.
  const slashless = location?.kind === "bucket" && location.relativePath !== "" && !location.relativePath.endsWith("/");
  const answeredFolder = slashless && [usage.data?.path, current.data?.path, refusedFor(usage.error)].includes(`${location.relativePath}/`) ? `${location.relativePath}/` : undefined;
  const deciding = slashless && (current.isLoading || usage.isLoading);
  useReplaceAddress(location && answeredFolder !== undefined ? resourceHref("bucket", linkAddress(location.resource, answeredFolder), answeredFolder) : undefined);
  const summarized = Boolean(location) && (view === "files" || view === "patterns") && hasRun && !file && !bareKey && features.includes("path-patterns");
  // A storage's root is as large as its inventory, whose own read says how many files it lists: a
  // root over the summary's limit is not asked for one, which the server would only refuse.
  const rootKnown = location?.relativePath !== "" || (inventory.isSuccess && !overSummaryLimit(inventory.data.result?.file_count));
  // A Bucket's path is asked at any size: the server answers from the patterns `inventory analyze` stored,
  // or reads a folder of at most a million objects, or says at once, reading nothing, why it does not.
  const asked = location?.kind === "bucket";
  const patterns = useQuery({ ...pathPatternsQuery(location?.resource.id ?? "", location?.relativePath ?? "", inventoryID), enabled: summarized && (asked || rootKnown && !isBigOverview(usage.data)) });
  // A folder of a Filesystem of more files than a summary reads says so from its usage; its summary is not waited for.
  const queryClient = useQueryClient();
  const tooBig = summarized && !asked && isBigOverview(usage.data);
  useEffect(() => {
    if (tooBig) void queryClient.cancelQueries({ queryKey: pathPatternsQuery(location?.resource.id ?? "", location?.relativePath ?? "", inventoryID).queryKey });
  }, [inventoryID, location?.relativePath, location?.resource.id, queryClient, tooBig]);

  // Home has no trail: its one segment would only repeat the Record title beneath it.
  const walking = view === "overview" ? overviewState(search) : view === "paths" ? pathsSearch : view === "patterns" ? patternsState(search) : filesState(search);
  // The trail is the places above the page; the title names the page itself, once, and copies its
  // path. A Filesystem shown as `machine › /path` keeps that whole segment, which links its machine.
  const segments = location ? locationSegments(location.kind, location.resource, location.relativePath, walking) : [];
  const breadcrumb = location ? segments.at(-1)?.parts ? <LocationBreadcrumb segments={segments} /> : <LocationBreadcrumb ancestors segments={segments.slice(0, -1)} /> : null;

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

  // A path the record does not hold and the inventory in use does not list is one plain page.
  // Registered paths under it are still reached from its lenses, so it then keeps its page.
  // A Bucket key with no closing slash that is no object is such a path whatever is registered under
  // the folder of its name: its page looks for that folder, and opens it in place of this address.
  const absent = hasRun && current.data === null && usage.data !== undefined && listsNothing(usage.data) && location?.relativePath !== "" && (count.data === 0 || bareKey);

  // The header shows the inventory's figures where the record is known to hold no such path, but never
  // at a storage's root, whose header names its inventory.
  const showsFigures = current.data === null && !showsInventory && hasRun && !absent;
  // A registered folder's header gives the inventory's figures too, where its own are another measurement's.
  const counted = countedInUse(aboutRow, inventoryID, usage);
  // What the page above a lens says its sizes leave out: Record's storage list, or a location's header
  // of the figures it shows, a registered path's own, which a failed read of it hides, or the inventory's.
  const headed = aboutRow ? current.error ? undefined : counted === "pending" ? undefined : counted ? counted.subtree : aboutRow.stats : showsFigures ? shownSubtree(usage.data, usage.error) : undefined;
  const headerNote = location ? unsizedNote(sizeBasisFor(location.kind, location.resource), headed) : storageNote;

  const paths = <RecordPage
    headerNote={headerNote}
    now={now}
    scope={location ? { attributes: current.data?.attributes, base, byID: location.resource.byID, coverage: current.data?.coverage, description: current.data?.description, kind: current.data?.kind, path: location.relativePath, exact: current.data?.exact, observedAt: current.data?.observed_at, registeredAt: current.data?.registered_at, selfRegistered: current.data?.registered ?? false, stats: current.data?.stats, storageID: location.resource.id, tags: current.data?.tags, otherMachine: Boolean(location.resource.machine) } : undefined}
    search={pathsSearch}
    views={location?.relativePath === "" && <>
      {!search.q && !search.group && (display.settled ? display.views.length > 0 && <ViewsStrip base={base} opened={opened} views={display.views} /> : <Skeleton className="views-strip-skeleton" />)}
      {opened && <OpenedView view={opened} />}
    </>}
    where={location && locationWhere(location.kind, location.resource, location.relativePath)}
  />;

  // A tab keeps the whole search, both queries included, so moving between lenses and back loses
  // nothing; between Registered paths and the Overview the tag terms are copied across.
  const content = !location ? paths : <>
    <div className="lens-row">
      <nav aria-label="Location views" className="lenses" id={viewsID} ref={lenses}>
        <LocationTab active={view === "files"} href={recordHref({ ...search, ask: undefined, view: "files" }, base)} lens>
          <Folder aria-hidden />Inside
        </LocationTab>
        {patternsShown && <LocationTab active={view === "patterns"} href={recordHref({ ...search, ask: undefined, view: "patterns" }, base)} lens><Shapes aria-hidden />Patterns</LocationTab>}
        <LocationTab active={view === "paths"} href={recordHref(pathsState(view === "paths" ? search : tagsToPaths(search)), base)} lens>
          <Bookmark aria-hidden />Registered paths
          <TabCount count={count.data} />
        </LocationTab>
        {overviewShown && <LocationTab active={view === "overview"} href={recordHref(overviewState(view === "overview" ? search : tagsToOverview(search)), base)} lens><ChartColumn aria-hidden />Overview</LocationTab>}
      </nav>
      <div className="lens-row-end">
        {view === "overview" && <MeasureSwitch base={base} relativePath={location.relativePath} search={search} storageID={location.resource.id} />}
        {viewChanged && <ResetView href={resetHref} wordsMayHide={view === "overview"} />}
        {location.relativePath === "" && <ViewsMenu base={base} canSave={canEdit} query={recordHref({ ...walking, [view === "overview" ? "q" : "o.q"]: undefined }, "").replace(/^\?/, "")} registered={display.registered} storageID={location.resource.id} taken={display.takenSlugs} views={display.views} />}
      </div>
    </div>

    <div className="lens-body min-w-0" data-lens={view === "files" ? "inside" : view}>
      {view === "overview"
        ? <FilesView
          {...location}
          hasRun={hasRun}
          search={search}
          inventoryView={(controls, noInventory) => location.kind === "bucket"
            ? <StorageOverview {...location} asks controls={controls} headerNote={headerNote} search={search} sectionLabel="Overview" />
            : <StorageOverview {...location} asks controls={controls} headerNote={headerNote} noInventory={noInventory} search={search} />}
        />
        : view === "patterns"
        ? <PatternsLens
            headerNote={headerNote}
            inventoryID={inventoryID}
            key={JSON.stringify([location.resource.id, location.relativePath])}
            kind={location.kind}
            offered={features.includes("path-patterns")}
            patterns={patterns}
            relativePath={location.relativePath}
            resource={location.resource}
            rootSize={location.relativePath !== "" ? undefined : inventory.isSuccess ? overSummaryLimit(inventory.data.result?.file_count) ? "over" : "under" : inventory.isError ? "under" : "pending"}
            selfRegistered={current.isPending ? undefined : Boolean(aboutRow)}
            usage={usage}
          />
        : view === "files"
        // A root's saved views stand above its listing, so the listing waits for the root's own read: nothing is pushed down once it is drawn.
        ? (storage.isPending && storage.fetchStatus !== "idle" && location.resource.inventory_id === undefined) || (location.relativePath === "" && !display.settled)
          ? <LoadingRegion label="Loading storage">Loading…</LoadingRegion>
          : bareKey && !usage.isError ? (usage.isPending || current.isPending) && <LoadingRegion label="Looking for this path">Loading…</LoadingRegion> : <>
            {location.relativePath === "" && <SavedViews base={base} kind={location.kind} resource={location.resource} views={display.views} />}
            <FilesView hasRun={hasRun} headerNote={headerNote} inside lead={summarized && <PatternsLine href={recordHref({ ...search, ask: undefined, view: "patterns" }, base)} large={largeRefusal(patterns.error) !== undefined} onDisk={sizeBasisFor(location.kind, location.resource) === "allocated"} pending={patterns.isLoading} summary={patterns.data && (!usage.data || usage.data.inventory_id === patterns.data.inventory_id) ? patterns.data : undefined} />} kind={location.kind} relativePath={location.relativePath} resource={location.resource} search={search} />
          </>
        : paths}
    </div>
  </>;

  // The stable link is the same place by its storage's ID, where the page is addressed otherwise.
  // An ID address is never redirected, so the stable link lands and stays on it.
  const stableHref = location && typeof address !== "string" ? resourceHref(location.kind, location.resource.id, location.relativePath) : undefined;

  if (!location) {
    return <AddTagProvider>
      <div className="location-page flex min-w-0 flex-col gap-5">
        <div>
          <h1 className="page-title">Record</h1>
          <p className="secondary text-sm">Every registered path, across all configured storage.</p>
        </div>
        <RecordStorage onNote={setStorageNote} />
        {content}
      </div>
    </AddTagProvider>;
  }

  if (answeredFolder !== undefined) {
    return <div className="location-page">
      {breadcrumb}
      <LoadingRegion label="Looking for this path">Loading…</LoadingRegion>
    </div>;
  }

  // The summary Inside shows counts the names that are empty, invalid or folder markers; the header
  // sets them apart from the files where that summary is of the inventory the path's figures are from.
  // What the usage read adds to a registered path's own line, its estimate, is of the inventory in
  // use: it is said only where the path's figures are from that inventory too, so the line never
  // mixes two readings.
  // Where the line gives the inventory's own figures (counted), the two are one reading.
  // A path never refreshed has no figures of its own to mix with the estimate, as show prices it.
  const sameReading = !aboutRow || counted !== undefined || aboutRow.kind === null || (aboutRow.kind !== "absent" && aboutRow.observation_source === "inventory" && aboutRow.observation_inventory_id === usage.data?.inventory_id);
  // Where the inventory lists nothing at a registered path newer than it, show knows no cost, says
  // why, and never says $0.
  const unlisted = location?.kind === "bucket" && aboutRow && usage.data ? unlistedCost(usage.data, aboutRow) : undefined;

  // The record comes before the lenses in reading order at every width; only the grid places it
  // beside them. The lenses stay while a path is read, so moving between paths keeps them mounted.
  return <AddTagProvider>
    <div className="location-page"><div className="location-grid" data-panel={panel.open ? undefined : "hidden"} data-record={file || absent ? "alone" : undefined}>
      <div className="location-head">
        {breadcrumb}
        <LocationDetails
          about={aboutRow && { detailsID }}
          below={showsInventory ? <>
            {inventoryDetails && <InventoryChipDetails kind={location.kind} resource={location.resource} />}
            <InventoryStrip kind={location.kind} resource={location.resource} />
          </> : showsFigures && <div className="header-line-room"><InventoryFigures basis={sizeBasisFor(location.kind, location.resource)} error={usage.error} usage={usage.data} /></div>}
          absent={absent}
          counted={counted}
          kind={location.kind}
          inventoriesHref={showsInventory ? inventoriesHref(storageRef(location.resource)) : undefined}
          listing={showsInventory && run ? { controls: INVENTORY_DETAILS_ID, expanded: inventoryDetails, onToggle: () => setInventoryDetails((shown) => !shown) } : undefined}
          cost={sameReading && !unlisted ? headerCost(location.resource.slug, usage.data) : undefined}
          costNote={unlisted && usage.data && <UnlistedCostNote reason={unlisted} usage={usage.data} />}
          end={showsInventory && count.data ? <><span className="header-figure">{count.data.toLocaleString()}</span> registered {count.data === 1 ? "path" : "paths"}</> : undefined}
          relativePath={location.relativePath}
          resource={location.resource}
          run={run}
          stableHref={stableHref}
        />
        {aboutRow && <FactsLine attributes={aboutRow.attributes} storageID={location.resource.id} />}
        {aboutRow && <RecordLead kind={location.kind} listed={hasRun} relativePath={location.relativePath} resource={location.resource} row={aboutRow} />}
      </div>
      {!file && !absent && <PanelToggle automatic={aboutRow ? registeredAutomatically(aboutRow) : false} controls={panelID} onToggle={panel.toggle} open={panel.open} registered={Boolean(aboutRow)} />}
      {absent && <AbsentPath inventoryDate={usage.data?.observed_at} kind={location.kind} relativePath={location.relativePath} resource={location.resource} />}
      {!current.error && !absent && <RegisteredCard
        alone={file}
        contentsID={file ? undefined : viewsID}
        detailsID={detailsID}
        id={panelID}
        inventoriesHref={showsInventory ? inventoriesHref(storageRef(location.resource)) : undefined}
        kind={location.kind}
        pending={current.isPending || deciding}
        relativePath={location.relativePath}
        resource={location.resource}
        row={aboutRow}
        run={run}
        stableHref={stableHref}
      />}
      {!file && !absent && <div className="location-lens">{deciding ? <LoadingRegion label="Looking for this path">Loading…</LoadingRegion> : content}</div>}
    </div></div>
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
