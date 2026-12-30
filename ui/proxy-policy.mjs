import { createHash, timingSafeEqual } from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";

import protocols from "../api/v1/protocols.json" with { type: "json" };
import reportFormats from "../api/v1/report-formats.json" with { type: "json" };

export const cspNoncePlaceholder = "__VARVE_CSP_NONCE__";

const baseContentSecurityPolicy = "default-src 'self'; connect-src 'self'; img-src 'self'; style-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'";
const unavailableBody = JSON.stringify({ error: { code: "UNAVAILABLE", message: "Varve API is unavailable", details: {}, request_id: null } });

export function createSocketProxyAgent() {
  // Queue UI bursts above four requests instead of opening one Unix connection per request.
  return new http.Agent({ keepAlive: true, maxSockets: 4, maxFreeSockets: 4 });
}

export function sendProxyUnavailable(response) {
  if (response.headersSent || response.writableEnded) {
    response.destroy();
    return;
  }

  response.writeHead(502, {
    "content-type": "application/json; charset=utf-8",
    "cache-control": "no-store",
    "referrer-policy": "no-referrer",
    "x-content-type-options": "nosniff",
  });
  response.end(unavailableBody);
}

export function contentSecurityPolicy(nonce = "") {
  if (!nonce) return baseContentSecurityPolicy;
  if (!/^[A-Za-z0-9_-]{43}$/.test(nonce)) throw new TypeError("CSP nonce must be a 32-byte base64url value");

  return baseContentSecurityPolicy.replace("style-src 'self'", `style-src 'self' 'nonce-${nonce}'`);
}

export const basePathPlaceholder = "__VARVE_BASE_PATH__";

/**
 * injectBasePath gives the document the base path it is served under, as
 * internal/ui/handler.go does: in the meta element the page reads it from, and
 * at the start of each relative address of the document's own files. The
 * servers here serve at the root, so the base path is empty.
 */
export function injectBasePath(document, basePath = "") {
  if (document.split(basePathPlaceholder).length !== 2) throw new TypeError("HTML document must contain exactly one base path placeholder");

  return document.replace(basePathPlaceholder, basePath).replaceAll('="./', `="${basePath}/`);
}

export function injectCSPNonce(document, nonce) {
  if (!/^[A-Za-z0-9_-]{43}$/.test(nonce)) throw new TypeError("CSP nonce must be a 32-byte base64url value");
  if (document.split(cspNoncePlaceholder).length !== 2) throw new TypeError("HTML document must contain exactly one CSP nonce placeholder");

  return document.replace(cspNoncePlaceholder, nonce);
}

/**
 * maxShapedBody bounds the request bodies the proxy reads to check their shape, as the Go bridge does:
 * the server's body budget of 1 MiB as sent (api/v1, *The size of a body*), which alone bounds a tag value.
 */
export const maxShapedBody = 1048576;


/**
 * v1Routes mirrors the v1Routes list of internal/ui/handler.go: each api/v1 operation the browser
 * calls, its route below /api/v1 with each parameter segment in braces, and the query keys the
 * contract gives it. A route with `body` takes the body that shape admits, as isAdmittedBody
 * says, and no query unless it has query keys. A route with `emptyBody` is checked by its query
 * and refuses any body. A key in `repeated` may be given more than once.
 * ui/bridge-v1-cases.json holds the requests both lists are tested against.
 */
