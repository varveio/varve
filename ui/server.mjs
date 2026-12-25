import http from "node:http";
import https from "node:https";
import fs from "node:fs";
import path from "node:path";
import process from "node:process";
import { randomBytes } from "node:crypto";
import { fileURLToPath } from "node:url";
import {
  assetDecision,
  contentSecurityPolicy,
  createSocketProxyAgent,
  equalToken,
  injectBasePath,
  injectCSPNonce,
  isAllowedRequest,
  isJSONContentType,
  isLoopbackHost,
  noAuthRequested,
  parseBootstrapBody,
  screenUnauthenticatedAPI,
  selectedAuthority,
  sendProxyUnavailable,
} from "./proxy-policy.mjs";

const root = path.dirname(fileURLToPath(import.meta.url));
const assets = path.resolve(root, "..", "internal", "ui", "dist");
const host = process.env.VARVE_UI_HOST || "127.0.0.1";
const port = Number(process.env.VARVE_UI_PORT || "4173");
const configuredAuthority = process.env.VARVE_UI_AUTHORITY || "";
const socket = process.env.VARVE_SOCKET || defaultSocket();
const endpoint = process.env.VARVE_ENDPOINT ? configuredEndpoint(process.env.VARVE_ENDPOINT) : null;
const socketAgent = endpoint ? null : createSocketProxyAgent();
const noAuth = noAuthRequested(process.argv.slice(2));
const bootstrap = noAuth ? "" : randomBytes(24).toString("base64url");
const session = noAuth ? "" : randomBytes(32).toString("base64url");
const bootstrapDeadline = Date.now() + 120_000;
let bootstrapAvailable = true;
let allowedAuthority = "";

function defaultSocket() {
  const runtimeDirectory = process.env.XDG_RUNTIME_DIR;
  if (process.platform === "linux" && runtimeDirectory) {
    try {
      if (fs.statSync(runtimeDirectory).isDirectory()) {
        return path.join(runtimeDirectory, "varveio", "varve.sock");
      }
    } catch {
      // An unavailable runtime directory falls back to the temporary directory.
    }
  }

  return path.join(process.env.TMPDIR || "/tmp", `varveio-${process.getuid()}`, "varve.sock");
}

