import protocolList from "../../../api/v1/protocols.json";
import reportFormatList from "../../../api/v1/report-formats.json";
import type { Protocol } from "../api/v1/protocols";
import type { ReportFormat } from "../api/v1/reportFormats";
import type { QueryClient } from "@tanstack/react-query";
import { vi } from "vitest";
import type { CloudAccount } from "../api/v1/cloudAccounts";
import { machineKeys, type Machine, type MountReport, type RecordInfo } from "../api/v1/machines";
import type { Path } from "../api/v1/paths";
import type { ErrorBody } from "../api/v1/request";
import type { Storage } from "../api/v1/storage";

/** The contract's example story: the machine devbox, its Filesystem work, and the S3 Bucket archive of lab-aws. */
export const devbox = {
  id: "mch_d6jc2rofctc5g3p2m7f0",
  slug: "devbox",
  description: "The lab's shared dev box",
  tags: { owner: "dana" },
  filesystem_count: 1,
  created_at: "2026-11-18T10:02:11.482019334Z",
  updated_at: "2026-11-18T10:07:15.300412008Z",
} satisfies Machine;

export const labbox = {
  ...devbox,
  id: "mch_d6jc2rofctc5g3p2m7f8",
  slug: "labbox",
  description: null,
  tags: {},
  filesystem_count: 0,
} satisfies Machine;

export const work = {
  id: "fs_d6jc2s8fctc5g3p2m7g0",
  slug: "work",
  kind: "filesystem",
  uri: "file:///mnt/work",
  description: "Scratch disk of the lab's dev box",
  tags: { site: "lab-2" },
  attributes: {},
  live_listing: true,
  inventory_retention: "two",
  anonymous: false,
  inventory_id: null,
  created_at: "2026-11-18T10:02:11.482019334Z",
  updated_at: "2026-11-18T10:05:40.006120933Z",
  filesystem: { machine_id: devbox.id, path: "/mnt/work", marker_required: false, boot_volume_group: null },
  options: null,
  pricing_settings: null,
  protocol: null,
  cloud_account_id: null,
  reader: null,
} satisfies Storage;

/** analytics is an HDFS Filesystem: one of no machine, whose listings record no space on disk. */
export const analytics = {
  ...work,
  id: "fs_d6jc2s8fctc5g3p2m7k0",
  slug: "analytics",
  uri: "hdfs://analytics",
  description: null,
  tags: {},
  live_listing: false,
  filesystem: null,
  protocol: "hdfs",
  reader: "server",
} satisfies Storage;

export const archive = {
  id: "bk_d6jc2u0fctc5g3p2m7hg",
  slug: "archive",
  kind: "bucket",
  uri: "s3://example-archive",
  description: null,
  tags: {},
  attributes: {},
  live_listing: false,
  inventory_retention: "two",
  anonymous: false,
  inventory_id: "inv_d6jd41gfctc5g3p2m7j0",
  created_at: "2026-11-19T11:41:20.118204530Z",
  updated_at: "2026-11-19T11:41:20.118204530Z",
  protocol: "s3",
  cloud_account_id: "ca_d6jc2tgfctc5g3p2m7h0",
  filesystem: null,
  options: { region: "eu-west-1" },
  pricing_settings: null,
  reader: "client",
} satisfies Storage;

export const labAWS = {
  id: "ca_d6jc2tgfctc5g3p2m7h0",
  slug: "lab-aws",
  name: "Lab AWS",
  provider: "aws",
  provider_account_id: "123456789012",
  description: null,
  tags: {},
  aws: { profile: null },
  bucket_count: 1,
  created_at: "2026-11-19T11:40:02.730118406Z",
  updated_at: "2026-11-19T11:40:55.018334671Z",
} satisfies CloudAccount;

export const record = { home_path: "/home/dana/.varveio", own_machine: devbox, default_machine_slug: null, server: { features: [], read_only: false, default_reader: "server", drop_offs: [] } } satisfies RecordInfo;

/** readOnlyRecord is the record as a read-only server answers it: no `live.` feature, no `inventory.create`. */
export const readOnlyRecord = { ...record, home_path: null, server: { features: ["query.groups"], read_only: true, default_reader: "server", drop_offs: [] } } satisfies RecordInfo;

/**
 * answerRecord puts the record's read in `client` as answered for good: a server that writes, or
 * with `writes` false a read-only one. A page rendered on its own then knows which without a
 * request (useCanWrite).
 */