export const v1Routes = [
  { method: "GET", pattern: "/storage", optional: ["kind", "limit", "cursor"] },
  { method: "GET", pattern: "/storage/{storage}" },
  { method: "GET", pattern: "/storage/{storage}/path", required: ["path"], optional: ["include_automatic"] },
  { method: "GET", pattern: "/storage/{storage}/paths", optional: ["under_path", "nearest_descendants", "include_automatic", "limit", "cursor"] },
  { method: "GET", pattern: "/storage/{storage}/entries", optional: ["path", "source", "sort", "direction", "max_duration_seconds", "limit", "cursor", "include_automatic"] },
  {
    method: "GET",
    pattern: "/storage/{storage}/usage",
    optional: ["path", "depth", "sort", "include", "query", "resolution"],
    repeated: ["include"],
    queryValue: usageQueryValueAdmitted,
    emptyBody: true,
  },
  { method: "GET", pattern: "/storage/{storage}/path-patterns", optional: ["path", "read_large"], queryValue: patternsQueryValueAdmitted },
  { method: "GET", pattern: "/record" },
  { method: "GET", pattern: "/machines", optional: ["limit", "cursor"] },
  { method: "GET", pattern: "/machines/{machine}" },
  {
    method: "GET",
    pattern: "/machines/{machine_or_own}/usage",
    optional: ["path", "depth", "sort", "view", "include", "query", "resolution"],
    repeated: ["include"],
    queryValue: usageQueryValueAdmitted,
    emptyBody: true,
  },
  { method: "GET", pattern: "/protocols" },
  { method: "GET", pattern: "/report-formats" },
  { method: "GET", pattern: "/cloud-accounts", optional: ["limit", "cursor"] },
  { method: "GET", pattern: "/tag-keys", optional: ["include_varve", "limit", "cursor"] },
  {
    method: "GET",
    pattern: "/paths",
    optional: ["storage_ids", "under_path", "strictly_under", "machine", "machine_path", "include_varve", "include_automatic", "query", "include", "sort", "item_attributes", "direction", "limit", "cursor", "group_by", "group_sort", "group_limit", "group_unfiltered_keys", "group_attributes", "group_figures", "group_columns"],
    repeated: ["storage_ids", "include", "item_attributes", "group_by", "group_attributes"],
    emptyBody: true,
  },
  { method: "POST", pattern: "/paths/query", body: "v1Body" },
  { method: "GET", pattern: "/inventories", optional: ["storage", "status", "limit", "cursor"], emptyBody: true },
  { method: "GET", pattern: "/inventories/{inventory}", emptyBody: true },
  { method: "POST", pattern: "/inventories/{inventory}/cancel", body: "v1NoBody" },
  { method: "POST", pattern: "/inventories/{inventory}/resume", body: "v1NoBody" },
  { method: "POST", pattern: "/storage/{storage}/inventories", body: "v1InventoryCreateBody" },
  { method: "POST", pattern: "/storage/{storage}/inventories/commit", body: "v1InventoryCommitBody" },
  { method: "POST", pattern: "/storage/{storage}/paths", body: "v1PathCreateBody" },
  { method: "PATCH", pattern: "/storage/{storage}/path", required: ["path"], body: "v1PathPatchBody" },
  { method: "POST", pattern: "/storage/{storage}/path/refresh", required: ["path"], body: "v1RefreshBody" },
  { method: "POST", pattern: "/storage", body: "v1StorageCreateBody" },
  { method: "POST", pattern: "/storage-check", body: "v1StorageCheckBody" },
  { method: "PATCH", pattern: "/storage/{storage}", body: "v1StoragePatchBody" },
  { method: "PATCH", pattern: "/record/machine", body: "v1MachinePatchBody" },
  { method: "PATCH", pattern: "/machines/{machine}", body: "v1NamedMachinePatchBody" },
  { method: "GET", pattern: "/machines/{machine_or_own}/mounts", optional: ["all"], emptyBody: true },
];

/**
 * v1JSONMediaType is the Content-Type a v1 body admits: application/json, optionally with
 * charset=utf-8, ASCII letters in any case. internal/ui/handler.go holds the same pattern.
 */
const v1JSONMediaType = /^application\/json(?:[ \t]*;[ \t]*charset=utf-8)?$/i;

/** v1MergePatchMediaType is the Content-Type a v1 merge patch admits, as internal/ui/handler.go holds it. */
const v1MergePatchMediaType = /^application\/merge-patch\+json(?:[ \t]*;[ \t]*charset=utf-8)?$/i;

/** v1MediaTypes are the v1 body shapes that take a JSON body, each with the media type checked. */
const v1MediaTypes = new Map([
  ["v1Body", v1JSONMediaType],
  ["v1InventoryCreateBody", v1JSONMediaType],
  ["v1InventoryCommitBody", v1JSONMediaType],
  ["v1PathCreateBody", v1JSONMediaType],
  ["v1PathPatchBody", v1MergePatchMediaType],
  ["v1RefreshBody", v1JSONMediaType],
  ["v1StorageCreateBody", v1JSONMediaType],
  ["v1StorageCheckBody", v1JSONMediaType],
  ["v1StoragePatchBody", v1MergePatchMediaType],
  ["v1MachinePatchBody", v1MergePatchMediaType],
  ["v1NamedMachinePatchBody", v1MergePatchMediaType],
]);

