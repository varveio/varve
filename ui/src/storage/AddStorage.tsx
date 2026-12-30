import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter } from "@tanstack/react-router";
import { type FormEvent, useEffect, useState } from "react";
import { clientsRead } from "../api/clientsRead";
import { createInventory, type CreateInventoryRequest, importListing } from "../api/v1/inventories";
import { listMachineMounts, machineKeys, machineListQuery, type Mount, recordQuery } from "../api/v1/machines";
import { type ReportFormat, reportFormatsQuery } from "../api/v1/reportFormats";
import { APIFailure } from "../api/v1/request";
import { bucketProtocolsQuery, type Protocol } from "../api/v1/protocols";
import { addStorage, checkNewStorage, type NewStorage, storageKeys, storageListQuery } from "../api/v1/storage";
import { invalidateAfterUse } from "../inventories/InventoryPanel";
import { ReportFormatsUnavailable, ReportImportError, ReportImportFields } from "../inventories/ReportImport";
import { emptyReportDraft, formatsForStorage, type ReportDraft, type ReportErrors, reportExecutionMode, reportImportCommand, reportImportWords, reportRequest, type ReportTarget, selectedReportFormat, serverEligibility } from "../inventories/reportDraft";
import { AppError, isUnreachable, Unreachable, useOffline } from "../app/App";
import { CommandLineOnly } from "../components/CommandLineOnly";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { LabeledInput } from "../components/ui/field";
import { LoadingRegion, Notice } from "../components/ui/region";
import { inventoriesHref, resourceHref, SETTINGS_HREF, SETUP_HREF, type StorageAddress } from "../navigation";
import { invalidatePathReads } from "../paths/pathMetadataCache";
import { filesystemPageAddress, rowAddress } from "./addresses";
import { type BucketDraft, bucketErrors, type BucketErrors, bucketRequest, bucketWords, needsCommandLine } from "./bucketDraft";
import { BucketCheck, BucketFields, leftToClients } from "./BucketFields";
import { Choice } from "./Choice";
import { inFormWords } from "./formWords";
import { recordFilesystems } from "./machines";
import { type MarkerChoice, markerChoice, markerLabel, markerMove, rememberMarker } from "./marker";
import { type ShellSystem, varveCommand, type Word, type Command } from "../lib/command";
import { suggestedSlug } from "./slug";
import { namedStorage, storageName, storageRef } from "./storageLabels";
import { isSlug } from "../lib/slug";

type Kind = "filesystem" | "bucket";

/** Contents says what the new storage starts with: a listing, a native provider report, an existing inventory, or nothing. */
type Contents = "list" | "report" | "existing" | "none";

/** StorageDraft is the form's text as typed; names, options and paths are sent exactly, never trimmed. */
export type StorageDraft = {
  kind: Kind;
  /** A Filesystem's folder on the machine running varve. */
  path: string;
  bucket: BucketDraft;
  slug: string;
  contents: Contents;
  /** The existing inventory's location, when `contents` is `existing`. */
  inventoryLocation: string;
  /** The native provider report selection and options, when `contents` is `report`. */
  report: ReportDraft;
};

type FieldErrors = { bucket?: BucketErrors; path?: string; inventoryLocation?: string; report?: ReportErrors };

const emptyDraft: StorageDraft = { kind: "bucket", path: "", bucket: { protocol: "", preset: "", address: {}, options: {}, cloudAccount: "", anonymous: false }, slug: "", contents: "none", inventoryLocation: "", report: emptyReportDraft() };

/**
 * filesystemRequest sends an absolute folder path as typed, with the optional slug and the
 * marker when `writeMarker`. A relative path is a field error: the server could only resolve it
 * against its own working directory.
 */
export function filesystemRequest(draft: Pick<StorageDraft, "path" | "slug">, writeMarker = false): { request: NewStorage } | { errors: FieldErrors } {
  if (!draft.path.startsWith("/")) return { errors: { path: "Enter the folder's full path, starting with /." } };

  const filesystem = { path: draft.path, ...(writeMarker ? { write_marker: true } : {}) };
  return { request: { filesystem, ...(draft.slug ? { slug: draft.slug } : {}) } };
}