export function answerRecord(client: QueryClient, writes = true) {
  client.setQueryDefaults(machineKeys.record, { staleTime: Infinity });
  client.setQueryData(machineKeys.record, writes ? record : readOnlyRecord);
}

/** archiveRoot is the root of archive, refreshed from its inventory. */
export const archiveRoot = {
  storage_id: archive.id,
  path: "",
  description: null,
  tags: {},
  effective_tags: {},
  attributes: {},
  registration_method: "manual",
  registered_at: "2026-11-19T11:41:20.118204530Z",
  updated_at: "2026-11-19T11:41:20.118204530Z",
  observation: {
    observed_at: "2026-11-20T08:00:00.000000000Z", current_through: "2026-11-20T08:00:00.000000000Z",
    source: "inventory",
    inventory_id: "inv_d6jd41gfctc5g3p2m7j0",
    kind: "prefix",
    coverage: "full",
    entry: null,
    subtree: { file_count: 3, size_bytes: 2048, allocated_bytes: null, unsized_files: 0, unmeasured_entries: 0, last_modified_at: null },
    exclusions: null,
  },
} satisfies Path;

/** devboxMounts is the contract's report of devbox's root disk and its data disk, `work`. */
export const devboxMounts = {
  machine_id: devbox.id,
  mounts: [
    { path: "/", label: null, docker_volume: null, device: "/dev/nvme0n1p2", filesystem_type: "ext4", kind: "local", space: { total_bytes: 250790436864, free_bytes: 180353347584, available_bytes: 167540989952 }, container_root: false, parent_path: null, covered_by: null, omitted_mount_count: 1, omitted_reason: null, recommendation: "add", marker_recommended: false, storage_id: null },
    { path: "/mnt/work", label: null, docker_volume: null, device: "/dev/nvme1n1p1", filesystem_type: "ext4", kind: "local", space: { total_bytes: 1000204886016, free_bytes: 412316860416, available_bytes: 361301037056 }, container_root: false, parent_path: "/", covered_by: null, omitted_mount_count: 0, omitted_reason: null, recommendation: "add", marker_recommended: false, storage_id: work.id },
  ],
} satisfies MountReport;

/** page is one whole page of a contract list. */
export function page<T>(items: T[]) {
  return { items, total: items.length, next_cursor: null };
}

/** Failure is an answer with the contract's error body. */
export class Failure {
  constructor(readonly status: number, readonly code: ErrorBody["code"], readonly message = `${code} answer`, readonly details: ErrorBody["details"] = {}) {}
}

/**
 * fakeAPI answers fetch from `answers`, keyed by the request path without its query: a value is
 * sent as JSON, a Failure as its error body, and a function gives the answer for the URL asked. A
 * request it has no answer for is listed in `unexpected` and answered NOT_FOUND, so a test can
 * tell a read it did not expect.
 */
export function fakeAPI(answers: Record<string, unknown>) {
  const unexpected: string[] = [];
  const fetcher = vi.fn(async (input: string | URL | Request) => {
    const path = String(input).split("?", 1)[0];
    if (!(path in answers)) {
      unexpected.push(path);
      return Response.json({ error: { code: "NOT_FOUND", message: `no answer for ${path}`, details: {}, request_id: null } }, { status: 404 });
    }

    const given = answers[path];
    const answered = typeof given === "function" ? given(new URL(String(input), "http://varve.test")) : given;
    const answer = answered instanceof Promise ? await answered : answered;
    if (answer instanceof Failure) return Response.json({ error: { code: answer.code, message: answer.message, details: answer.details, request_id: null } }, { status: answer.status });
    return Response.json(answer);
  });
  vi.stubGlobal("fetch", fetcher);

  return { fetcher, unexpected };
}

/** storyAnswers is the contract's story on every read these pages make; with `readOnly`, as a read-only server tells it. */
export function storyAnswers({ readOnly = false } = {}): Record<string, unknown> {
  return {
    "/api/v1/record": readOnly ? readOnlyRecord : record,
    "/api/v1/storage": page<Storage>([archive, work]),
    "/api/v1/storage/work": work,
    "/api/v1/storage/archive": archive,
    "/api/v1/machines": page<Machine>([devbox, labbox]),
    "/api/v1/machines/devbox": devbox,
    "/api/v1/machines/labbox": labbox,
    "/api/v1/cloud-accounts": page<CloudAccount>([labAWS]),
    "/api/v1/storage/archive/path": archiveRoot,
  };
}

type Fetch = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;