/** fieldValues returns the value of every header field the request carries under name, in order. */
function fieldValues(request, name) {
  const raw = request.rawHeaders ?? [];
  const values = [];
  for (let index = 0; index + 1 < raw.length; index += 2) {
    if (raw[index].toLowerCase() === name) values.push(raw[index + 1]);
  }

  return values;
}

/**
 * isV1MediaTypeAdmitted reports whether a v1 body's request carries exactly one Content-Type
 * field, all ASCII, matching mediaType, and only ASCII Connection fields, none nominating
 * it: the proxy drops a nominated field, so the API would not receive the value checked here, and
 * the two lists trim only ASCII space alike. Node keeps only the first of repeated Content-Type
 * fields in `headers`, so the raw fields are counted.
 */
function isV1MediaTypeAdmitted(request, mediaType) {
  const ascii = /^[\x00-\x7f]*$/;
  const values = fieldValues(request, "content-type");
  if (values.length !== 1 || !ascii.test(values[0]) || !mediaType.test(values[0])) return false;

  const connection = fieldValues(request, "connection");
  if (!connection.every((field) => ascii.test(field))) return false;
  const nominated = connection.flatMap((field) => field.split(",")).map((name) => name.trim().toLowerCase());
  return !nominated.includes("content-type");
}

const slugPattern = /^[a-z0-9](?:[a-z0-9._-]{0,220}[a-z0-9])?$/;
const idShapePattern = /^[a-z][a-z0-9_]*_[0-9a-v]{20}$/i;
const tagKeyPattern = /^[a-z0-9][a-z0-9._-]{0,127}$/;

/**
 * A lookup slug must pass the bridge's slug checks and must not have the ID shape reserved by
 * `extid.HasTypedShape`.
 */
function isV1Slug(segment) {
  return slugPattern.test(segment) && !idShapePattern.test(segment) && !/^(?:[a-z]|file|s3|gs|az)$/.test(segment);
}

/**
 * isV1SegmentAdmitted reports whether an escaped segment fills one segment of a route. A parameter
 * admits only the canonical spelling of an ID in ASCII letters of any case, as the API reads an
 * ID (an inventory has no slug, so only its ID), a slug or a tag key, none of whose characters is
 * ever escaped, so an escape of any kind, an empty segment and a dot segment are refused. The
 * machine of listMachineMounts and getMachineUsage also admits `-`, the record's own machine.
 */
function isV1SegmentAdmitted(part, segment) {
  if (part === "{storage}") return isV1Slug(segment) || /^(?:fs|bk)_[0-9a-v]{19}[0g]$/i.test(segment);
  if (part === "{machine}") return isV1Slug(segment) || /^mch_[0-9a-v]{19}[0g]$/i.test(segment);
  if (part === "{machine_or_own}") return segment === "-" || isV1SegmentAdmitted("{machine}", segment);
  if (part === "{inventory}") return /^inv_[0-9a-v]{19}[0g]$/i.test(segment);
  if (part === "{tag_key}") return tagKeyPattern.test(segment);
  return part === segment;
}

/** matchV1 returns the api/v1 operation that a method and an escaped pathname name, or null. */
function matchV1(method, pathname) {
  const segments = pathname.slice("/api/v1/".length).split("/");
  return v1Routes.find((route) => {
    const pattern = route.pattern.slice(1).split("/");
    return route.method === method && pattern.length === segments.length && pattern.every((part, index) => isV1SegmentAdmitted(part, segments[index]));
  }) ?? null;
}

/**
 * apiRoute mirrors the route table of internal/ui/handler.go: the api/v1
 * namespace and nothing else. It returns null when the method and path match
 * no UI route, or { shape, v1 }: shape is "v1Query" or one of the v1 body
 * shapes, and v1 is the route's entry of v1Routes.
 */
