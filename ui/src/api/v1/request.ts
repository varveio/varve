import { withBase } from "../../basePath";
import { endSession, sessionHeader } from "../session";
import type { components } from "../v1.gen";

/** ErrorBody is the contract's one failure shape. Its code may be one this build does not know. */
export type ErrorBody = components["schemas"]["ErrorBody"];

/**
 * APIFailure is a failed api/v1 request. `body` is the server's error body, or one made here when
 * the request never reached the server or its answer carried none; `status` is null when there
 * was no answer.
 */
export class APIFailure extends Error {
  /** explained says the page has already told the person of this failure, in its one place for it: a control then says nothing of its own. */
  explained = false;

  constructor(readonly body: ErrorBody, readonly status: number | null) {
    super(body.message);
    this.name = "APIFailure";
  }

  get code() {
    return this.body.code;
  }
}

function failure(code: ErrorBody["code"], message: string, status: number | null, details: ErrorBody["details"] = {}) {
  return new APIFailure({ code, message, details, request_id: null }, status);
}

declare const checkedRoute: unique symbol;

/** Route is an api/v1 request path built by `route`, so each of its parameter segments was checked. */
export type Route = string & { readonly [checkedRoute]: true };

/**
 * route builds an api/v1 request path from a template, escaping each interpolated segment. A
 * segment that is empty, `.` or `..` is refused before any request, since the URL parser would
 * drop it and send the request to another route.
 */
export function route(strings: TemplateStringsArray, ...segments: string[]): Route {
  let built = `/api/v1${strings[0]}`;
  segments.forEach((segment, index) => {
    if (segment === "" || segment === "." || segment === "..") {
      throw failure("INVALID_REQUEST", `"${segment}" cannot name a resource`, null, { segment });
    }
    built += `${encodeURIComponent(segment)}${strings[index + 1]}`;
  });

  return built as Route;
}

/**
 * Query is a request's query parameters; an undefined value is left out and an empty string is
 * kept. A list is its parameter once per element, in order.
 */
export type Query = Record<string, string | number | boolean | readonly string[] | undefined>;

/** withQuery is the address of `path` with `query`, as `get` sends it. */
export function withQuery(path: Route, query: Query | undefined): string {
  const parameters = new URLSearchParams();
  for (const [key, value] of Object.entries(query ?? {})) {
    if (Array.isArray(value)) for (const element of value) parameters.append(key, element);
    else if (value !== undefined) parameters.set(key, String(value));
  }

  return parameters.size === 0 ? path : `${path}?${parameters}`;
}

/** statusCodes names the code of a failure whose answer carried no error body, by its status. */
const statusCodes: Record<number, ErrorBody["code"]> = {
  400: "INVALID_REQUEST",
  401: "UNAUTHORIZED",
  403: "FORBIDDEN",
  404: "NOT_FOUND",
  499: "CANCELED",
  501: "NOT_IMPLEMENTED",
  502: "UNAVAILABLE",
  503: "UNAVAILABLE",
  504: "UNAVAILABLE",
};

/** errorBody reads a failure's error body, or makes one from the status when the answer has none. */
function errorBody(answer: unknown, status: number): ErrorBody {
  const body = typeof answer === "object" && answer !== null && "error" in answer ? answer.error : undefined;
  if (typeof body !== "object" || body === null || !("code" in body) || typeof body.code !== "string") {
    return { code: statusCodes[status] ?? "INTERNAL", message: `The server answered ${status} without an error body`, details: {}, request_id: null };
  }

  const fields = body as Partial<Record<keyof ErrorBody, unknown>>;
  return {
    code: body.code as ErrorBody["code"],
    message: typeof fields.message === "string" ? fields.message : `Request failed (${status})`,
    details: typeof fields.details === "object" && fields.details !== null && !Array.isArray(fields.details) ? fields.details as ErrorBody["details"] : {},
    request_id: typeof fields.request_id === "string" ? fields.request_id : null,
  };
}

/** TOO_MANY_REQUESTS is what a read says while it is asked to slow down; the retry rule asks again by itself. */
export const TOO_MANY_REQUESTS = "Too many requests just now. This will try again shortly.";

/**
 * tooManyRequests is the failure of a 429, whatever its body: a rate limit in front of the server
 * answers in its own words, often a page of HTML. `details.retry_after_seconds` is the wait its
 * `Retry-After` header asks for, where it gives one in seconds.
 */
