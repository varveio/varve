import type { Entry, EntryPage } from "../api/v1/contents";
import type { Path } from "../api/v1/paths";
import type { components } from "../api/v1.gen";

/*
 * The explorer's tests state their fixtures as rows of the page (the legacy PathRow and Child
 * shapes) and answer the legacy routes. v1Wire serves the api/v1 reads the explorer makes from
 * those handlers: it asks the handler for the legacy route that held the same read and answers
 * with the contract's body built from the rows. Every other request reaches the handler as sent.
 */

type Row = Record<string, unknown>;
type Handler = (input: string | URL | Request, init?: RequestInit) => Response | Promise<Response>;
type Facts = components["schemas"]["EntryFacts"];

const TIME = "2026-08-25T12:00:00.000000000Z";

function str(value: unknown) {
  return typeof value === "string" ? value : null;
}

function facts(value: unknown): Facts | null {
  if (!value || typeof value !== "object") return null;
  const row = value as Row;
  return { size_bytes: Number(row.bytes ?? 0), allocated_bytes: typeof row.allocated_bytes === "number" ? row.allocated_bytes : null, last_modified_at: str(row.modified_at) };
}

function subtree(value: unknown) {
  const stated = facts(value);
  return stated && { file_count: Number((value as Row).count ?? 0), unsized_files: 0, unmeasured_entries: 0, ...stated };
}

/** v1Path is a registered row as the contract's Path. */
export function v1Path(row: Row): Path {
  const tags = (row.tags ?? {}) as Record<string, { value: string; inherited_from: string | null }>;
  const exclusions = row.exclusions as Record<string, number> | null | undefined;
  const observed = row.kind != null || row.observed_at != null;

  return {
    storage_id: String(row.storage_id),
    path: String(row.path),
    registered_at: str(row.registered_at) ?? TIME,
    updated_at: str(row.registered_at) ?? TIME,
    description: str(row.description),
    tags: Object.fromEntries(Object.entries(tags).filter(([, tag]) => tag.inherited_from === null).map(([key, tag]) => [key, tag.value])),
    effective_tags: Object.fromEntries(Object.entries(tags).map(([key, tag]) => [key, { value: tag.value, inherited: tag.inherited_from !== null, inherited_from: tag.inherited_from }])),
    attributes: (row.attributes ?? {}) as Path["attributes"],
    registration_method: "manual",
    observation: observed
      ? {
        observed_at: str(row.observed_at) ?? TIME, current_through: str(row.observed_at) ?? TIME,
        source: row.observation_source === "inventory" ? "inventory" : "live",
        inventory_id: str(row.observation_inventory_id),
        kind: (row.kind ?? "directory") as components["schemas"]["ObservedKind"],
        coverage: row.coverage === "truncated" ? "truncated" : "full",
        entry: facts(row.exact),
        subtree: subtree(row.stats),
        exclusions: exclusions ? { permission_denied: exclusions.permission_denied ?? 0, nested_mount: exclusions.nested_mount ?? 0, symlink: exclusions.symlink ?? 0, over_budget: exclusions.budget ?? 0, io_error: exclusions.io_error ?? 0 } : null,
      }
      : null,
  };
}

/** v1Entry is a listed row, below `parent`, as the contract's Entry. */
export function v1Entry(row: Row, parent: string): Entry {
  const path = String(row.path);
  const inert = row.key_base64 !== undefined;
  const below = parent === "" || parent.endsWith("/") ? parent : `${parent}/`;
  const kind = (row.type ?? (path.endsWith("/") ? "prefix" : "file")) as Entry["kind"];

  return {
    path: inert ? null : path,
    display_name: path.startsWith(below) ? path.slice(below.length) : path,
    raw_key: inert ? String(row.key_base64) : null,
    kind,
    entry: facts(row.listing_exact),
    subtree: subtree(row.listing_stats),
    issue: (row.issue ?? null) as Entry["issue"],
    raw_link_target: null,
    registration: row.registered ? v1Path(row) : null,
    ...(row.effective_tags ? { effective_tags: row.effective_tags as Entry["effective_tags"] } : {}),
    ...(row.estimated_storage_cost ? { estimated_storage_cost: row.estimated_storage_cost as Entry["estimated_storage_cost"] } : {}),
  };
}