export function apiRoute(method, requestURL) {
  const pathname = unchangedPathname(requestURL);
  if (pathname === null) return null;

  // The api/v1 namespace admits its own list and nothing else.
  if (!pathname.startsWith("/api/v1/")) return null;
  const v1 = matchV1(method, pathname);
  if (v1 === null) return null;
  return { shape: v1.body ?? "v1Query", v1 };
}

/**
 * isAllowedQuery reports whether the request URL's query and fragment have
 * the shape its route admits. Body-shaped routes admit no query at all.
 */
export function isAllowedQuery(requestURL, shape, v1) {
  const queryStart = requestURL.indexOf("?");
  if (requestURL.includes("#")) return false;
  const rawQuery = queryStart === -1 ? "" : requestURL.slice(queryStart + 1);
  if (shape === "v1Query") return v1QueryAdmitted(rawQuery, v1);
  // A v1 body route with query keys is checked by them as well as by its body.
  if (v1?.required || v1?.optional) return v1QueryAdmitted(rawQuery, v1);

  return queryStart === -1;
}

/** maxQueryPairs is the most &-separated pairs a query may hold, empty ones included: maxQueryPairs in internal/ui/handler.go. */
const maxQueryPairs = 10_000;

/**
 * queryKeyValues follows Go's url.ParseQuery: it gives each key's values, still escaped, or returns
 * null when Go would refuse the query.
 */
function queryKeyValues(rawQuery) {
  const pairs = rawQuery.split("&");
  if (pairs.length > maxQueryPairs) return null;

  const values = new Map();
  for (const pair of pairs) {
    if (pair.includes(";")) return null;
    if (pair === "") continue;
    if (/%(?![0-9a-fA-F]{2})/.test(pair)) return null;

    const separator = pair.indexOf("=");
    const key = queryBytes(separator === -1 ? pair : pair.slice(0, separator)).toString("utf8");
    values.set(key, [...(values.get(key) ?? []), separator === -1 ? "" : pair.slice(separator + 1)]);
  }

  return values;
}

/**
 * v1QueryAdmitted reports whether a raw query carries the route's required keys and only its allowed
 * keys and values, each key once unless the route lists it in `repeated`.
 */
function v1QueryAdmitted(rawQuery, v1) {
  const values = queryKeyValues(rawQuery);
  if (values === null) return false;

  const required = v1.required ?? [];
  const optional = v1.optional ?? [];
  const repeated = v1.repeated ?? [];
  for (const [key, list] of values) {
    if (!required.includes(key) && !optional.includes(key)) return false;
    if (list.length !== 1 && !repeated.includes(key)) return false;
    // A repeated key given once with an empty value is the empty list, with no value to check: emptyList in internal/ui/handler.go.
    const emptyList = repeated.includes(key) && list.length === 1 && list[0] === "";
    if (v1.queryValue && !emptyList && !list.every((value) => v1.queryValue(key, value))) return false;
  }
  return required.every((key) => values.has(key));
}

function queryBytes(escaped) {
  const bytes = escaped.replace(/\+/g, " ").replace(/%([0-9a-fA-F]{2})/g, (_, hex) => String.fromCharCode(Number.parseInt(hex, 16)));
  return Buffer.from(bytes, "latin1");
}

const usageQueryEnums = new Map([
  ["resolution", ["auto", "hour", "day", "week", "month", "quarter", "year"]],
  ["sort", ["size", "file_size", "on_disk", "files", "cost", "name"]],
]);

const usageParts = [
  "panel_path", "unfiltered", "timeline", "ages", "size_bands", "types", "largest_files",
  "largest_one_percent_size_bytes", "median_bytes", "described", "inspection", "tags", "hints", "kinds", "space",
];

/** patternsQueryValueAdmitted admits read_large as the boolean it is. */
function patternsQueryValueAdmitted(key, escaped) {
  const value = queryBytes(escaped).toString("utf8");
  return key !== "read_large" || value === "true" || value === "false";
}

function usageQueryValueAdmitted(key, escaped) {
  const allowed = usageQueryEnums.get(key);
  if (allowed) return allowed.includes(queryBytes(escaped).toString("utf8"));
  if (key === "include") return usageParts.includes(queryBytes(escaped).toString("utf8"));
  if (key === "query") {
    // The server reads the query; the bridge checks its length, as UsageQueryParam gives it.
    const bytes = queryBytes(escaped);
    const value = bytes.toString("utf8");
    const length = [...value].length;
    return length >= 1 && length <= 4096 && bytes.equals(Buffer.from(value, "utf8"));
  }
  return true;
}