function tooManyRequests(response: Response): ErrorBody {
  const seconds = Number(response.headers.get("retry-after") ?? "");
  return { code: "UNAVAILABLE", message: TOO_MANY_REQUESTS, details: Number.isFinite(seconds) && seconds > 0 ? { retry_after_seconds: seconds } : {}, request_id: null };
}

/** get reads one api/v1 route with the UI session and throws an APIFailure for every failure. */
export async function get<T>(path: Route, query?: Query, signal?: AbortSignal): Promise<T> {
  return send<T>(withQuery(path, query), {}, signal);
}

/**
 * BRIDGE_BODY_LIMIT is the most UTF-8 bytes of body the browser's bridge reads to check a request:
 * `maxShapedBody` in internal/ui/handler.go and ui/proxy-policy.mjs, which refuse a longer body.
 * It is the server's body budget of 1 MiB as sent (api/v1, *The size of a body*).
 */
export const BRIDGE_BODY_LIMIT = 1048576;

/**
 * post sends one api/v1 request with a JSON body and the UI session, and throws an APIFailure for
 * every failure, as `get` does. A route that names its path in the query takes `query`. A body
 * longer than the bridge reads is refused before any request, since the bridge would refuse it.
 */
export async function post<T>(path: Route, body: unknown, signal?: AbortSignal, query?: Query): Promise<T> {
  return sendBody<T>("POST", "application/json", withQuery(path, query), body, signal);
}

/**
 * patch sends one api/v1 JSON Merge Patch (`application/merge-patch+json`) with the UI session,
 * under the rules of `post`: an absent member is unchanged, null removes and a value sets.
 */
export async function patch<T>(path: Route, body: object, signal?: AbortSignal, query?: Query): Promise<T> {
  return sendBody<T>("PATCH", "application/merge-patch+json", withQuery(path, query), body, signal);
}

/** sendBody sends a request with a JSON body, refusing before any request one the bridge would refuse. */
async function sendBody<T>(method: "POST" | "PATCH", mediaType: string, url: string, body: unknown, signal: AbortSignal | undefined): Promise<T> {
  const json = JSON.stringify(body);
  const size = json === undefined ? 0 : new TextEncoder().encode(json).length;
  if (size > BRIDGE_BODY_LIMIT) {
    throw failure("INVALID_REQUEST", `The request is too large for the browser's bridge: ${size} bytes, at most ${BRIDGE_BODY_LIMIT}`, null, { size_bytes: size, limit_bytes: BRIDGE_BODY_LIMIT });
  }

  return send<T>(url, { method, headers: { "content-type": mediaType }, body: json }, signal);
}

let readOnlyHandler = (_write: boolean): string | undefined => undefined;

/**
 * whenRefusedReadOnly sets what the page does when the server refuses a request as read-only
 * (403 `READ_ONLY`). `write` says the request was not a GET: a write, where a read-only server
 * shows its editing controls or was restarted with `--read-only` since the page read the record.
 * What the handler returns is what it told the person: it becomes the failure's message, and the
 * failure is marked `explained`, so a control that shows its own errors does not say it a second time.
 */
export function whenRefusedReadOnly(handler: (write: boolean) => string | undefined): void {
  readOnlyHandler = handler;
}

/** ownError is a failure for a control to say itself: none where the page has already explained it (`APIFailure.explained`). */
export function ownError<E>(error: E | null | undefined): E | undefined {
  return error == null || (error instanceof APIFailure && error.explained) ? undefined : error;
}

type ConnectionState = "connecting" | "connected" | "offline";

let connectionState: ConnectionState = "connecting";
const connectionListeners = new Set<() => void>();

/** subscribeToConnection listens for changes in the outcome of the browser's latest API contact. */
export function subscribeToConnection(listener: () => void) {
  connectionListeners.add(listener);

  return () => { connectionListeners.delete(listener); };
}

/** getConnectionState reads the browser's current API connection state. */
export function getConnectionState() {
  return connectionState;
}

function reportConnection(state: ConnectionState) {
  if (state === connectionState) return;
  connectionState = state;
  for (const listener of connectionListeners) listener();
}

/** RequestObserver sees each api/v1 request as `send` makes it: its method, its address before the base path, and its body. */
export type RequestObserver = (method: string, url: string, body: string | undefined) => void;

let observeRequest: RequestObserver | undefined;

/**
 * observeRequestsForTest has `observer` see every api/v1 request the page makes, before it is sent.
 * The test setup checks each against the browser's bridge (ui/proxy-policy.mjs).
 */
export function observeRequestsForTest(observer: RequestObserver | undefined) {
  observeRequest = observer;
}