/** legacyMount is an entry of the old mounts proposal as the contract's Mount. */
function legacyMount(item: Record<string, any>) {
  const suggestions: Record<string, string> = { ticked: "add", unticked: "skip", hidden: "hide" };
  return {
    path: item.path,
    label: item.name ?? null,
    docker_volume: item.docker_volume ?? null,
    device: item.source ?? "",
    filesystem_type: item.fstype ?? "",
    kind: item.kind,
    space: item.capacity ?? null,
    container_root: item.container_root ?? false,
    parent_path: item.under ?? null,
    covered_by: item.counted_in ?? null,
    omitted_mount_count: item.mounts_left_out ?? 0,
    omitted_reason: item.left_out ?? null,
    recommendation: suggestions[item.suggestion] ?? "skip",
    marker_recommended: item.marker_suggestion === undefined ? null : item.marker_suggestion === "ticked",
    storage_id: item.filesystem?.id ?? null,
  };
}

/** legacyStorage is an old Filesystem or Bucket answer as the contract's Storage. */
function legacyStorage(resource: Record<string, any>): Storage {
  if (String(resource.id).startsWith("fs_")) {
    const path = String(resource.locator ?? "file:///").slice("file://".length);
    return { ...work, id: resource.id, slug: resource.slug ?? null, filesystem: { ...work.filesystem, machine_id: resource.machine?.id ?? devbox.id, path, boot_volume_group: resource.boot_volume_group ?? null } } as Storage;
  }

  return { ...archive, id: resource.id, slug: resource.slug ?? resource.name } as Storage;
}

/** legacyInventory is an old inventory answer as the contract's, for a listing of `storage`. */
function legacyInventory(storage: string, inventory: Record<string, any>) {
  const progress = inventory.progress ? { entry_count: inventory.progress.entries_listed ?? 0, size_bytes: inventory.progress.object_bytes_listed ?? null, allocated_bytes: null, updated_at: inventory.progress.as_of ?? null } : null;
  const failure = (message: unknown) => typeof message === "string" ? { code: "LISTING_FAILED", message, details: {}, request_id: null } : null;
  return {
    id: inventory.id,
    storage_id: storage,
    status: inventory.status === "requested" ? "pending" : inventory.status,
    in_use: inventory.in_use === true,
    progress,
    error: failure(inventory.error_reason),
    use_error: failure(inventory.use_error),
  };
}

/** legacyFailure is an old error answer as the contract's, a missing machine name as SLUG_REQUIRED. */
async function legacyFailure(response: Response) {
  const { error } = await response.json();
  const codes: Record<string, string> = { FILESYSTEM_ON_OTHER_MACHINE: "ON_OTHER_MACHINE" };
  const body = error.code === "MACHINE_NAME_REQUIRED"
    ? { ...error, code: "SLUG_REQUIRED", details: { resource: "machine", candidate: null, reason: "invalid" } }
    : { details: {}, ...error, code: codes[error.code] ?? error.code };
  return Response.json({ error: { request_id: null, ...body } }, { status: response.status });
}

/**
 * legacyWire answers the browser's v1 storage, machine and inventory calls through `old`, a fake
 * of the old routes, so a test of those calls keeps its old fixtures: the mounts, adding a
 * Filesystem or a Bucket, the storage list, the record's own machine and naming it, the machines
 * list, starting, importing and reading a listing, and a root's read once its listing is in use,
 * which the old fake answers as the refresh of the root from that listing. Every other request
 * reaches `old` as it is.
 */