/**
 * isAdmittedBody reports whether a raw request body is exactly the JSON
 * object a body-shaped route admits: for a v1 body any object, whose members the API checks, for a v1 inventory create {}
 * or {"anonymous": boolean}, for a v1 commit {"location": string}, for a v1
 * registration {"path": string}, for a v1 path edit an object whose members
 * are among description, tags and attributes, for a v1 refresh {} or
 * {"source": "live" or "inventory"}, for a v1 storage create what
 * isStorageCreateBody says, for a v1 storage check what isBucketBody says,
 * for a v1 storage edit {"inventory_id": string},
 * for a v1 machine edit an object whose members are among slug, description
 * and tags, for a named-machine edit the description and tags allowed by
 * MachinePatch, and for a v1 route that takes no body nothing at all.
 */
export function isAdmittedBody(raw, shape) {
  if (shape === "v1NoBody") return raw === "";

  let body;
  try {
    body = JSON.parse(raw);
  } catch {
    return false;
  }
  if (body === null || typeof body !== "object" || Array.isArray(body)) return false;

  if (shape === "v1Body") return true;
  if (repeatsChecked.has(shape)) {
    const depth = shape === "v1InventoryCreateBody" ? 3 : shape === "v1StorageCreateBody" || shape === "v1StorageCheckBody" ? 2 : 1;
    if (repeatsMember(raw, depth)) return false;
  }

  const keys = Object.keys(body);
  if (shape === "v1InventoryCommitBody") return keys.length === 1 && keys[0] === "location" && typeof body.location === "string";
  if (shape === "v1InventoryCreateBody") return isInventoryCreateBody(body);
  if (shape === "v1PathCreateBody") return keys.length === 1 && keys[0] === "path" && typeof body.path === "string";
  if (shape === "v1PathPatchBody") return keys.every((key) => key === "description" || key === "tags" || key === "attributes");
  if (shape === "v1RefreshBody") return keys.length === 0 || (keys.length === 1 && keys[0] === "source" && (body.source === "live" || body.source === "inventory"));
  if (shape === "v1StorageCreateBody") return isStorageCreateBody(body);
  if (shape === "v1StorageCheckBody") return isBucketBody(body, "uri", "options", "anonymous");
  if (shape === "v1StoragePatchBody") return keys.length === 1 && keys[0] === "inventory_id" && typeof body.inventory_id === "string";
  if (shape === "v1MachinePatchBody") return keys.every((key) => key === "slug" || key === "description" || key === "tags");
  if (shape === "v1NamedMachinePatchBody") {
    return keys.every((key) => key === "description" || key === "tags") && namedMachinePatchValuesAdmitted(body);
  }
  return false;
}

function namedMachinePatchValuesAdmitted({ description, tags }) {
  if (description !== undefined && !isNullableNonemptyString(description)) return false;
  if (tags === undefined || tags === null) return true;
  return typeof tags === "object" && !Array.isArray(tags) && Object.values(tags).every(isNullableNonemptyString);
}

function isNullableNonemptyString(value) {
  return value === null || (typeof value === "string" && value.length > 0);
}

/** repeatsChecked are the body shapes refused when an object in them repeats a member. */
const repeatsChecked = new Set(["v1InventoryCreateBody", "v1InventoryCommitBody", "v1PathCreateBody", "v1PathPatchBody", "v1RefreshBody", "v1StorageCreateBody", "v1StorageCheckBody", "v1StoragePatchBody", "v1MachinePatchBody", "v1NamedMachinePatchBody"]);

const isString = (value) => typeof value === "string";
const isBoolean = (value) => typeof value === "boolean";

const isObject = (value) => value !== null && typeof value === "object" && !Array.isArray(value);

/**
 * isInventoryCreateBody reports whether body starts a live listing ({} or {"anonymous": boolean})
 * or a server-side provider report conversion ({"report": {format, location, options?}}), refusing
 * non-server-settable or unknown report options at the bridge.
 */