/** A one-level live listing prices the object and leaves the prefix total unknown. */
export const pricedLivePage: EntryPage = {
  path: "",
  listing: { source: "live", inventory_id: null, coverage: "full", observed_at: TIME, current_through: TIME },
  pricing: { service: "aws-s3", region: "us-east-1", dimensions: {}, currency: "USD", rates_as_of: "2026-11-21", price_basis: "provider" },
  items: [
    v1Entry({ path: "logs/" }, ""),
    {
      ...v1Entry({ path: "data.bin", type: "object", listing_exact: { bytes: 1073741824 } }, ""),
      estimated_storage_cost: { monthly_usd: "0.023000", billable_bytes: 1073741824, unpriced_objects: 0, unpriced_bytes: 0, price_basis: "provider", objects_at_minimum: 0 },
    },
  ],
  total: 2,
  next_cursor: null,
  hidden_automatic_count: 0,
  warnings: [],
};

const legacySorts: Record<string, string> = { name: "path", file_size: "bytes", modified: "modified_at" };

function legacyPath(path: string) {
  return path === "" ? "" : `/${path.split("/").map(encodeURIComponent).join("/")}`;
}

/** legacyChildren is the legacy children route that held a listing or registered-view read. */
function legacyChildren(storage: string, path: string, view: "contents" | "registered", query: URLSearchParams) {
  const parameters = new URLSearchParams({ view });
  for (const [name, value] of query) {
    if (name === "sort") parameters.set(name, legacySorts[value] ?? value);
    else if (name !== "path" && name !== "under_path" && name !== "nearest_descendants" && name !== "include_automatic") parameters.set(name, value);
  }

  return `/api/storage/id/${storage}/children${legacyPath(path)}?${parameters}`;
}

async function body(response: Response) {
  return response.json() as Promise<Row>;
}

const jsonBody = { "content-type": "application/json" };

/** written is a legacy metadata receipt as the api/v1 answer of a path write. */
async function written(answer: Response) {
  if (!answer.ok) return answer;

  const row = await body(answer);
  return Response.json({ registration: v1Path(row), created: Boolean(row.changed), changed: row.changed !== false, refresh: { outcome: "skipped", source: null, error: null } });
}

/** refreshed is a legacy refresh receipt as the api/v1 answer of a refresh. */
async function refreshed(answer: Response) {
  if (!answer.ok) return answer;

  const row = await body(answer);
  if (row.inventory) return Response.json(row);
  const scope = (row.scope ?? {}) as Row;
  const kept = (row.unchanged_samples ?? []) as Row[];
  const registration = v1Path(scope);
  return Response.json({
    target: { storage_id: registration.storage_id, path: registration.path },
    registration,
    source: scope.observation_source === "inventory" ? "inventory" : "live",
    inventory_id: null,
    observed_at: str(scope.observed_at) ?? TIME, current_through: str(scope.observed_at) ?? TIME,
    updated_count: Number(row.updated_prefix_count ?? 0),
    unchanged_count: Number(row.unchanged_prefix_count ?? 0),
    unchanged: kept.map((sample) => ({ path: String(sample.path), reason: sample.reason ?? "superseded" })),
  });
}

/** legacyEdit is the legacy request of a path edit, which the explorer sends one member at a time. */
function legacyEdit(base: string, edit: Row): [string, RequestInit] {
  const [member, value] = Object.entries(edit)[0] ?? [];
  if (member === "description") return value === null ? [`${base}/description`, { method: "DELETE" }] : [`${base}/description`, { method: "PUT", headers: jsonBody, body: JSON.stringify({ description: value }) }];

  const entries = Object.entries((value ?? {}) as Row);
  const removed = entries.find(([, entry]) => entry === null)?.[0];
  if (member === "tags") return removed === undefined ? [`${base}/tags`, { method: "PATCH", headers: jsonBody, body: JSON.stringify({ tags: value }) }] : [`${base}/tags?${new URLSearchParams({ key: removed })}`, { method: "DELETE" }];
  return removed === undefined ? [`${base}/attributes`, { method: "PATCH", headers: jsonBody, body: JSON.stringify({ attributes: value }) }] : [`${base}/attributes`, { method: "DELETE", headers: jsonBody, body: JSON.stringify({ keys: [removed] }) }];
}