/** readFilesystems reads the record's Filesystems again, or gives nothing when they cannot be read. */
async function readFilesystems(queryClient: QueryClient) {
  try {
    const [storage, machines] = await Promise.all([queryClient.fetchQuery(storageListQuery), queryClient.fetchQuery(machineListQuery)]);
    return recordFilesystems(storage, machines);
  } catch {
    return undefined;
  }
}

/**
 * Added is the storage the form created, by its name and the segment its links use, the folder
 * inside it that was registered ("" for none), and the second step it then tried, kept so that
 * step can be tried again.
 */
type Added = { address: StorageAddress; folder: string; id: string; kind: Kind; name: string; openInventories?: boolean; ref: string; then: Contents };

/**
 * AddStoragePage is `/add-storage`: it adds a Filesystem or a Bucket and optionally starts a listing
 * of it or imports an existing inventory. Adding stores where the storage is without
 * reading it; when the same storage is already configured the server returns it, and the page
 * opens whichever it returned.
 */
export function AddStoragePage() {
  return <AddStorageForm />;
}

/**
 * typedPathMarker is the marker checkbox for a typed Filesystem path: an entry of the mounts
 * proposal at exactly that path gives it its suggestion, or none; any other path, or no
 * proposal, offers it unticked.
 */
export function typedPathMarker(path: string, proposal: Mount[] | undefined): MarkerChoice {
  const typed = path.length > 1 ? path.replace(/\/+$/, "") : path;
  const entry = proposal?.find((item) => item.path === typed);
  return entry ? markerChoice(entry) : { offered: true, ticked: false, share: false };
}

/**
 * addCommands is the command line that adds the Bucket the form describes, with each value typed
 * so far as one quoted word and a word in capitals for each one missing, then, only if the add
 * succeeds, lists it or imports its inventory as the contents choice says. The second command
 * names the Bucket by the slug the add gives explicitly, the typed one or else the last part of
 * the address when that can be a slug, since a repeat add compares only a slug it is given.
 */
export function addCommands(
  protocol: Protocol,
  { bucket, slug, inventoryLocation, report }: Pick<StorageDraft, "bucket" | "slug" | "inventoryLocation"> & { report?: ReportDraft },
  contents: Contents,
  system?: ShellSystem,
  reportFormat?: ReportFormat,
) {
  const last = bucket.address[protocol.address.at(-1)?.name ?? ""] ?? "";
  const rawSlug = slug || (isSlug(last) ? last : "");
  const storage = { value: rawSlug, missing: "SLUG" };
  const named = slug || contents !== "none" ? ["--slug", storage] : [];
  const add = ["storage", "add", ...bucketWords(protocol, bucket, true), ...named];
  // The second command runs only when the add succeeded; a Bucket recorded under another slug
  // fails the add with STORAGE_CONFLICT, so the second never runs against a Bucket of that name.
  const then: Word[][] = [];
  if (contents === "list") then.push(["inventory", "create", storage]);
  if (contents === "existing") then.push(["inventory", "import", storage, { value: inventoryLocation, missing: vocabulary["location"].term }]);
  if (contents === "report" && reportFormat && report) then.push(reportImportWords(reportFormat, rawSlug, report, system, "SLUG"));

  return varveCommand(add, { system, then });
}