function isInventoryCreateBody(body) {
  const keys = Object.keys(body);
  if (keys.length === 0) return true;
  if (keys.length === 1 && keys[0] === "anonymous") return isBoolean(body.anonymous);
  if (keys.length === 1 && keys[0] === "report") return isReportCreateBody(body.report);
  return false;
}

function isReportCreateBody(report) {
  if (!isObject(report) || !hasOnly(report, ["format", "location", "options"]) || !isString(report.format) || !isString(report.location)) {
    return false;
  }
  const format = reportFormats.items.find(({ name }) => name === report.format);
  if (!format || !format.server_supported || !isReportLocationAdmitted(format, report.location)) {
    return false;
  }
  return !Object.hasOwn(report, "options") || areReportOptionsAdmitted(format, report.options);
}

function isReportLocationAdmitted(format, location) {
  const separator = location.indexOf("://");
  if (separator < 0) return false;
  const scheme = location.slice(0, separator);
  if (!format.location.schemes.includes(scheme)) return false;
  const rest = location.slice(separator + 3);
  const slash = rest.indexOf("/");
  const authority = slash === -1 ? rest : rest.slice(0, slash);
  if (authority === "" || authority.includes("@")) return false;
  if (location.includes("?") || location.includes("#")) return false;
  if (/\p{Cc}/u.test(location)) return false;
  return true;
}

function areReportOptionsAdmitted(format, options) {
  if (!isObject(options)) return false;
  return Object.entries(options).every(([name, value]) => {
    const option = format.options.find((item) => item.name === name);
    if (!option || !option.server_settable) return false;
    return option.type === "bool" ? isBoolean(value) : isString(value);
  });
}

/**
 * filesystemMembers are the members the browser's form sends of a Filesystem it adds, each with the
 * JSON value it admits. Setup sends mount_only only as true, so a folder left after an unmount is
 * refused rather than registered on the filesystem that holds it.
 */
const filesystemMembers = new Map([["path", isString], ["write_marker", isBoolean], ["mount_only", (value) => value === true]]);

/**
 * isStorageCreateBody reports whether body adds one Filesystem, or one Bucket by its URI, with only
 * what the browser's form sends.
 */
function isStorageCreateBody(body) {
  if (Object.hasOwn(body, "slug") && !isString(body.slug)) return false;
  if (Object.hasOwn(body, "filesystem")) {
    return hasOnly(body, ["slug", "filesystem"]) && isObject(body.filesystem) &&
      Object.entries(body.filesystem).every(([name, value]) => filesystemMembers.get(name)?.(value) === true);
  }

  return isBucketBody(body, "slug", "uri", "options", "anonymous");
}

const hasOnly = (body, members) => Object.keys(body).every((name) => members.includes(name));

/**
 * isBucketBody reports whether body describes one Bucket by its URI with members alone. What names a
 * credential, an endpoint, a cloud account, a reader or a pricing setting stays with the CLI.
 */
function isBucketBody(body, ...members) {
  if (!hasOnly(body, members) || !isString(body.uri)) return false;
  // An alias URI expands to an endpoint_url on the server, so the browser
  // bridge refuses it just as it refuses options.endpoint_url.
  const separator = body.uri.indexOf("://");
  if (separator >= 0) {
    const scheme = body.uri.slice(0, separator).toLowerCase();
    if (protocols.items.some((protocol) => protocol.aliases?.some((alias) => alias.scheme === scheme))) return false;
  }
  if (Object.hasOwn(body, "anonymous") && !isBoolean(body.anonymous)) return false;
  return !Object.hasOwn(body, "options") || areOptionsAdmitted(body.uri, body.options);
}

/**
 * areOptionsAdmitted reports whether options is an object of options the protocol of uri describes,
 * each a string or a boolean, and none that names an endpoint or a credential. An option it does not
 * know is refused, since nothing tells what it names.
 */
function areOptionsAdmitted(uri, options) {
  if (!isObject(options)) return false;
  const protocol = protocols.items.find(({ scheme }) => uri.startsWith(`${scheme}://`));
  return Object.entries(options).every(([name, value]) =>
    protocol?.options.some((option) => option.name === name && option.class === "plain") && (isString(value) || isBoolean(value)));
}