function normalizedEndpoint(value) {
  let url;
  try {
    url = new URL(value);
  } catch {
    // The parse error carries the whole input, userinfo included; neither it nor the value is reported.
    throw new Error("VARVE_ENDPOINT is not a valid URL");
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    throw new Error("VARVE_ENDPOINT must use http or https");
  }

  url.pathname = url.pathname.replace(/\/$/, "");
  if (!url.pathname.endsWith("/api")) {
    url.pathname = `${url.pathname}/api`.replace(/^\/\//, "/");
  }
  return url;
}

/** configuredEndpoint returns the normalized endpoint, or prints the fixed reason once and exits 1: never the value. */
function configuredEndpoint(value) {
  try {
    return normalizedEndpoint(value);
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exit(1);
  }
}

/** endpointForDisplay returns the endpoint's scheme, host, port and path only: never its userinfo, query or fragment. */
function endpointForDisplay(url) {
  return `${url.origin}${url.pathname}`;
}

function sendJSON(response, status, body) {
  response.writeHead(status, {
    "content-type": "application/json; charset=utf-8",
    "cache-control": "no-store",
    "referrer-policy": "no-referrer",
    "x-content-type-options": "nosniff",
  });
  response.end(JSON.stringify(body));
}

function stripHopByHopHeaders(source) {
  const headers = { ...source };
  const connection = Object.entries(headers).find(([name]) => name.toLowerCase() === "connection")?.[1];
  const nominated = String(connection ?? "").split(",").map((name) => name.trim().toLowerCase()).filter(Boolean);
  const fixed = new Set(["connection", "keep-alive", "te", "trailer", "transfer-encoding", "upgrade", ...nominated]);

  for (const name of Object.keys(headers)) {
    const lower = name.toLowerCase();
    if (fixed.has(lower) || lower.startsWith("proxy-")) delete headers[name];
  }

  return headers;
}

async function readBoundedBody(request, limit) {
  const chunks = [];
  let size = 0;
  let oversized = false;
  for await (const chunk of request) {
    size += chunk.length;
    if (size > limit) {
      oversized = true;
      continue;
    }
    chunks.push(chunk);
  }

  return oversized ? null : Buffer.concat(chunks);
}

async function exchangeSession(request, response) {
  if (!isJSONContentType(request.headers["content-type"])) {
    sendJSON(response, 400, { error: { code: "INVALID_REQUEST", message: "Session exchange requires application/json", details: {}, request_id: null } });
    return;
  }

  const raw = (await readBoundedBody(request, 4096))?.toString("utf8") ?? null;
  if (raw === null) {
    sendJSON(response, 413, { error: { code: "INVALID_REQUEST", message: "Session exchange body is too large", details: {}, request_id: null } });
    return;
  }

  let candidate;
  try {
    candidate = parseBootstrapBody(raw);
  } catch {
    sendJSON(response, 400, { error: { code: "INVALID_REQUEST", message: "Invalid session exchange", details: {}, request_id: null } });
    return;
  }

  if (!bootstrapAvailable || Date.now() > bootstrapDeadline || !equalToken(candidate, bootstrap)) {
    sendJSON(response, 401, { error: { code: "UNAUTHORIZED", message: "The UI launch token is invalid or expired", details: {}, request_id: null } });
    return;
  }

  bootstrapAvailable = false;
  sendJSON(response, 200, { token: session });
}

function sendNotPermitted(response) {
  sendJSON(response, 405, { error: { code: "INVALID_REQUEST", message: "The UI does not permit this API operation", details: {}, request_id: null } });
}

async function proxy(request, response) {
  if (!noAuth && !equalToken(request.headers["x-varve-ui-session"] || "", session)) {
    sendJSON(response, 401, { error: { code: "UNAUTHORIZED", message: "A valid UI session is required", details: {}, request_id: null } });
    return;
  }
  // One screener decides the route, its query and its body for every proxy.
  const screened = await screenUnauthenticatedAPI(request);
  if (screened.refusal) {
    sendNotPermitted(response);
    return;
  }

  forward(request, response, screened.body);
}

/** forward sends the request upstream, with body replacing the request stream when the proxy has already read it. */
function forward(request, response, body) {
  const incoming = new URL(request.url, "http://ui.local");
  const headers = stripHopByHopHeaders(request.headers);
  delete headers["x-varve-ui-session"];
  // A cookie or bearer credential the browser holds for the UI host is not the API host's to read.
  delete headers.cookie;
  delete headers.authorization;
  if (body !== null) headers["content-length"] = String(body.length);
  const requestOptions = endpoint
    ? {
        protocol: endpoint.protocol,
        hostname: endpoint.hostname,
        port: endpoint.port || undefined,
        path: `${endpoint.pathname}${incoming.pathname.slice("/api".length)}${incoming.search}`,
        method: request.method,
        headers: { ...headers, host: endpoint.host },
      }
    : { socketPath: socket, path: request.url, method: request.method, headers, agent: socketAgent };
  const upstream = (endpoint?.protocol === "https:" ? https : http).request(requestOptions, (upstreamResponse) => {
    const upstreamHeaders = stripHopByHopHeaders(upstreamResponse.headers);
    // The UI origin keeps no cookie state; an upstream cookie never reaches the browser.
    delete upstreamHeaders["set-cookie"];
    response.writeHead(upstreamResponse.statusCode || 502, {
      ...upstreamHeaders,
      "cache-control": "no-store",
      "referrer-policy": "no-referrer",
      "x-content-type-options": "nosniff",
    });
    upstreamResponse.pipe(response);
  });

  upstream.setTimeout(30_000, () => upstream.destroy(new Error("upstream timeout")));
  upstream.on("error", () => sendProxyUnavailable(response));
  if (body === null) request.pipe(upstream);
  else upstream.end(body);
}

function securityHeaders(response, cacheControl, nonce = "") {
  response.setHeader("cache-control", cacheControl);
  response.setHeader("content-security-policy", contentSecurityPolicy(nonce));
  response.setHeader("referrer-policy", "no-referrer");
  response.setHeader("x-content-type-options", "nosniff");
}

function serveAsset(request, response) {
  const decision = assetDecision(request.method, request.url, assets);
  if (decision.status !== 200) {
    response.writeHead(decision.status, decision.status === 405 ? { allow: "GET, HEAD" } : undefined);
    response.end();
    return;
  }

  const filename = decision.filename;

  const contentType = filename.endsWith(".html") ? "text/html; charset=utf-8" : filename.endsWith(".js") ? "text/javascript; charset=utf-8" : filename.endsWith(".css") ? "text/css; charset=utf-8" : "application/octet-stream";
  response.setHeader("content-type", contentType);
  if (decision.shell) {
    const nonce = randomBytes(32).toString("base64url");
    let document;
    try {
      document = injectBasePath(injectCSPNonce(fs.readFileSync(filename, "utf8"), nonce));
    } catch {
      sendJSON(response, 500, { error: { code: "INTERNAL", message: "UI document is unavailable", details: {}, request_id: null } });
      return;
    }

    securityHeaders(response, "no-cache", nonce);
    response.writeHead(200);
    response.end(request.method === "GET" ? document : undefined);
    return;
  }

  securityHeaders(response, "public, max-age=31536000, immutable");
  response.writeHead(200);
  if (request.method === "GET") fs.createReadStream(filename).pipe(response);
  else response.end();
}

const server = http.createServer((request, response) => {
  const requestHost = request.headers.host || "";
  const origin = request.headers.origin;
  if (!isAllowedRequest(requestHost, origin, allowedAuthority)) {
    sendJSON(response, 403, { error: { code: "FORBIDDEN", message: "Foreign Host or Origin is not permitted", details: {}, request_id: null } });
    return;
  }

  const pathname = new URL(request.url, "http://ui.local").pathname;
  if (pathname === "/ui/config" && request.method === "GET") {
    sendJSON(response, 200, { auth_required: !noAuth, clients_read: true });
  }
  else if (pathname === "/ui/session" && request.method === "POST") {
    void exchangeSession(request, response).catch(() => {
      if (!response.headersSent) sendJSON(response, 500, { error: { code: "INTERNAL", message: "Session exchange failed", details: {}, request_id: null } });
      else response.destroy();
    });
  }
  else if (pathname === "/api" || pathname.startsWith("/api/")) {
    void proxy(request, response).catch(() => {
      if (!response.headersSent) sendJSON(response, 500, { error: { code: "INTERNAL", message: "The UI proxy failed", details: {}, request_id: null } });
      else response.destroy();
    });
  }
  else serveAsset(request, response);
});

server.once("close", () => socketAgent?.destroy());

server.listen(port, host, () => {
  const address = server.address();
  try {
    allowedAuthority = selectedAuthority(host, configuredAuthority, address.port);
  } catch (error) {
    console.error(error instanceof Error ? error.message : error);
    server.close(() => process.exitCode = 1);
    return;
  }
  const launchURL = `http://${allowedAuthority}/${noAuth ? "" : `#bootstrap=${bootstrap}`}`;
  console.log(`Varve UI listening at ${launchURL}`);
  console.log(endpoint ? `Proxying to ${endpointForDisplay(endpoint)}` : `Proxying to unix://${socket}`);
  if (noAuth) {
    console.warn("WARNING: UI authentication is disabled. Anyone who can reach this listener can read and edit the record, add a disk and write a marker file at its top, write inventory listings into a folder under the record's home, and list storage using the server's credentials.");
  }
  if (!isLoopbackHost(host)) {
    console.warn("Warning: the development UI proxy is network-visible; use a trusted network only.");
  }
});