function AddStorageForm() {
  const [draft, setDraft] = useState(emptyDraft);
  // The person's marker choice for the typed path; every change of the path starts it again.
  const [markerTick, setMarkerTick] = useState<boolean>();
  const [errors, setErrors] = useState<FieldErrors>({});
  const [added, setAdded] = useState<Added>();
  const [forceCli, setForceCli] = useState(false);
  const queryClient = useQueryClient();
  const router = useRouter();
  const offline = useOffline();
  const bucket = draft.kind === "bucket";
  const protocols = useQuery({ ...bucketProtocolsQuery, enabled: bucket });
  const reportFormats = useQuery({ ...reportFormatsQuery, enabled: bucket, retry: false });
  const protocol = protocols.data?.find(({ name }) => name === draft.bucket.protocol) ?? protocols.data?.[0];
  const cliSetup = bucket && protocol !== undefined && needsCommandLine(protocol, draft.bucket);
  const noun = bucket ? "bucket" : "folder";
  // A Bucket added here takes the server's default reader.
  const defaults = useQuery({ ...recordQuery, enabled: clientsRead() });
  const check = useMutation({ mutationFn: checkNewStorage });
  const clientsBucket = protocol !== undefined && leftToClients(check, bucketRequest(protocol, draft.bucket).uri);
  const serverReads = !clientsBucket && (!clientsRead() || (defaults.isSuccess && defaults.data.server?.default_reader !== "client"));
  const lists = !bucket || cliSetup || serverReads;
  const compatibleReports = bucket && protocol ? formatsForStorage(reportFormats.data, { kind: "bucket", protocol: protocol.name }) : [];
  const hasReports = compatibleReports.length > 0;
  const selectedReport = selectedReportFormat(compatibleReports, draft.report);
  const reportTarget: ReportTarget = {
    kind: "bucket",
    protocol: protocol?.name ?? null,
    reader: serverReads ? "server" : "client",
    canCreateInventory: serverReads,
    canWrite: true,
    storageRef: "",
  };
  const reportBase = selectedReport ? serverEligibility(selectedReport, reportTarget) : undefined;
  const reportMode = selectedReport ? reportExecutionMode(selectedReport, reportTarget, draft.report, forceCli) : undefined;
  const contents = (draft.contents === "list" && !lists) || (draft.contents === "report" && !hasReports) ? "none" : draft.contents;
  const canMark = !bucket;
  // Generation 0 is this page's own read of the proposal, which no setup list shares.
  const proposal = useQuery({
    queryKey: machineKeys.mounts(true, 0),
    queryFn: ({ signal }) => listMachineMounts(true, signal),
    enabled: canMark,
    retry: false,
  });
  const marker = canMark ? typedPathMarker(draft.path, proposal.data?.mounts) : { offered: false as const };
  const writesMarker = marker.offered && (markerTick ?? marker.ticked);

  const add = useMutation({
    mutationFn: async ({ request, reportReq }: { request: NewStorage; reportReq?: CreateInventoryRequest }) => {
      const { storage: created, marker, registration_result } = await addStorage(request);
      // A folder inside the mount is registered in the Filesystem, and the page opens on it.
      const folder = registration_result?.registration?.path ?? "";
      // A marker never keeps the form: the Filesystem's page says once what became of it.
      const outcome = marker;
      if (outcome) rememberMarker(created.id, outcome);
      // The first Filesystem added creates the record's own machine, so that is read again too.
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: storageKeys.all }),
        queryClient.invalidateQueries({ queryKey: machineKeys.all }),
        // A folder below the top of its mount is registered in the Filesystem, which Record lists.
        created.kind === "filesystem" && invalidatePathReads(queryClient, created.id),
      ]);
      const kind = created.kind;
      const ref = storageRef(created);
      let address: StorageAddress = ref;
      let name = ref;
      if (kind === "filesystem") {
        // It opens by its machine address once the list read again confirms that address leads
        // back to it, and by its slug or ID otherwise.
        const filesystems = await readFilesystems(queryClient);
        const listed = filesystems?.find((item) => item.id === created.id);
        const named = listed && namedStorage(listed, filesystems);
        if (named) {
          address = folder ? rowAddress(named, folder) : filesystemPageAddress(named);
          name = storageName(named);
        }
      }
      const openInventories = contents === "report" && !reportReq;
      const then: Contents = openInventories ? "none" : contents;
      const storage: Added = { address, folder, id: created.id, kind, name, openInventories, ref, then };
      // The storage exists from here on; a failure below leaves it added.
      setAdded(storage);

      if (then === "list") await createInventory(storage.id, false);
      if (then === "report" && reportReq) await createInventory(storage.id, reportReq);
      if (then === "existing") {
        await importListing(storage.id, draft.inventoryLocation);
        // The storage may have existed, with reads of another inventory still cached.
        await invalidateAfterUse(queryClient, storage.id);
      }
      return storage;
    },
    onSuccess: (storage) => router.navigate({
      href: storage.openInventories
        ? inventoriesHref(storage.ref)
        : resourceHref(storage.kind, storage.address, storage.folder),
    }),
  });

  // The page says once that the server cannot be reached; the form stays, so Add can try again.
  const unreachable = offline || isUnreachable(add.error);
  // A press that failed for want of the server says nothing more once a later request reaches it.
  useEffect(() => {
    if (!offline && !added && isUnreachable(add.error)) add.reset();
  }, [offline]);

  function update(change: Partial<StorageDraft>) {
    setDraft((current) => ({ ...current, ...change }));
    // Feedback about the last attempt does not describe an edited draft. The form cannot be
    // edited while an attempt runs, so no running attempt is ever detached from it.
    setAdded(undefined);
    add.reset();
  }

  function updateBucket(change: Partial<BucketDraft>) {
    const nextBucket = { ...draft.bucket, ...change };
    const protocolChanged = Boolean(change.protocol && protocol && change.protocol !== protocol.name);
    const targetChanged = protocolChanged
      || (change.preset !== undefined && change.preset !== draft.bucket.preset)
      || ("alias" in change && change.alias !== draft.bucket.alias);
    update(targetChanged ? { bucket: nextBucket, report: emptyReportDraft() } : { bucket: nextBucket });
    if (targetChanged) setForceCli(false);
    // A shown error follows the field it is about; those of another store no longer apply.
    if (errors.bucket || targetChanged) {
      setErrors({
        ...errors,
        bucket: protocol && !protocolChanged ? bucketErrors(protocol, nextBucket) : undefined,
        ...(targetChanged ? { report: undefined } : {}),
      });
    }
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    const found: FieldErrors = {};
    let request: NewStorage | undefined;
    let reportReq: CreateInventoryRequest | undefined;
    if (bucket) {
      if (!protocol || cliSetup) return;
      found.bucket = bucketErrors(protocol, draft.bucket);
      request = { ...bucketRequest(protocol, draft.bucket), ...(draft.slug ? { slug: draft.slug } : {}) };
    } else {
      const result = filesystemRequest(draft, writesMarker);
      if ("errors" in result) found.path = result.errors.path;
      else request = result.request;
    }
    if (contents === "existing" && !draft.inventoryLocation) found.inventoryLocation = "Enter where the inventory is.";
    if (contents === "report" && selectedReport && reportMode?.mode === "server") {
      const built = reportRequest(selectedReport, draft.report);
      if ("errors" in built) found.report = built.errors;
      else reportReq = built.request;
    }
    setErrors(found);
    if (!request || found.bucket || found.inventoryLocation || found.report) return;

    setAdded(undefined);
    add.mutate({ request, reportReq });
  }

  return <form aria-labelledby="add-storage-title" className="add-storage-form" noValidate onSubmit={submit}>
    <div className="flex flex-col gap-1">
      <h1 className="page-title" id="add-storage-title">Add storage</h1>
      <p className="secondary text-sm">Adding a Bucket only writes the record. Adding a Filesystem reads the mount table and the marker at the mount top, and takes a first observation of the folder.</p>
      <p className="text-sm"><LocationLink href={SETUP_HREF}>Find this machine's filesystems</LocationLink></p>
    </div>
    {unreachable && <Unreachable />}

    <fieldset className="add-storage-section" disabled={add.isPending}>
      <legend className="section-title">What</legend>
      <div className="segmented">
        <Choice checked={bucket} label="Bucket" name="kind" onChoose={() => update({ kind: "bucket" })} />
        <Choice checked={!bucket} label="Filesystem" name="kind" onChoose={() => update({ kind: "filesystem" })} />
      </div>
      {bucket ? <>
        {protocols.isPending && <LoadingRegion label="Loading storage services" />}
        {protocols.error && !unreachable && <AppError error={protocols.error} />}
        {protocol && protocols.data && <>
          <BucketFields draft={draft.bucket} errors={errors.bucket} onChange={updateBucket} protocol={protocol} protocols={protocols.data} />
          <BucketCheck check={check} draft={draft.bucket} onOptions={(options) => updateBucket({ options })} protocol={protocol} serverReads={serverReads} />
        </>}
      </> : <div className="flex flex-col gap-1">
        <LabeledInput aria-describedby="add-storage-path-hint" autoComplete="off" className="font-mono" error={errors.path} label="Folder path" onChange={(event) => {
          setMarkerTick(undefined);
          update({ path: event.target.value });
        }} placeholder="/data/work" spellCheck={false} value={draft.path} />
        <p className="meta" id="add-storage-path-hint">A folder on the server’s machine. A Filesystem starts at the top of a mount. Varve registers a folder inside it as a path and takes its first observation.</p>
        {marker.offered && <label className="add-storage-check window-choice">
          <input checked={writesMarker} onChange={(event) => setMarkerTick(event.target.checked)} type="checkbox" />
          <span>{markerLabel(marker.share)}</span>
        </label>}
      </div>}
      <div className="flex flex-col gap-1">
        <LabeledInput aria-describedby="add-storage-slug-hint" autoComplete="off" label="Slug (optional)" onChange={(event) => update({ slug: event.target.value })} spellCheck={false} value={draft.slug} />
        <p className="meta" id="add-storage-slug-hint">The short name Varve shows for this storage. {bucket ? "Left empty, it is the name of the bucket, container or store, if that is a valid slug and free." : "Left empty, the filesystem has none and is named by its machine and path."}</p>
      </div>
    </fieldset>

    <fieldset className="add-storage-section" disabled={add.isPending}>
      <legend className="section-title">Its contents</legend>
      <div className="add-storage-choices">
        {lists && <ContentsChoice checked={contents === "list"} label="List it now" note="Varve lists the storage for Files and Overview. The listing can omit entries it could not read." onChoose={() => update({ contents: "list" })} />}
        {hasReports && <ContentsChoice checked={contents === "report"} label="Import a report" note="Convert a native provider report into an inventory without live listing." onChoose={() => update({ contents: "report" })} />}
        <ContentsChoice checked={contents === "existing"} label="Use an existing inventory" note={`A Swath listing of this ${noun} that already exists.`} onChoose={() => update({ contents: "existing" })} />
        <ContentsChoice checked={contents === "none"} label="Nothing yet" note={lists ? `Add the ${noun} now and list it later.` : `Add the ${noun} now. The client that runs a command reads it: run varve inventory create to list it.`} onChoose={() => update({ contents: "none" })} />
      </div>
      {bucket && reportFormats.isError && !unreachable && !isUnreachable(reportFormats.error) && (
        <ReportFormatsUnavailable onRetry={() => void reportFormats.refetch()} />
      )}
      {contents === "report" && hasReports && selectedReport && reportMode && reportBase && (
        <ReportImportFields
          baseEligible={reportBase.eligible}
          deferCliCommand={!cliSetup}
          disabled={add.isPending}
          draft={draft.report}
          errors={errors.report}
          format={selectedReport}
          formats={compatibleReports}
          hideCliCommand={cliSetup}
          mode={reportMode}
          onChange={(report) => {
            update({ report });
            if (errors.report) setErrors({ ...errors, report: undefined });
          }}
          onForceCliChange={(next) => {
            setForceCli(next);
            if (errors.report) setErrors({ ...errors, report: undefined });
          }}
          target={reportTarget}
        />
      )}
      {contents === "existing" && <div className="flex flex-col gap-1">
        <LabeledInput aria-describedby="add-storage-inventory-hint" autoComplete="off" className="font-mono" error={errors.inventoryLocation} label="Inventory location" onChange={(event) => update({ inventoryLocation: event.target.value })} placeholder="s3://example-inventories/archive/2026-11-20/" spellCheck={false} value={draft.inventoryLocation} />
        <p className="meta" id="add-storage-inventory-hint">A Swath listing at an <code>s3://</code>, <code>gs://</code> or <code>az://</code> prefix. {vocabulary["import"].sentence} Import one in a folder with <code>varve inventory import</code>.</p>
      </div>}
    </fieldset>

    {cliSetup
      ? <CommandLineOnly command={addCommands(protocol, draft, contents, undefined, selectedReport)}>
        A browser session cannot set an endpoint, named credentials or a cloud account. Run this in a terminal that uses the same Varve record, with a value for each word in capitals.
      </CommandLineOnly>
      : <>
        {add.error && (added || !isUnreachable(add.error)) && (
          <AddError
            added={added}
            error={add.error}
            onSlug={(slug) => update({ slug })}
            protocol={bucket ? protocol : undefined}
            reportCommand={added && selectedReport ? reportImportCommand(selectedReport, added.ref, draft.report) : undefined}
            reportFormat={selectedReport}
          />
        )}
        <div className="add-storage-actions">
          <Button disabled={add.isPending || (bucket && !protocol)} type="submit">{add.isPending ? "Adding…" : added ? "Try again" : "Add"}</Button>
        </div>
      </>}
  </form>;
}