export function legacyWire(old: Fetch): Fetch {
  // The storage of each listing started, which the old route to read it names.
  const listed = new Map<string, string>();

  return async (input, init) => {
    const url = String(input);
    const answer = async (path: string, request: RequestInit | undefined, map: (body: any) => unknown) => {
      const response = await old(path, request);
      return response.ok ? Response.json(map(await response.json())) : legacyFailure(response);
    };

    if (url.startsWith("/api/v1/machines/-/mounts")) {
      return answer(url.includes("all=true") ? "/api/machine/mounts?all=true" : "/api/machine/mounts", undefined, (body) => ({ machine_id: null, mounts: body.items.map(legacyMount) }));
    }
    if (url === "/api/v1/storage" && init?.method === "POST") {
      const request = JSON.parse(String(init.body));
      if (request.filesystem) {
        const { path, write_marker: marker, mount_only: mountOnly } = request.filesystem;
        const body = { locator: `file://${String(path).split("/").map(encodeURIComponent).join("/")}`, ...(request.slug ? { slug: request.slug } : {}), ...(marker ? { write_marker: true } : {}), ...(mountOnly ? { mount_only: true } : {}) };
        return answer("/api/filesystems", { ...init, body: JSON.stringify(body) }, (created) => ({ storage: legacyStorage(created.filesystem), created: true, registration_result: null, marker: created.marker ? { path: `${path}/.varveio-fs`, outcome: created.marker.outcome === "replaced" ? "written" : created.marker.outcome, error: created.marker.outcome === "failed" ? { code: "MARKER_CONFLICT", message: "", details: { reason: "not_writable" }, request_id: null } : null } : null }));
      }
      const [scheme, name] = String(request.uri).split("://");
      const bucket = scheme === "s3" ? { provider: "s3", name, region: request.options.region, ...(request.options.path_style ? { use_path_style: true } : {}) } : { provider: "gcs", name };
      return answer("/api/buckets", { ...init, body: JSON.stringify({ ...bucket, ...(request.slug ? { slug: request.slug } : {}) }) }, (created) => ({ storage: legacyStorage(created.bucket), created: true, registration_result: null, marker: null }));
    }
    if (url === "/api/v1/protocols") return Response.json(protocolList);
    if (url === "/api/v1/record") {
      return answer("/api/machine", undefined, (machine) => ({ home_path: "/home/dana/.varveio", own_machine: machine.id ? { ...devbox, id: machine.id, slug: machine.name } : null, default_machine_slug: machine.default_name ?? null, server: { features: [] } }));
    }
    if (url === "/api/v1/record/machine") {
      const { slug } = JSON.parse(String(init?.body));
      return answer("/api/machine", { ...init, method: "PUT", body: JSON.stringify({ name: slug }) }, (machine) => ({ ...devbox, id: machine.id, slug: machine.name }));
    }
    if (url.startsWith("/api/v1/storage?")) {
      const [filesystems, buckets] = await Promise.all(["/api/filesystems", "/api/buckets"].map(async (path) => (await (await old(path)).json()).items ?? []));
      return Response.json(page([...filesystems, ...buckets].map(legacyStorage)));
    }
    const started = /^\/api\/v1\/storage\/([^/?]+)\/inventories(\/commit)?$/.exec(url);
    if (started && init?.method === "POST") {
      const [, storage, imported] = started;
      return answer(`/api/storage/id/${storage}/inventories${imported ?? ""}`, init, (created) => {
        listed.set(created.inventory.id, storage);
        return { inventory: legacyInventory(storage, created.inventory), created: created.created ?? true };
      });
    }
    const inventory = /^\/api\/v1\/inventories\/([^/?]+)$/.exec(url);
    if (inventory && listed.has(inventory[1])) {
      const storage = listed.get(inventory[1])!;
      return answer(`/api/storage/id/${storage}/inventories/${inventory[1]}`, undefined, (read) => legacyInventory(storage, read));
    }
    const root = /^\/api\/v1\/storage\/([^/?]+)\/path\?path=$/.exec(url);
    if (root && [...listed.values()].includes(root[1])) {
      const inventoryID = [...listed].filter(([, storage]) => storage === root[1]).at(-1)![0];
      const refresh = { method: "POST", body: JSON.stringify({ path: "", from: "inventory", expect_inventory_id: inventoryID }) };
      return answer(`/api/storage/id/${root[1]}/refresh`, refresh, (receipt) => {
        const scope = receipt.scope;
        const kept = receipt.unchanged_samples?.some((sample: { path: string }) => sample.path === "");
        const subtree = scope.stats ? { file_count: scope.stats.count, size_bytes: scope.stats.bytes, allocated_bytes: scope.stats.allocated_bytes ?? null, last_modified_at: null } : null;
        const exclusions = kept || !subtree || !scope.exclusions ? null : { ...scope.exclusions, over_budget: scope.exclusions.budget };
        return { ...archiveRoot, storage_id: root[1], observation: { ...archiveRoot.observation, kind: "directory", inventory_id: inventoryID, coverage: scope.coverage ?? "full", subtree, exclusions } };
      });
    }
    if (url.startsWith("/api/v1/machines?")) {
      return answer("/api/machines", undefined, (body) => page(body.items.map((machine: Record<string, string>) => ({ ...devbox, id: machine.id, slug: machine.name }))));
    }

    return old(input, init);
  };
}

/** protocols are those this build's server lists storage by, as GET /protocols lists them. */
export const protocols = protocolList.items as Protocol[];

/** reportFormats are the native provider report formats this build exposes, as GET /report-formats lists them. */
export const reportFormats = reportFormatList.items as ReportFormat[];