/**
 * legacyWrite answers an api/v1 path write from a handler of the legacy write route it maps onto
 * one for one, so a test's fake of that route and its check of the request still hold; null when
 * the request is no path write.
 */
async function legacyWrite(url: URL, init: RequestInit | undefined, handler: Handler) {
  const match = /^\/api\/v1\/storage\/([^/]+)\/(paths|path|path\/refresh)$/.exec(url.pathname);
  if (!match || !init?.method || init.method === "GET") return null;

  const [, storage, route] = match;
  const sent = JSON.parse(String(init.body ?? "{}")) as Row;
  const path = url.searchParams.get("path") ?? "";
  const base = `/api/storage/id/${storage}`;
  if (route === "paths") return written(await handler(`${base}/registration${legacyPath(String(sent.path))}`, { method: "PUT", headers: jsonBody, body: "{}" }));
  if (route === "path/refresh") return refreshed(await handler(`${base}/refresh`, { method: "POST", headers: jsonBody, body: JSON.stringify({ path, coverage_requirement: "allow_truncated", ...(sent.source ? { from: sent.source } : {}) }) }));

  const [target, request] = legacyEdit(base, sent);
  const [operation, query] = target.slice(base.length + 1).split("?");
  return written(await handler(`${base}/${operation}${legacyPath(path)}${query ? `?${query}` : ""}`, request));
}

/** v1Wire answers the explorer's api/v1 reads and path writes from a handler of the legacy routes. */
export function v1Wire(handler: Handler): Handler {
  return async (input, init) => {
    const url = new URL(String(input), "http://varve.test");
    const write = await legacyWrite(url, init, handler);
    if (write) return write;

    const match = /^\/api\/v1\/storage\/([^/]+)\/(path|paths|entries)$/.exec(url.pathname);
    if (!match) return handler(input, init);

    const [, storage, read] = match;
    if (read === "path") {
      const path = url.searchParams.get("path") ?? "";
      const answer = await handler(`/api/storage/id/${storage}/prefixes${legacyPath(path)}`, init);
      if (!answer.ok) return answer;

      const row = await body(answer);
      if (!row.registered) return Response.json({ error: { code: "PATH_NOT_REGISTERED", message: "not registered", details: {}, request_id: null } }, { status: 404 });
      return Response.json(v1Path({ ...row, path }));
    }

    const path = url.searchParams.get(read === "paths" ? "under_path" : "path") ?? "";
    const answer = await handler(legacyChildren(storage, path, read === "paths" ? "registered" : "contents", url.searchParams), init);
    if (!answer.ok) return answer;

    const page = await body(answer);
    const items = (page.items ?? []) as Row[];
    if (read === "paths") return Response.json({ items: items.filter((row) => row.registered !== false).map(v1Path), total: items.length, next_cursor: str(page.next_cursor) });

    const listing = (page.listing ?? {}) as Row;
    const entries: EntryPage = {
      path,
      items: items.map((row) => v1Entry(row, path)),
      total: typeof page.total === "number" ? page.total : null,
      next_cursor: str(page.next_cursor),
      hidden_automatic_count: 0,
      listing: { source: (listing.source ?? url.searchParams.get("source")) === "inventory" ? "inventory" : "live", inventory_id: str(listing.inventory_id), observed_at: str(listing.observed_at) ?? TIME, current_through: str(listing.observed_at) ?? TIME, coverage: listing.coverage === "truncated" ? "truncated" : "full", nested_mount_count: typeof listing.nested_mount_count === "number" ? listing.nested_mount_count : undefined },
      warnings: (page.warnings ?? []) as EntryPage["warnings"],
      ...(page.pricing ? { pricing: page.pricing as EntryPage["pricing"] } : {}),
    };
    return Response.json(entries);
  };
}