/** send makes one api/v1 request, under the server's base path, and reads its JSON answer, or the failure it is. */
async function send<T>(url: string, init: { method?: string; headers?: Record<string, string>; body?: string }, signal: AbortSignal | undefined): Promise<T> {
  observeRequest?.(init.method ?? "GET", url, init.body);
  let response: Response;
  try {
    response = await fetch(withBase(url), { ...init, headers: { accept: "application/json", ...init.headers, ...sessionHeader() }, signal });
  } catch {
    if (signal?.aborted) throw failure("CANCELED", "The request was canceled", null);
    reportConnection("offline");
    throw failure("UNAVAILABLE", "The Varve API could not be reached", null);
  }

  let answer: unknown;
  try {
    answer = await response.json();
  } catch {
    // A cancellation while the body is read is still a cancellation.
    if (signal?.aborted) throw failure("CANCELED", "The request was canceled", null);
    answer = undefined;
  }
  const refused = response.ok ? undefined : response.status === 429 ? tooManyRequests(response) : errorBody(answer, response.status);
  if (response.status === 429) {
    // Something in front of the server asked the page to slow down: the server was reached, and said nothing of its own.
  } else if (response.status === 401) {
    // The browser server refused this tab's session, so the tab is no longer connected to it.
    endSession();
  } else {
    // The browser's bridge answers 502 UNAVAILABLE when it cannot reach Varve: no contact either.
    reportConnection(response.status === 502 && refused?.code === "UNAVAILABLE" ? "offline" : "connected");
  }
  const said = refused?.code === "READ_ONLY" ? readOnlyHandler((init.method ?? "GET") !== "GET") : undefined;
  if (refused) {
    const refusal = new APIFailure({ ...refused, message: said ?? refused.message }, response.status);
    refusal.explained = said !== undefined;
    throw refusal;
  }
  if (answer === undefined) throw failure("INTERNAL", "The server's answer is not JSON", response.status);

  return answer as T;
}

/** Page is one page of a contract list. */
export type Page<T> = { items: T[]; total: number; next_cursor: string | null };

/** PAGE_LIMIT is the contract's largest page, so a whole list takes as few requests as it can. */
const PAGE_LIMIT = 1000;

/**
 * every reads a whole contract list, page after page, and returns its items in the server's
 * order. A cursor the server repeats is refused rather than read forever.
 */
export async function every<T>(path: Route, query: Query = {}, signal?: AbortSignal): Promise<T[]> {
  const items: T[] = [];
  const seen = new Set<string>();
  let cursor: string | undefined;
  for (;;) {
    const page = await get<Page<T>>(path, { ...query, limit: PAGE_LIMIT, cursor }, signal);
    items.push(...page.items);
    if (page.next_cursor === null) return items;
    if (seen.has(page.next_cursor)) throw failure("INTERNAL", "The server repeated a page cursor", 200);

    seen.add(page.next_cursor);
    cursor = page.next_cursor;
  }
}

/**
 * idShape is the spelling both API lists reserve for an ID and never admit as a slug: any type code,
 * a letter then letters, digits and `_`, then `_` and 20 base32hex characters, all of either case
 * (`extid.HasTypedShape` in internal/extid).
 */
const idShape = /^[a-z][a-z0-9_]*_[0-9a-v]{20}$/i;
const slugShape = /^[a-z0-9](?:[a-z0-9._-]{0,220}[a-z0-9])?$/;

/** lookupIDs are the canonical IDs each lookup by handle admits: its own types, with a payload of 12 bytes. */
const lookupIDs = {
  storage: /^(?:fs|bk)_[0-9a-v]{19}[0g]$/,
  machine: /^mch_[0-9a-v]{19}[0g]$/,
};

/** Lookup names a read of one resource by slug or ID from an address: `getStorage` or `getMachine`. */
export type Lookup = keyof typeof lookupIDs;

/**
 * lookupHandle returns the handle a lookup sends for an address segment, or null when the lookup
 * cannot name it, so it is not asked for. A segment with the reserved ID shape is an ID, read in its
 * canonical lowercase spelling as the address bar may hold another, and named only when its type and
 * payload are valid for the lookup; any other segment must be a slug the contract allows, which is
 * none of `file`, `s3`, `gs`, `az` or one letter.
 */
export function lookupHandle(lookup: Lookup, segment: string): string | null {
  if (idShape.test(segment)) {
    const id = segment.toLowerCase();
    return lookupIDs[lookup].test(id) ? id : null;
  }

  return slugShape.test(segment) && !/^(?:[a-z]|file|s3|gs|az)$/.test(segment) ? segment : null;
}