/**
 * repeatsMember reports whether raw, already parsed as one JSON object, names
 * one member twice in an object at most `depths` objects or arrays deep, the
 * top level being 1, which JSON.parse hides by keeping the last. Names are
 * compared decoded, as Go's encoding/json compares them.
 */
function repeatsMember(raw, depths) {
  // One entry for each open object, its names so far, or array, null.
  const open = [];
  let expectName = false;
  for (let index = 0; index < raw.length; index++) {
    const char = raw[index];
    if (char === '"') {
      const end = jsonStringEnd(raw, index);
      const names = open.at(-1);
      if (expectName && names && open.length <= depths) {
        const name = JSON.parse(raw.slice(index, end + 1));
        if (names.has(name)) return true;
        names.add(name);
      }
      expectName = false;
      index = end;
    } else if (char === "{") {
      open.push(new Set());
      expectName = true;
    } else if (char === "[") {
      open.push(null);
    } else if (char === "}" || char === "]") {
      open.pop();
    } else if (char === ",") {
      expectName = open.at(-1) instanceof Set;
    }
  }

  return false;
}

/** jsonStringEnd returns the index of the quote that closes the JSON string opening at start. */
function jsonStringEnd(raw, start) {
  let index = start + 1;
  while (raw[index] !== '"') index += raw[index] === "\\" ? 2 : 1;

  return index;
}

const bodyShapes = new Set(["v1Body", "v1NoBody", "v1InventoryCreateBody", "v1InventoryCommitBody", "v1PathCreateBody", "v1PathPatchBody", "v1RefreshBody", "v1StorageCreateBody", "v1StorageCheckBody", "v1StoragePatchBody", "v1MachinePatchBody", "v1NamedMachinePatchBody"]);

const notPermitted = {
  status: 405,
  body: { error: { code: "INVALID_REQUEST", message: "The UI does not permit this API operation", details: {}, request_id: null } },
};

/**
 * readBoundedBody reads the whole request body, or resolves to null as soon
 * as it has read more than limit bytes. It then pauses the request and stops
 * reading, so a refusal need not wait for the rest of the body. Pausing,
 * unlike destroying the request, leaves the socket open for the refusal.
 */
function readBoundedBody(request, limit) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    const settle = (body) => {
      request.pause();
      request.off("data", onData).off("end", onEnd).off("error", onError);
      resolve(body);
    };
    const onData = (chunk) => {
      size += chunk.length;
      if (size > limit) settle(null);
      else chunks.push(chunk);
    };
    const onEnd = () => settle(Buffer.concat(chunks));
    const onError = (error) => {
      request.off("data", onData).off("end", onEnd);
      reject(error);
    };

    request.on("data", onData).once("end", onEnd).once("error", onError);
  });
}

/**
 * screenUnauthenticatedAPI applies the API policy of a proxy without a
 * session, such as the Vite dev server, as server.mjs --no-auth and the Go
 * bridge do: the route table, the query shape, the bounded body of a
 * body-shaped route, and the media type of a v1 body. It resolves to
 * { refusal: { status, body } } to send instead of forwarding, or to
 * { body }: the Buffer it read, which the proxy forwards in place of the
 * spent request stream, or null when it read nothing.
 */
export async function screenUnauthenticatedAPI(request) {
  const requestURL = request.url ?? "";
  // As the Go bridge does, refuse any target not in origin form and any literal `#` before a
  // route or shape is consulted: a browser never sends a fragment, and the two lists would read the path and
  // query around one apart.
  if (!requestURL.startsWith("/") || requestURL.includes("#")) return { refusal: notPermitted };
  const route = apiRoute(request.method ?? "", requestURL);
  if (route === null) return { refusal: notPermitted };
  if (!isAllowedQuery(requestURL, route.shape, route.v1)) return { refusal: notPermitted };
  if (route.shape === "v1Query" && route.v1.emptyBody) {
    const body = await readBoundedBody(request, maxShapedBody);
    return body === null || body.length !== 0 ? { refusal: notPermitted } : { body };
  }
  if (!bodyShapes.has(route.shape)) return { body: null };
  const mediaType = v1MediaTypes.get(route.shape);
  if (mediaType && !isV1MediaTypeAdmitted(request, mediaType)) return { refusal: notPermitted };

  const body = await readBoundedBody(request, maxShapedBody);
  if (body === null || !isAdmittedBody(body.toString("utf8"), route.shape)) return { refusal: notPermitted };
  return { body };
}