function ContentsChoice({ checked, label, note, onChoose }: { checked: boolean; label: string; note: string; onChoose(): void }) {
  return <label className="add-storage-choice">
    <input checked={checked} name="contents" onChange={onChoose} type="radio" />
    <span><span className="add-storage-choice-label">{label}</span><span className="meta">{note}</span></span>
  </label>;
}

/**
 * AddError explains a failed add. When the storage itself was added and only its listing or
 * import failed, it says which and links to the storage and its inventories, where a listing
 * that failed to start is recorded. A machine without a name, which the first Filesystem needs,
 * sends the person to name it; a refused slug asks for one, offering the slug the command line
 * would suggest, which `onSlug` puts in the slug field. A disk that is a Filesystem recorded at
 * another path gets the line that moves it here.
 */
function AddError({ added, error, onSlug, protocol, reportCommand, reportFormat }: { added?: Added; error: Error; onSlug(slug: string): void; protocol?: Protocol; reportCommand?: Command; reportFormat?: ReportFormat }) {
  if (added) {
    return <>
      <Notice kind="warning">
        {added.name} was added, but {added.then === "list" ? "its listing did not start" : added.then === "report" ? "the report import did not start" : "the inventory was not imported"}. <LocationLink href={resourceHref(added.kind, added.address, "")}>Open {added.name}</LocationLink>
        {" "}or <LocationLink href={inventoriesHref(added.ref)}>its inventories</LocationLink>.
      </Notice>
      {!isUnreachable(error) && (added.then === "report" && reportCommand
        ? <ReportImportError command={reportCommand} error={error} format={reportFormat} />
        : <AppError error={error} />)}
    </>;
  }
  if (error instanceof APIFailure && error.code === "SLUG_REQUIRED" && error.body.details.resource === "machine") {
    return <Notice kind="error">
      This machine has no name yet, and Varve cannot make one from its host name. Name it
      in <LocationLink href={SETTINGS_HREF}>Settings</LocationLink> or in <LocationLink href={SETUP_HREF}>setup</LocationLink>, then add the folder again.
    </Notice>;
  }
  if (error instanceof APIFailure && (error.code === "SLUG_REQUIRED" || error.code === "SLUG_IN_USE")) {
    const slug = suggestedSlug(error);
    return <Notice kind="error">
      Varve cannot make a slug from this name, or that slug is taken or reserved. Enter a slug
      {slug && <>, or <Button className="header-link" onClick={() => onSlug(slug)} type="button" variant="link">use {slug}</Button></>}.
    </Notice>;
  }
  const move = markerMove(error);
  return <>
    <AppError error={inFormWords(error, protocol)} />
    {move && <p className="text-sm whitespace-pre-wrap">{move}</p>}
  </>;
}
