import { type QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { vocabulary } from "../api/vocabulary.gen";
import { useRouter } from "@tanstack/react-router";
import { type FormEvent, useEffect, useState } from "react";
import { createInventory, importInventory } from "../api/v1/inventories";
import { listMachineMounts, machineKeys, machineListQuery, type Mount } from "../api/v1/machines";
import { APIFailure } from "../api/v1/request";
import { addStorage, type NewStorage, storageBody, storageKeys, storageListQuery } from "../api/v1/storage";
import { invalidateAfterUse } from "../inventories/InventoryPanel";
import { AppError, isUnreachable, Unreachable, useOffline } from "../app/App";
import { BROWSER_CAPABILITIES } from "../app/capabilities";
import { CommandLineOnly } from "../components/CommandLineOnly";
import { LocationLink } from "../components/LocationLink";
import { Button } from "../components/ui/button";
import { LabeledInput } from "../components/ui/field";
import { LoadingRegion, Notice } from "../components/ui/region";
import { inventoriesHref, resourceHref, SETTINGS_HREF, SETUP_HREF, type StorageAddress } from "../navigation";
import { invalidatePathReads } from "../paths/pathMetadataCache";
import { filesystemPageAddress, rowAddress } from "./addresses";
import { recordFilesystems } from "./machines";
import { clientSystem, type MarkerChoice, markerChoice, markerLabel, markerMove, rememberMarker, shellWord, type ShellSystem } from "./marker";
import { suggestedSlug } from "./slug";
import { namedStorage, storageName, storageRef } from "./storageLabels";

type Kind = "filesystem" | "bucket";
type Provider = "s3" | "gcs";

/** Contents says what the new storage starts with: a listing, an existing inventory, or nothing. */
type Contents = "list" | "existing" | "none";

/** StorageDraft is the form's text as typed; names, regions and paths are sent exactly, never trimmed. */
export type StorageDraft = {
  kind: Kind;
  /** A Filesystem's folder on the machine running varve. */
  path: string;
  provider: Provider;
  name: string;
  region: string;
  pathStyle: boolean;
  slug: string;
  contents: Contents;
  /** The existing inventory's location, when `contents` is `existing`. */
  inventoryLocation: string;
  /** List a public bucket without credentials, when `contents` is `list`; a Filesystem has no credentials to leave out. */
  anonymous: boolean;
};

type FieldErrors = Partial<Record<"name" | "region" | "path" | "inventoryLocation", string>>;

const emptyDraft: StorageDraft = { kind: "bucket", path: "", provider: "s3", name: "", region: "", pathStyle: false, slug: "", contents: "none", inventoryLocation: "", anonymous: false };

/**
 * bucketRequest builds a request from the fields offered by the form. S3 requires
 * a region and supports path-style addressing. Both providers take an optional
 * slug. An incomplete draft returns field errors.
 */
export function bucketRequest(draft: StorageDraft): { request: NewStorage } | { errors: FieldErrors } {
  const errors: FieldErrors = {};
  if (!draft.name) errors.name = "Enter the bucket's name.";
  if (draft.provider === "s3" && !draft.region) errors.region = "S3 needs the bucket's region.";
  if (Object.keys(errors).length) return { errors };

  const { name: bucket, provider, region, pathStyle, slug } = draft;
  if (provider === "gcs") return { request: storageBody({ member: provider, settings: { bucket }, slug }) };

  const settings = { bucket, region, ...(pathStyle ? { path_style: true } : {}) };
  return { request: storageBody({ member: provider, settings, slug }) };
}

/**
 * filesystemRequest sends an absolute folder path as typed, with the optional slug and the
 * marker when `writeMarker`. A relative path is a field error: the server could only resolve it
 * against its own working directory.
 */
export function filesystemRequest(draft: Pick<StorageDraft, "path" | "slug">, writeMarker = false): { request: NewStorage } | { errors: FieldErrors } {
  if (!draft.path.startsWith("/")) return { errors: { path: "Enter the folder's full path, starting with /." } };

  const settings = { path: draft.path, ...(writeMarker ? { write_marker: true } : {}) };
  return { request: storageBody({ member: "filesystem", settings, slug: draft.slug }) };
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
type Added = { address: StorageAddress; folder: string; id: string; kind: Kind; name: string; ref: string; then: Contents };

/**
 * AddStoragePage is `/add-storage`: it adds a Filesystem or a Bucket and optionally starts a listing
 * of it or imports an existing inventory. Adding stores where the storage is without
 * reading it; when the same storage is already configured the server returns it, and the page
 * opens whichever it returned.
 */
export function AddStoragePage() {
  const advertised = BROWSER_CAPABILITIES;
  const kinds: Kind[] = [...(advertised.includes("buckets.create") ? ["bucket" as const] : []), ...(advertised.includes("filesystems.create") ? ["filesystem" as const] : [])];
  if (kinds.length === 0) return <Notice kind="warning">This server does not add storage from the browser.</Notice>;

  return <AddStorageForm capabilities={advertised} kinds={kinds} />;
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

type FormDraft = Omit<StorageDraft, "provider"> & { provider: Provider | "s3-compatible" };

/**
 * compatibleCommands is the command line that adds the S3-compatible Bucket the form describes,
 * with each value typed so far as one quoted word and a word in capitals for each one missing,
 * then, only if the add succeeds, lists it or imports its inventory as the contents choice says.
 * A second command names the Bucket by the slug the add gives explicitly, the typed one or else
 * the bucket name, since a repeat add compares only a slug it is given.
 */
export function compatibleCommands(draft: Omit<StorageDraft, "kind" | "path" | "provider">, contents: Contents, system: ShellSystem = clientSystem() ?? "posix") {
  const word = (value: string, missing: string) => (value ? shellWord(value, system) : undefined) ?? missing;
  const storage = word(draft.slug || draft.name, "BUCKET");
  const add = [
    `varve storage add ${word(draft.name && `s3://${draft.name}`, "s3://BUCKET")}`,
    `--s3-region ${word(draft.region, "REGION")}`,
    "--endpoint-url URL",
    ...(draft.pathStyle ? ["--s3-path-style"] : []),
    ...(draft.slug || contents !== "none" ? [`--slug ${storage}`] : []),
  ].join(" ");
  // The second command runs only when the add succeeded; a Bucket recorded under another slug
  // fails the add with STORAGE_CONFLICT, so the second never runs against a Bucket of that name.
  if (contents === "list") return `${add} && varve inventory create ${storage}${draft.anonymous ? " --anonymous" : ""}`;
  if (contents === "existing") return `${add} && varve inventory import ${storage} ${word(draft.inventoryLocation, vocabulary["location"].term)}`;

  return add;
}

/**
 * credentialsCommand is the command line that adds the Bucket the form describes, with its
 * path style and slug as chosen, read with an AWS profile or a cloud account, which the browser
 * does not choose.
 */
function credentialsCommand(draft: FormDraft, system: ShellSystem = clientSystem() ?? "posix") {
  const word = (value: string, missing: string) => (value ? shellWord(value, system) : undefined) ?? missing;
  const slug = draft.slug ? [`--slug ${word(draft.slug, "SLUG")}`] : [];
  if (draft.provider === "gcs") return [`varve storage add ${word(draft.name && `gs://${draft.name}`, "gs://BUCKET")}`, "--cloud-account CLOUD_ACCOUNT", ...slug].join(" ");

  return [
    `varve storage add ${word(draft.name && `s3://${draft.name}`, "s3://BUCKET")}`,
    `--s3-region ${word(draft.region, "REGION")}`,
    ...(draft.pathStyle ? ["--s3-path-style"] : []),
    "--s3-profile NAME",
    ...slug,
  ].join(" ");
}

function AddStorageForm({ capabilities, kinds }: { capabilities: string[]; kinds: Kind[] }) {
  const [draft, setDraft] = useState<FormDraft>({ ...emptyDraft, kind: kinds[0] });
  // The person's marker choice for the typed path; every change of the path starts it again.
  const [markerTick, setMarkerTick] = useState<boolean>();
  const [errors, setErrors] = useState<FieldErrors>({});
  const [added, setAdded] = useState<Added>();
  const queryClient = useQueryClient();
  const router = useRouter();
  const offline = useOffline();
  const bucket = draft.kind === "bucket";
  const s3 = draft.provider === "s3";
  const cliSetup = bucket && draft.provider === "s3-compatible";
  const canList = capabilities.includes("inventories.create");
  const canImport = capabilities.includes("inventories.import");
  const noun = bucket ? "bucket" : "folder";
  const contents: Contents = (draft.contents === "list" && !canList) || (draft.contents === "existing" && !canImport) ? "none" : draft.contents;
  const canMark = !bucket && capabilities.includes("filesystems.marker");
  // Generation 0 is this page's own read of the proposal, which no setup list shares.
  const proposal = useQuery({
    queryKey: machineKeys.mounts(true, 0),
    queryFn: ({ signal }) => listMachineMounts(true, signal),
    enabled: canMark && capabilities.includes("machine.mounts"),
    retry: false,
  });
  const marker = canMark ? typedPathMarker(draft.path, proposal.data?.mounts) : { offered: false as const };
  const writesMarker = marker.offered && (markerTick ?? marker.ticked);

  const add = useMutation({
    mutationFn: async (request: NewStorage) => {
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
      const storage: Added = { address, folder, id: created.id, kind, name, ref, then: contents };
      // The storage exists from here on; a failure below leaves it added.
      setAdded(storage);

      if (contents === "list") await createInventory(storage.id, storage.kind === "bucket" && draft.anonymous);
      if (contents === "existing") {
        await importInventory(storage.id, draft.inventoryLocation);
        // The storage may have existed, with reads of another inventory still cached.
        await invalidateAfterUse(queryClient, storage.id);
      }
      return storage;
    },
    onSuccess: (storage) => router.navigate({ href: resourceHref(storage.kind, storage.address, storage.folder) }),
  });

  // The page says once that the server cannot be reached; the form stays, so Add can try again.
  const unreachable = offline || isUnreachable(add.error);
  // A press that failed for want of the server says nothing more once a later request reaches it.
  useEffect(() => {
    if (!offline && !added && isUnreachable(add.error)) add.reset();
  }, [offline]);

  function update(change: Partial<FormDraft>) {
    setDraft((current) => ({ ...current, ...change }));
    // Feedback about the last attempt does not describe an edited draft. The form cannot be
    // edited while an attempt runs, so no running attempt is ever detached from it.
    setAdded(undefined);
    add.reset();
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    let result;
    if (bucket) {
      const { provider } = draft;
      if (provider === "s3-compatible") return;
      result = bucketRequest({ ...draft, provider });
    } else {
      result = filesystemRequest(draft, writesMarker);
    }

    const found: FieldErrors = "errors" in result ? result.errors : {};
    if (contents === "existing" && !draft.inventoryLocation) found.inventoryLocation = "Enter where the inventory is.";
    setErrors(found);
    if ("errors" in result || Object.keys(found).length) return;

    setAdded(undefined);
    add.mutate(result.request);
  }

  return <form aria-labelledby="add-storage-title" className="add-storage-form" noValidate onSubmit={submit}>
    <div className="flex flex-col gap-1">
      <h1 className="page-title" id="add-storage-title">Add storage</h1>
      <p className="secondary text-sm">Adding a Bucket writes the record. An optional GCS location lookup also reads Bucket metadata. Adding a Filesystem reads the mount table and the marker at the mount top, and takes a first observation of the folder.</p>
      {capabilities.includes("machine.mounts") && <p className="text-sm"><LocationLink href={SETUP_HREF}>Find this machine's filesystems</LocationLink></p>}
    </div>
    {unreachable && <Unreachable />}

    <fieldset className="add-storage-section" disabled={add.isPending}>
      <legend className="section-title">What</legend>
      {kinds.length > 1 && <div className="segmented">
        <Choice checked={bucket} label="Bucket" name="kind" onChoose={() => update({ kind: "bucket" })} />
        <Choice checked={!bucket} label="Filesystem" name="kind" onChoose={() => update({ kind: "filesystem" })} />
      </div>}
      {bucket ? <>
        <div className="segmented">
          <Choice checked={s3} label="Amazon S3" name="provider" onChoose={() => update({ provider: "s3" })} />
          <Choice checked={cliSetup} label="S3-compatible" name="provider" onChoose={() => update({ provider: "s3-compatible" })} />
          <Choice checked={draft.provider === "gcs"} label="Google Cloud Storage" name="provider" onChoose={() => update({ provider: "gcs" })} />
        </div>
        <LabeledInput autoComplete="off" className="font-mono" error={errors.name} label="Bucket name" onChange={(event) => update({ name: event.target.value })} spellCheck={false} value={draft.name} />
        {(s3 || cliSetup) && <>
          <LabeledInput autoComplete="off" error={errors.region} label="Region" onChange={(event) => update({ region: event.target.value })} placeholder="us-east-1" spellCheck={false} value={draft.region} />
          <label className="add-storage-check window-choice">
            <input checked={draft.pathStyle} onChange={(event) => update({ pathStyle: event.target.checked })} type="checkbox" />
            <span>Use path-style addressing</span>
          </label>
        </>}
        {!cliSetup && <details className="text-sm">
          <summary>{s3 ? "Read it with an AWS profile or a cloud account" : "Link it to a cloud account"}</summary>
          <CommandLineOnly command={credentialsCommand(draft)}>
            {s3 ? "An AWS profile or a cloud account" : "A cloud account"} is chosen from the command line, not from the browser, so that a browser session cannot choose which credentials Varve uses. Run this in a terminal that uses the same Varve record{s3 ? <>, or add the Bucket with <code>--cloud-account CLOUD_ACCOUNT</code> in place of <code>--s3-profile NAME</code></> : ""}.
          </CommandLineOnly>
        </details>}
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
        <p className="meta" id="add-storage-slug-hint">The short name Varve shows for this storage. {bucket ? "Leave empty to use the bucket or container name if it is a valid slug and no resource uses it. Otherwise, enter a slug." : "Left empty, the filesystem has none and is named by its machine and path."}</p>
      </div>
    </fieldset>

    {(canList || canImport) && <fieldset className="add-storage-section" disabled={add.isPending}>
      <legend className="section-title">Its contents</legend>
      <div className="add-storage-choices">
        {canList && <ContentsChoice checked={contents === "list"} label="List it now" note="Varve lists the storage for Browse and Overview. The listing can omit entries it could not read." onChoose={() => update({ contents: "list" })} />}
        {canImport && <ContentsChoice checked={contents === "existing"} label="Use an existing inventory" note={`A Swath listing of this ${noun} that already exists.`} onChoose={() => update({ contents: "existing" })} />}
        <ContentsChoice checked={contents === "none"} label="Nothing yet" note={`Add the ${noun} now and list it later.`} onChoose={() => update({ contents: "none" })} />
      </div>
      {bucket && contents === "list" && capabilities.includes("inventories.access-mode") && <label className="add-storage-check window-choice">
        <input checked={draft.anonymous} onChange={(event) => update({ anonymous: event.target.checked })} type="checkbox" />
        <span>List without credentials (public bucket)</span>
      </label>}
      {contents === "existing" && <div className="flex flex-col gap-1">
        <LabeledInput aria-describedby="add-storage-inventory-hint" autoComplete="off" className="font-mono" error={errors.inventoryLocation} label="Inventory location" onChange={(event) => update({ inventoryLocation: event.target.value })} placeholder="/data/listings/run" spellCheck={false} value={draft.inventoryLocation} />
        <p className="meta" id="add-storage-inventory-hint">A Swath listing at an absolute path on the server’s machine or at an <code>s3://</code>, <code>gs://</code> or <code>az://</code> prefix. {vocabulary["import"].sentence} {vocabulary["in-varve-store"].sentence}</p>
      </div>}
    </fieldset>}

    {cliSetup
      ? <CommandLineOnly command={compatibleCommands(draft, contents)}>
        A custom endpoint is set from the command line, not from the browser, so that a browser session cannot point Varve at another host with your credentials. Run this in a terminal that uses the same Varve record, with the service's endpoint in place of <code>URL</code>.
      </CommandLineOnly>
      : <>
        {add.error && (added || !isUnreachable(add.error)) && <AddError added={added} error={add.error} onSlug={(slug) => update({ slug })} />}
        <div className="add-storage-actions">
          <Button disabled={add.isPending} type="submit">{add.isPending ? "Adding…" : added ? "Try again" : "Add"}</Button>
        </div>
      </>}
  </form>;
}

/** Choice is a native radio drawn as a segment, so arrow keys move between the options. */
function Choice({ checked, label, name, onChoose }: { checked: boolean; label: string; name: string; onChoose(): void }) {
  return <label className="segment segment-choice"><input checked={checked} className="sr-only" name={name} onChange={onChoose} type="radio" />{label}</label>;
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
function AddError({ added, error, onSlug }: { added?: Added; error: Error; onSlug(slug: string): void }) {
  if (added) {
    return <>
      <Notice kind="warning">
        {added.name} was added, but {added.then === "list" ? "its listing did not start" : "the inventory was not imported"}. <LocationLink href={resourceHref(added.kind, added.address, "")}>Open {added.name}</LocationLink>
        {" "}or <LocationLink href={inventoriesHref(added.ref)}>its inventories</LocationLink>.
      </Notice>
      {!isUnreachable(error) && <AppError error={error} />}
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
    <AppError error={error} />
    {move && <p className="text-sm whitespace-pre-wrap">{move}</p>}
  </>;
}