function unchangedPathname(requestURL) {
  const rawPathname = requestURL.split(/[?#]/, 1)[0];
  if (!rawPathname.startsWith("/")) return null;
  return rawPathname;
}

/**
 * isSPARoute is deliberately a namespace allowlist, never an extension heuristic. One storage's
 * inventories page admits exactly one storage slug or ID after `/inventories/`, nothing deeper.
 */
export function isSPARoute(pathname) {
  if (["/", "/setup", "/settings", "/add-storage", "/inventories"].includes(pathname)) return true;
  if (pathname.startsWith("/inventories/")) return isV1SegmentAdmitted("{storage}", pathname.slice("/inventories/".length));
  return pathname.startsWith("/s/");
}

/** assetDecision classifies the raw URL before filesystem path normalization. */
export function assetDecision(method, requestURL, assetRoot) {
  if (method !== "GET" && method !== "HEAD") return { status: 405 };

  const rawPathname = unchangedPathname(requestURL);
  if (rawPathname === null) return { status: 404 };
  if (isSPARoute(rawPathname)) return { status: 200, filename: path.join(assetRoot, "index.html"), shell: true };

  const relative = rawPathname.replace(/^\/+/, "");
  const filename = path.resolve(assetRoot, relative);
  const existingAsset = filename.startsWith(`${assetRoot}${path.sep}`) && fs.existsSync(filename) && !fs.statSync(filename).isDirectory();
  return existingAsset ? { status: 200, filename, shell: relative === "index.html" } : { status: 404 };
}

export function isLoopbackHost(host) {
  return host === "127.0.0.1" || host === "::1" || host === "localhost";
}

export function formatAuthority(host, port) {
  const formattedHost = host.includes(":") && !host.startsWith("[") ? `[${host}]` : host;
  return `${formattedHost}:${port}`;
}

export function selectedAuthority(bindHost, configuredAuthority, port) {
  if (isLoopbackHost(bindHost)) return formatAuthority(bindHost, port);
  if (!configuredAuthority) {
    throw new TypeError("VARVE_UI_AUTHORITY is required for a non-loopback bind");
  }

  let url;
  try {
    url = new URL(`http://${configuredAuthority}`);
  } catch {
    throw new TypeError("VARVE_UI_AUTHORITY must be a host or host:port");
  }
  if (url.username || url.password || url.pathname !== "/" || url.search || url.hash) {
    throw new TypeError("VARVE_UI_AUTHORITY must not include a scheme, path, credentials, query, or fragment");
  }
  if (configuredAuthority.includes("://")) {
    throw new TypeError("VARVE_UI_AUTHORITY must not include a scheme");
  }
  const configuredPort = url.port ? Number(url.port) : port;
  if (configuredPort !== port) {
    throw new TypeError(`VARVE_UI_AUTHORITY port must match the listener port ${port}`);
  }

  return formatAuthority(url.hostname, port);
}

export function isAllowedRequest(host, origin, allowedAuthority) {
  return host === allowedAuthority && (!origin || origin === `http://${allowedAuthority}`);
}

export function noAuthRequested(arguments_) {
  return arguments_.includes("--no-auth");
}

export function isJSONContentType(value) {
  return value?.split(";", 1)[0].trim().toLowerCase() === "application/json";
}

/**
 * equalToken compares two token strings whole, through fixed-size SHA-256
 * digests, so its time depends on neither their lengths nor where they differ.
 */
export function equalToken(left, right) {
  if (typeof left !== "string" || typeof right !== "string") return false;

  return timingSafeEqual(sha256(left), sha256(right));
}

function sha256(value) {
  return createHash("sha256").update(value).digest();
}

export function parseBootstrapBody(raw) {
  const body = JSON.parse(raw);
  if (body === null || typeof body !== "object" || Array.isArray(body)) {
    throw new TypeError("session body must be an object");
  }
  if (Object.keys(body).length !== 1 || typeof body.bootstrap !== "string") {
    throw new TypeError("session body must contain only a string bootstrap");
  }

  return body.bootstrap;
}
