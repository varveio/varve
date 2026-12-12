import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import crypto from "node:crypto";
import { once } from "node:events";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import { syncBuiltinESMExports } from "node:module";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { Readable } from "node:stream";
import test from "node:test";
import {
  apiRoute,
  assetDecision,
  contentSecurityPolicy,
  cspNoncePlaceholder,
  createSocketProxyAgent,
  equalToken,
  formatAuthority,
  injectBasePath,
  injectCSPNonce,
  isAdmittedBody,
  isAllowedQuery,
  isAllowedRequest,
  isJSONContentType,
  isSPARoute,
  maxShapedBody,
  noAuthRequested,
  parseBootstrapBody,
  screenUnauthenticatedAPI,
  selectedAuthority,
  sendProxyUnavailable,
  v1Routes,
} from "./proxy-policy.mjs";

const proxyEntrypoints = [
  {
    arguments: ["server.mjs", "--no-auth"],
    name: "shipped proxy",
    portEnvironment: "VARVE_UI_PORT",
  },
  {
    arguments: ["node_modules/vite/bin/vite.js"],
    name: "Vite development proxy",
    portEnvironment: "VARVE_UI_DEV_PORT",
  },
];

async function availablePort() {
  const server = http.createServer();
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  const { port } = server.address();
  await new Promise((resolve) => server.close(resolve));
  return port;
}

function proxyRequest(port, { body, headers = {}, method = "GET", pathname = "/api/v1/record" } = {}) {
  return new Promise((resolve, reject) => {
    const request = http.request({
      hostname: "127.0.0.1",
      port,
      path: pathname,
      method,
      headers: {
        host: `127.0.0.1:${port}`,
        ...headers,
      },
    }, (response) => {
      const chunks = [];
      response.on("data", (chunk) => chunks.push(chunk));
      response.once("end", () => resolve({
        body: Buffer.concat(chunks).toString("utf8"),
        headers: response.headers,
        status: response.statusCode,
      }));
    });
    request.once("error", reject);
    request.end(body);
  });
}

async function waitForProxy(port, child, logs) {
  const deadline = Date.now() + 10_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`proxy exited before listening\n${logs.join("")}`);
    try {
      const response = await proxyRequest(port, { pathname: "/ui/config" });
      if (response.status === 200) return;
    } catch {
      // The child has not bound its listener yet.
    }
    await new Promise((resolve) => setTimeout(resolve, 25));
  }

  throw new Error(`proxy did not start\n${logs.join("")}`);
}

async function stopChild(child) {
  if (child.exitCode !== null) return;
  const exited = once(child, "exit");
  child.kill("SIGTERM");
  await exited;
}

test("socket proxy agent reuses a bounded upstream connection pool", () => {
  const agent = createSocketProxyAgent();
  try {
    assert.equal(agent.keepAlive, true);
    assert.equal(agent.maxSockets, 4);
    assert.equal(agent.maxFreeSockets, 4);
  } finally {
    agent.destroy();
  }
});

test("socket proxy agent queues a UI burst onto the bounded pool", async () => {
  const directory = mkdtempSync(path.join(os.tmpdir(), "varve-proxy-socket-"));
  const socketPath = path.join(directory, "varve.sock");
  const agent = createSocketProxyAgent();
  let connectionCount = 0;
  let listening = false;
  const server = http.createServer((_request, response) => {
    setTimeout(() => {
      response.setHeader("content-type", "application/json");
      response.end("{}");
    }, 10);
  });
  server.on("connection", () => connectionCount++);

  try {
    await new Promise((resolve, reject) => {
      server.once("error", reject);
      server.listen(socketPath, () => {
        listening = true;
        server.off("error", reject);
        resolve();
      });
    });

    await Promise.all(Array.from({ length: 14 }, () => new Promise((resolve, reject) => {
      const request = http.request({ socketPath, path: "/api/storage/query", method: "POST", agent }, (response) => {
        response.resume();
        response.once("end", resolve);
      });
      request.once("error", reject);
      request.end("{}");
    })));

    assert.equal(connectionCount, 4);
  } finally {
    agent.destroy();
    if (listening) await new Promise((resolve) => server.close(resolve));
    rmSync(directory, { recursive: true, force: true });
  }
});

for (const entrypoint of proxyEntrypoints) {
  test(`${entrypoint.name} reuses bounded Unix-socket connections and returns one JSON 502`, async () => {
    const directory = mkdtempSync(path.join(os.tmpdir(), "varve-proxy-integration-"));
    const socketPath = path.join(directory, "varve.sock");
    const port = await availablePort();
    const upstreamSockets = new Set();
    const upstreamRequests = [];
    let connectionCount = 0;
    let upstreamListening = false;
    let child;
    const logs = [];
    const upstream = http.createServer((request, response) => {
      upstreamRequests.push(request.headers);
      request.resume();
      request.once("end", () => {
        setTimeout(() => {
          response.setHeader("content-type", "application/json");
          response.setHeader("connection", "keep-alive, x-upstream-hop");
          response.setHeader("keep-alive", "timeout=5");
          response.setHeader("x-upstream-hop", "remove me");
          response.end("{}");
        }, 10);
      });
    });
    upstream.on("connection", (socket) => {
      connectionCount++;
      upstreamSockets.add(socket);
      socket.once("close", () => upstreamSockets.delete(socket));
    });

    try {
      await new Promise((resolve, reject) => {
        upstream.once("error", reject);
        upstream.listen(socketPath, () => {
          upstreamListening = true;
          upstream.off("error", reject);
          resolve();
        });
      });

      const environment = {
        ...process.env,
        CI: "1",
        VARVE_SOCKET: socketPath,
        VARVE_UI_HOST: "127.0.0.1",
        VARVE_UI_DEV_HOST: "127.0.0.1",
        [entrypoint.portEnvironment]: String(port),
      };
      delete environment.VARVE_ENDPOINT;
      child = spawn(process.execPath, entrypoint.arguments, { cwd: import.meta.dirname, env: environment, stdio: ["ignore", "pipe", "pipe"] });
      child.stdout.on("data", (chunk) => logs.push(chunk.toString()));
      child.stderr.on("data", (chunk) => logs.push(chunk.toString()));
      await waitForProxy(port, child, logs);

      const responses = await Promise.all(Array.from({ length: 14 }, () => proxyRequest(port, {
        body: "{}",
        headers: {
          "content-type": "application/json",
          ...(entrypoint.name === "shipped proxy" ? {
            "connection": "close, x-request-hop",
            "x-request-hop": "remove me",
          } : {}),
        },
        method: "POST",
        pathname: "/api/v1/paths/query",
      })));
      assert.ok(responses.every((response) => response.status === 200 && response.body === "{}"));
      assert.ok(connectionCount <= 4, `expected at most four upstream connections, got ${connectionCount}`);

      if (entrypoint.name === "shipped proxy") {
        assert.ok(upstreamRequests.every((headers) => headers["x-request-hop"] === undefined));
        assert.ok(responses.every((response) => response.headers["x-upstream-hop"] === undefined));
        assert.ok(responses.every((response) => response.headers["keep-alive"] === undefined));
      }

      for (const socket of upstreamSockets) socket.destroy();
      await new Promise((resolve) => upstream.close(resolve));
      upstreamListening = false;

      const unavailable = await proxyRequest(port);
      const expected = { error: { code: "UNAVAILABLE", message: "Varve API is unavailable", details: {}, request_id: null } };
      assert.equal(unavailable.status, 502);
      assert.equal(unavailable.headers["content-type"], "application/json; charset=utf-8");
      assert.equal(unavailable.body, JSON.stringify(expected));
      assert.deepEqual(JSON.parse(unavailable.body), expected);
    } finally {
      for (const socket of upstreamSockets) socket.destroy();
      if (upstreamListening) await new Promise((resolve) => upstream.close(resolve));
      if (child) await stopChild(child);
      rmSync(directory, { recursive: true, force: true });
    }
  });
}

async function withShippedProxy(proxyArguments, run) {
  await withProxy(["server.mjs", ...proxyArguments], "VARVE_UI_PORT", run);
}

/** withProxy runs one proxy entrypoint in front of a recording Unix-socket upstream. */
async function withProxy(entrypointArguments, portEnvironment, run) {
  const directory = mkdtempSync(path.join(os.tmpdir(), "varve-proxy-shapes-"));
  const socketPath = path.join(directory, "varve.sock");
  const port = await availablePort();
  const forwarded = [];
  const credentials = [];
  let upstreamListening = false;
  let child;
  const logs = [];
  const upstream = http.createServer((request, response) => {
    const chunks = [];
    request.on("data", (chunk) => chunks.push(chunk));
    request.once("end", () => {
      forwarded.push({ method: request.method, url: request.url, body: Buffer.concat(chunks).toString("utf8") });
      credentials.push({
        authorization: request.headers.authorization,
        cookie: request.headers.cookie,
        proxyAuthorization: request.headers["proxy-authorization"],
        session: request.headers["x-varve-ui-session"],
      });
      response.setHeader("content-type", "application/json");
      response.setHeader("set-cookie", "upstream=1; Path=/");
      response.end("{}");
    });
  });

  try {
    await new Promise((resolve, reject) => {
      upstream.once("error", reject);
      upstream.listen(socketPath, () => {
        upstreamListening = true;
        upstream.off("error", reject);
        resolve();
      });
    });

    const environment = {
      ...process.env,
      CI: "1",
      VARVE_SOCKET: socketPath,
      VARVE_UI_HOST: "127.0.0.1",
      VARVE_UI_DEV_HOST: "127.0.0.1",
      [portEnvironment]: String(port),
    };
    delete environment.VARVE_ENDPOINT;
    child = spawn(process.execPath, entrypointArguments, { cwd: import.meta.dirname, env: environment, stdio: ["ignore", "pipe", "pipe"] });
    child.stdout.on("data", (chunk) => logs.push(chunk.toString()));
    child.stderr.on("data", (chunk) => logs.push(chunk.toString()));
    await waitForProxy(port, child, logs);

    await run({ port, forwarded, credentials, logs });
  } finally {
    if (upstreamListening) await new Promise((resolve) => upstream.close(resolve));
    if (child) await stopChild(child);
    rmSync(directory, { recursive: true, force: true });
  }
}

const proxiesWithoutAuth = [
  {
    name: "shipped proxy",
    arguments: ["server.mjs", "--no-auth"],
    portEnvironment: "VARVE_UI_PORT",
  },
  {
    name: "Vite development proxy",
    arguments: ["node_modules/vite/bin/vite.js"],
    portEnvironment: "VARVE_UI_DEV_PORT",
  },
];

for (const entrypoint of proxiesWithoutAuth) {
  test(`${entrypoint.name} forwards none of the browser's credentials, and returns no upstream Set-Cookie`, async () => {
    await withProxy(entrypoint.arguments, entrypoint.portEnvironment, async ({ port, forwarded, credentials }) => {
      const response = await proxyRequest(port, {
        headers: {
          authorization: "Bearer varve-bearer-secret",
          cookie: "browser=varve-cookie-secret",
          "proxy-authorization": "Basic varve-proxy-secret",
          "x-varve-ui-session": "varve-session-secret",
        },
        pathname: "/api/v1/storage",
      });
      assert.equal(response.status, 200);
      assert.deepEqual(forwarded.map(({ url }) => url), ["/api/v1/storage"]);
      assert.deepEqual(credentials, [{ authorization: undefined, cookie: undefined, proxyAuthorization: undefined, session: undefined }]);
      assert.equal(response.headers["set-cookie"], undefined);
    });
  });

  test(`${entrypoint.name} without auth refuses the old inventory and Bucket routes, whatever their shape`, async () => {
    const bucketID = "bk_00000000000000000000";
    const inventoryID = `inv_${"0".repeat(20)}`;
    const base = `/api/storage/id/${bucketID}`;

    await withProxy(entrypoint.arguments, entrypoint.portEnvironment, async ({ port, forwarded }) => {
      for (const [pathname, body] of [
        [`${base}/inventories?x=1`, "{}"],
        [`${base}/inventories`, '{"a":1}'],
        [`${base}/inventories/${inventoryID}/resume`, '{"a":1}'],
        [`${base}/inventories/${inventoryID}/cancel`, '{"reason":"x"}'],
        [`${base}/inventories/${inventoryID}/cancel`, ""],
        [`${base}/inventory`, "{}"],
        [`${base}/inventory`, '{"location":"/absolute/dataset"}'],
        [`${base}/inventory`, `{"inventory_id":"${"x".repeat(4096)}"}`],
        [`${base}/inventories/import`, '{"location":"/data/run","refresh_from":"live"}'],
        [`${base}/inventories/import`, '{"location":null}'],
        [`${base}/inventories/import`, `{"location":"${"x".repeat(4096)}"}`],
        [`${base}/inventories/import?x=1`, '{"location":"/data/run"}'],
        ["/api/buckets", '{"name":"logs","region":"us-east-1","aws_profile":"prod-admin"}'],
        ["/api/buckets", '{"name":"logs","region":"us-east-1","endpoint_url":"https://s3.example.com"}'],
        ["/api/buckets", '{"name":"logs","region":"us-east-1","EndPoint_URL":"https://s3.example.com"}'],
        ["/api/buckets", '{"name":"logs","region":"us-east-1","cloud_account_id":"ca_00000000000000000000"}'],
      ]) {
        const response = await proxyRequest(port, { method: "POST", pathname, body });
        assert.equal(response.status, 405, `${pathname} ${body.slice(0, 20)}`);
      }
      const query = await proxyRequest(port, { pathname: `${base}/inventories?limit=1&limit=2` });
      assert.equal(query.status, 405);
      const everyFilter = await proxyRequest(port, { pathname: "/api/inventories?coverage=full" });
      assert.equal(everyFilter.status, 405);
      assert.deepEqual(forwarded, []);

      const idBody = `{"inventory_id":"${inventoryID}"}`;
      const anonymous = '{"access":{"auth_mode":"anonymous"}}';
      for (const [method, pathname, body] of [
        ["POST", `${base}/inventories`, "{}"],
        ["POST", `${base}/inventories`, anonymous],
        ["POST", `${base}/inventories/${inventoryID}/resume`, "{}"],
        ["POST", `${base}/inventories/${inventoryID}/cancel`, "{}"],
        ["POST", `${base}/inventory`, idBody],
        ["POST", `${base}/inventories/import`, '{"location":"/data/run"}'],
        ["GET", `${base}/inventories?status=running&status=failed&limit=5`, undefined],
        ["GET", "/api/inventories?status=completed&limit=50", undefined],
        ["POST", "/api/buckets", '{"location":"gs://example"}'],
      ]) {
        const response = await proxyRequest(port, { method, pathname, body });
        assert.equal(response.status, 405, `${method} ${pathname}`);
      }
      assert.deepEqual(forwarded, []);
    });
  });
}

test("shipped proxy with a session forwards inventory create and resume", async () => {
  const bucketID = "bk_00000000000000000000";
  const inventoryID = `inv_${"0".repeat(20)}`;
  const base = `/api/v1/storage/${bucketID}`;

  await withShippedProxy([], async ({ port, forwarded, logs }) => {
    const bootstrap = /#bootstrap=([A-Za-z0-9_-]+)/.exec(logs.join(""))?.[1];
    assert.ok(bootstrap, "launch URL carries a bootstrap token");
    const exchange = await proxyRequest(port, {
      method: "POST",
      pathname: "/ui/session",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ bootstrap }),
    });
    const { token } = JSON.parse(exchange.body);
    const headers = { "x-varve-ui-session": token, "content-type": "application/json" };

    const anonymous = '{"anonymous":true}';
    for (const body of ['{"a":1}', '{"anonymous":"true"}']) {
      assert.equal((await proxyRequest(port, { method: "POST", pathname: `${base}/inventories`, headers, body })).status, 405, body);
    }
    for (const [pathname, body] of [
      [`${base}/inventories`, "{}"],
      [`${base}/inventories`, anonymous],
      [`/api/v1/inventories/${inventoryID}/resume`, ""],
    ]) {
      assert.equal((await proxyRequest(port, { method: "POST", pathname, headers, body })).status, 200, `${pathname} ${body}`);
    }
    assert.deepEqual(forwarded.map(({ url, body }) => [url, body]), [
      [`${base}/inventories`, "{}"],
      [`${base}/inventories`, anonymous],
      [`/api/v1/inventories/${inventoryID}/resume`, ""],
    ]);
  });
});

test("shipped proxy refuses more than one Origin field on every route before routing", async () => {
  await withShippedProxy([], async ({ port, forwarded, logs }) => {
    const bootstrap = /#bootstrap=([A-Za-z0-9_-]+)/.exec(logs.join(""))?.[1];
    const exchange = await proxyRequest(port, {
      method: "POST",
      pathname: "/ui/session",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ bootstrap }),
    });
    const { token } = JSON.parse(exchange.body);
    const allowed = `http://127.0.0.1:${port}`;
    const query = { method: "POST", pathname: "/api/v1/paths/query", body: "{}" };
    const headers = { "content-type": "application/json", "x-varve-ui-session": token };

    assert.equal((await proxyRequest(port, { ...query, headers: { ...headers, origin: allowed } })).status, 200);
    for (const request of [query, { pathname: "/ui/config" }, { pathname: "/" }, { pathname: "/api/v1/record" }]) {
      for (const origin of [[allowed, "https://attacker.test"], [allowed, allowed]]) {
        const response = await proxyRequest(port, { ...request, headers: { ...headers, origin } });
        assert.equal(response.status, 403, `${request.pathname} ${origin}`);
      }
    }
    assert.deepEqual(forwarded.map(({ url }) => url), ["/api/v1/paths/query"]);
  });
});

/**
 * fieldLimitQuery is a valid queryPaths request on the wire of `count` header fields: `early`
 * after the three it needs, then filler fields, then `late` last. Node 24 serves a request of at
 * most 1,000 fields and answers 431 to a longer one before any handler runs; it never serves one
 * with its field list cut short.
 */
function fieldLimitQuery(port, count, { early = [], late = [] } = {}) {
  const fixed = [`Host: 127.0.0.1:${port}`, "Content-Type: application/json", "Content-Length: 2", ...early];
  const fields = [...fixed, ...Array(count - fixed.length - late.length).fill("X: a"), ...late];
  return Buffer.from(`POST /api/v1/paths/query HTTP/1.1\r\n${fields.map((field) => `${field}\r\n`).join("")}\r\n{}`);
}

for (const entrypoint of proxiesWithoutAuth) {
  test(`${entrypoint.name} sees a second Content-Type as the last of 1,000 fields, and refuses more fields whole`, async () => {
    await withProxy(entrypoint.arguments, entrypoint.portEnvironment, async ({ port, forwarded }) => {
      const late = ["Content-Type: text/plain"];
      assert.equal(await wireStatus(port, fieldLimitQuery(port, 1000, { late })), 405);
      assert.equal(await wireStatus(port, fieldLimitQuery(port, 1001, { late })), 431);
      assert.equal(await wireStatus(port, fieldLimitQuery(port, 2004, { late })), 431);
      assert.equal(await wireStatus(port, fieldLimitQuery(port, 1001)), 431);
      assert.deepEqual(forwarded, []);

      assert.equal(await wireStatus(port, fieldLimitQuery(port, 1000)), 200);
      assert.deepEqual(forwarded.map(({ url, body }) => [url, body]), [["/api/v1/paths/query", "{}"]]);
    });
  });
}

test("shipped proxy sees a second Origin as the last of 1,000 fields, and refuses more fields whole", async () => {
  await withShippedProxy([], async ({ port, forwarded, logs }) => {
    const bootstrap = /#bootstrap=([A-Za-z0-9_-]+)/.exec(logs.join(""))?.[1];
    const exchange = await proxyRequest(port, {
      method: "POST",
      pathname: "/ui/session",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ bootstrap }),
    });
    const { token } = JSON.parse(exchange.body);
    const origin = `Origin: http://127.0.0.1:${port}`;
    const early = [`X-Varve-UI-Session: ${token}`, origin];

    assert.equal(await wireStatus(port, fieldLimitQuery(port, 1000, { early, late: [origin] })), 403);
    assert.equal(await wireStatus(port, fieldLimitQuery(port, 1001, { early, late: [origin] })), 431);
    assert.equal(await wireStatus(port, fieldLimitQuery(port, 2006, { early, late: [origin] })), 431);
    assert.deepEqual(forwarded, []);

    assert.equal(await wireStatus(port, fieldLimitQuery(port, 1000, { early })), 200);
    assert.deepEqual(forwarded.map(({ url }) => url), ["/api/v1/paths/query"]);
  });
});

for (const entrypoint of proxiesWithoutAuth) {
  test(`${entrypoint.name} without auth screens the raw target of every request it could forward`, async () => {
    await withProxy(entrypoint.arguments, entrypoint.portEnvironment, async ({ port, forwarded }) => {
      for (const pathname of ["/api/v1/../..", "/api/v1/%2e%2e/%2e%2e", "/api/v1/%2E%2E/..", "/api/../..", "/api/v1/storage/../../.."]) {
        const response = await proxyRequest(port, { pathname });
        assert.notEqual(response.status, 200, pathname);
      }
      assert.deepEqual(forwarded, []);

      const refused = await proxyRequest(port, { method: "POST", pathname: "/api/v1/record", body: "{}" });
      assert.equal(refused.status, 405);
      assert.deepEqual(JSON.parse(refused.body), { error: { code: "INVALID_REQUEST", message: "The UI does not permit this API operation", details: {}, request_id: null } });

      assert.equal((await proxyRequest(port, { pathname: "/api/v1/record" })).status, 200);
      assert.deepEqual(forwarded.map(({ url }) => url), ["/api/v1/record"]);
    });
  });
}

test("proxy transport failures use a JSON 502 envelope", () => {
  const response = {
    headersSent: false,
    writableEnded: false,
    status: null,
    headers: null,
    body: null,
    writeHead(status, headers) {
      this.status = status;
      this.headers = headers;
    },
    end(body) {
      this.body = body;
      this.writableEnded = true;
    },
  };

  sendProxyUnavailable(response);

  assert.equal(response.status, 502);
  assert.equal(response.headers["content-type"], "application/json; charset=utf-8");
  assert.deepEqual(JSON.parse(response.body), { error: { code: "UNAVAILABLE", message: "Varve API is unavailable", details: {}, request_id: null } });
});

test("HTML nonce injection and CSP use one validated nonce", () => {
  const nonce = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ";
  const document = `<meta name="csp-nonce" content="${cspNoncePlaceholder}">`;
  assert.equal(injectCSPNonce(document, nonce), `<meta name="csp-nonce" content="${nonce}">`);
  assert.match(contentSecurityPolicy(nonce), new RegExp(`style-src 'self' 'nonce-${nonce}'`));
  assert.match(contentSecurityPolicy(nonce), /script-src 'self';/);
  assert.doesNotMatch(contentSecurityPolicy(nonce), /unsafe-inline/);
  assert.throws(() => injectCSPNonce("<main></main>", nonce), /exactly one/);
  assert.throws(() => injectCSPNonce(`${cspNoncePlaceholder}${cspNoncePlaceholder}`, nonce), /exactly one/);
  assert.throws(() => contentSecurityPolicy("not-an-encoded-nonce"), /32-byte base64url/);
});

test("the document's own addresses start at the base path", () => {
  const document = '<meta name="varve-base-path" content="__VARVE_BASE_PATH__"><link rel="icon" href="./favicon.svg"><script type="module" src="./assets/index-abc.js"></script>';
  assert.equal(injectBasePath(document), '<meta name="varve-base-path" content=""><link rel="icon" href="/favicon.svg"><script type="module" src="/assets/index-abc.js"></script>');
  assert.throws(() => injectBasePath("<main></main>"), /exactly one/);
  assert.throws(() => injectBasePath(`${document}${document}`), /exactly one/);
  assert.equal(injectBasePath(document, "/demo"), '<meta name="varve-base-path" content="/demo"><link rel="icon" href="/demo/favicon.svg"><script type="module" src="/demo/assets/index-abc.js"></script>');
});

/** screenedRequest is a request with method, URL and body, as screenUnauthenticatedAPI reads one. */
function screenedRequest(method, url, body) {
  return Object.assign(Readable.from(body === undefined ? [] : [Buffer.from(body)]), { method, url });
}

test("proxy refuses every old route the browser once read or wrote", async () => {
  const filesystemID = "fs_00000000000000000000";
  const machineID = "mch_00000000000000000000";
  const bucketID = "bk_00000000000000000000";
  const canonicalGID = `bk_${"0".repeat(19)}g`;
  const uppercaseGID = `BK_${"0".repeat(19)}G`;
  const noncanonicalOneID = `fs_${"0".repeat(19)}1`;
  const noncanonicalVID = `bk_${"0".repeat(19)}v`;
  const bucketInventoryID = `inv_${"0".repeat(20)}`;
  const uppercaseInventoryID = `INV_${"0".repeat(19)}G`;
  for (const [method, url, body] of [
    ["GET", "/api/capabilities"],
    ["GET", "/api/filesystems"],
    ["GET", `/api/filesystems/id/${filesystemID}`],
    ["GET", "/api/buckets"],
    ["GET", `/api/buckets/id/${bucketID}`],
    ["POST", "/api/buckets", '{"name":"logs","region":"us-east-1"}'],
    ["POST", "/api/filesystems"],
    ["GET", `/api/storage/id/${bucketID}/inventories`],
    ["GET", `/api/storage/id/${uppercaseGID}/inventories?status=running&status=failed&limit=5&cursor=c`],
    ["GET", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}`],
    ["GET", `/api/storage/id/${bucketID}/inventories/${uppercaseInventoryID}`],
    ["POST", `/api/storage/id/${bucketID}/inventories`, "{}"],
    ["POST", `/api/storage/id/${bucketID}/inventories`, '{"access":{"auth_mode":"signed"}}'],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/resume`, "{}"],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/cancel`, "{}"],
    ["POST", `/api/storage/id/${bucketID}/inventory`, `{"inventory_id":"${bucketInventoryID}"}`],
    ["GET", `/api/storage/id/${filesystemID}/inventories?status=running&limit=5`],
    ["GET", `/api/storage/id/${filesystemID}/inventories/${bucketInventoryID}`],
    ["POST", `/api/storage/id/${filesystemID}/inventories`, "{}"],
    ["POST", `/api/storage/id/${filesystemID}/inventories/import`, '{"location":"/data/run"}'],
    ["POST", `/api/storage/id/${filesystemID}/inventories/${bucketInventoryID}/resume`, "{}"],
    ["POST", `/api/storage/id/${filesystemID}/inventories/${bucketInventoryID}/cancel`, "{}"],
    ["POST", `/api/storage/id/${filesystemID}/inventory`, `{"inventory_id":"${bucketInventoryID}"}`],
    ["GET", "/api/storage/tag-keys"],
    ["GET", "/api/machine"],
    ["PUT", "/api/machine"],
    ["GET", "/api/machine/mounts"],
    ["GET", "/api/machine/mounts?all=true"],
    ["GET", "/api/record"],
    ["GET", "/api/machines"],
    ["GET", "/api/machines?limit=500"],
    ["GET", "/api/cloud-accounts?limit=500"],
    ["GET", `/api/machines/id/${machineID}`],
    ["GET", `/api/machines/id/${machineID}/overview?rank=bytes`],
    ["GET", `/api/machines/id/${machineID}/overview/workspaces/team%20notes`],
    ["GET", `/api/storage/id/${machineID}/prefixes`],
    ["PATCH", `/api/storage/id/${machineID}/tags`],
    ["DELETE", `/api/storage/id/${machineID}/tags?key=owner`],
    ["PUT", `/api/storage/id/${machineID}/description`],
    ["DELETE", `/api/storage/id/${machineID}/description`],
    ["GET", `/api/storage/id/${filesystemID}/prefixes`],
    ["GET", `/api/storage/id/${filesystemID}/prefixes/team%20notes/`],
    ["GET", `/api/storage/id/${canonicalGID}/prefixes`],
    ["GET", `/api/storage/id/${uppercaseGID}/prefixes`],
    ["GET", `/api/storage/id/${filesystemID}/tags`],
    ["GET", `/api/storage/id/${bucketID}/tags/team%20notes/`],
    ["GET", `/api/storage/id/${filesystemID}/children`],
    ["GET", `/api/storage/id/${filesystemID}/children/team%20notes/`],
    ["GET", `/api/storage/id/${bucketID}/overview`],
    ["GET", `/api/storage/id/${bucketID}/overview/team%20notes/`],
    ["GET", `/api/storage/id/${bucketID}/children//a//literal%252F/`],
    ["PUT", `/api/storage/id/${filesystemID}/registration`],
    ["PUT", `/api/storage/id/${bucketID}/registration//a//literal%252F/`],
    ["GET", `/api/storage/id/${canonicalGID}/tags/file.txt`],
    ["POST", "/api/storage/query"],
    ["POST", `/api/storage/id/${filesystemID}/refresh`],
    ["POST", `/api/storage/id/${canonicalGID}/refresh`],
    ["POST", `/api/storage/id/${uppercaseGID}/refresh`],
    ["PUT", `/api/storage/id/${filesystemID}/description`],
    ["DELETE", `/api/storage/id/${filesystemID}/description`],
    ["PUT", `/api/storage/id/${filesystemID}/description/team%20notes/`],
    ["DELETE", `/api/storage/id/${filesystemID}/description/file.txt`],
    ["PUT", `/api/storage/id/${filesystemID}/description/a%5Cb`],
    ["PATCH", `/api/storage/id/${bucketID}/tags`],
    ["PATCH", `/api/storage/id/${canonicalGID}/tags`],
    ["PUT", `/api/storage/id/${uppercaseGID}/description`],
    ["PUT", `/api/storage/id/${bucketID}/description//a//literal%252F/`],
    ["DELETE", `/api/storage/id/${bucketID}/tags?key=owner`],
    ["PATCH", `/api/storage/id/${bucketID}/tags/team%20notes/`],
    ["PATCH", `/api/storage/id/${bucketID}/tags//a//literal%252F/`],
    ["DELETE", `/api/storage/id/${bucketID}/tags/file.txt?key=owner`],
    ["PATCH", `/api/storage/id/${filesystemID}/attributes`],
    ["DELETE", `/api/storage/id/${bucketID}/attributes//a//literal%252F/`],
  ]) {
    assert.ok((await screenUnauthenticatedAPI(screenedRequest(method, url, body))).refusal, `${method} ${url}`);
  }

  for (const [method, url] of [
    ["GET", `/api/filesystems/id/${bucketID}`],
    ["GET", `/api/buckets/id/${filesystemID}`],
    ["GET", `/api/buckets/id/${bucketID}/inventory`],
    ["DELETE", `/api/buckets/id/${bucketID}`],
    ["GET", "/api/buckets/archive"],
    ["GET", `/api/filesystems/id/${filesystemID}/locators`],
    ["POST", `/api/filesystems/id/${filesystemID}/locators`],
    ["GET", "/api/filesystems/work"],
    ["POST", "/api/machine"],
    ["DELETE", "/api/machine"],
    ["POST", "/api/machine/mounts"],
    ["PUT", "/api/record"],
    ["POST", "/api/record"],
    ["GET", "/api/record/x"],
    ["GET", "/api/machine/mounts/x"],
    ["POST", "/api/machines"],
    ["POST", "/api/cloud-accounts"],
    ["GET", `/api/machines/id/${filesystemID}`],
    ["GET", `/api/machines/id/${machineID}/x`],
    ["POST", `/api/machines/id/${machineID}/overview`],
    ["GET", `/api/machines/id/${filesystemID}/overview`],
    ["GET", `/api/machines/id/${machineID}/overview/`],
    ["GET", `/api/machines/id/${machineID}/overview/a//b`],
    ["GET", `/api/machines/id/${machineID}/overview/a%2Fb`],
    ["GET", `/api/machines/id/${machineID}/overview/a/../b`],
    ["GET", `/api/storage/id/${machineID}/prefixes/a`],
    ["PATCH", `/api/storage/id/${machineID}/tags/a`],
    ["GET", `/api/storage/id/${machineID}/tags`],
    ["PATCH", `/api/storage/id/${machineID}/attributes`],
    ["GET", `/api/storage/id/${machineID}/children`],
    ["PUT", `/api/storage/id/${machineID}/registration`],
    ["POST", `/api/storage/id/${machineID}/refresh`],
    ["GET", `/api/storage/id/${machineID}/inventories`],
    ["POST", "/api/storage/search"],
    ["PUT", `/api/storage/id/${filesystemID}/tags`],
    ["PATCH", `/api/storage/id/${filesystemID}/description`],
    ["PATCH", `/api/storage/id/fs_invalid/tags`],
    ["GET", `/api/storage/id/${noncanonicalOneID}/prefixes`],
    ["PATCH", `/api/storage/id/${noncanonicalOneID}/tags`],
    ["PUT", `/api/storage/id/${noncanonicalVID}/description`],
    ["PUT", `/api/storage/id/${filesystemID}/description/`],
    ["PUT", `/api/storage/id/${filesystemID}/description/a//b`],
    ["PUT", `/api/storage/id/${filesystemID}/description/a/../registration`],
    ["PUT", `/api/storage/id/${filesystemID}/description/%2e%2e/registration`],
    ["PUT", `/api/storage/id/${filesystemID}/description/a%2Fb`],
    ["PUT", `/api/storage/id/${filesystemID}/description/a%00b`],
    ["PUT", `/api/storage/id/${filesystemID}/description%2Fa`],
    ["GET", `/api/storage/id/${filesystemID}/tags/`],
    ["GET", `/api/storage/id/${filesystemID}/tags/a//b`],
    ["GET", `/api/storage/id/${filesystemID}/tags/a/../registration`],
    ["GET", `/api/storage/id/${filesystemID}/tags/a%2Fb`],
    ["GET", `/api/storage/id/${filesystemID}/description`],
    ["GET", `/api/storage/id/${bucketID}/prefixes/a/%2E/b`],
    ["PATCH", `/api/storage/id/${bucketID}/attributes/a/%2E%2E/b`],
    ["PUT", `/api/storage/id/${filesystemID}/registration/a//b`],
    ["PUT", `/api/storage/id/${filesystemID}/boundaries`],
    ["GET", `/api/storage/id/${filesystemID}/children/a//b`],
    ["GET", `/api/storage/id/${filesystemID}/children/a/../b`],
    ["GET", `/api/storage/id/${filesystemID}/children/a%2Fb`],
    ["GET", `/api/storage/id/${filesystemID}/children-extra`],
    ["PUT", `/api/storage/id/${bucketID}/registration/a%2Fb`],
    ["PUT", `/api/storage/id/${bucketID}/registration/a/%2E/b`],
    ["GET", `/api/storage/id/${bucketID}/children/%`],
    ["GET", `/api/storage/id/${bucketID}/children/a/%2E%2E/b`],
    ["GET", `/api/storage/id/${bucketID}/children/a/%2e%2e/b`],
    ["POST", `/api/storage/id/${filesystemID}/refresh/`],
    ["POST", `/api/storage/id/${filesystemID}/refresh/nested`],
    ["POST", `/api/storage/id/${filesystemID}/refresh%2Fnested`],
    ["POST", `/api/storage/id/${filesystemID}/refresh?path=nested%2F`],
    ["POST", `/api/storage/id/${filesystemID}/refresh#nested`],
    ["POST", `/api/storage/id/${noncanonicalOneID}/refresh`],
    ["PUT", "/api/filesystems"],
    ["PUT", "/api/buckets"],
    ["POST", `/api/storage/id/${filesystemID}/inventory`],
    ["POST", `/api/storage/id/${filesystemID}/inventory`, '{"location":"/data/run"}'],
    ["POST", `/api/storage/id/${filesystemID}/inventories`, '{"swath_options":["--max-keys=1"]}'],
    ["GET", `/api/storage/id/${filesystemID}/inventories?order=asc`],
    ["DELETE", `/api/storage/id/${filesystemID}/inventories/${bucketInventoryID}`],
    ["GET", `/api/storage/id/${noncanonicalOneID}/inventories`],
    ["GET", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID.slice(0, -1)}1`],
    ["GET", `/api/storage/id/${bucketID}/inventories/`],
    ["GET", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/`],
    ["GET", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/cancel`],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}`],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/delete`],
    ["DELETE", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}`],
    ["GET", `/api/storage/id/${bucketID}/inventory`],
    ["POST", `/api/storage/id/${bucketID}/inventory/${bucketInventoryID}`],
    ["GET", `/api/storage/id/${bucketID}/inventories?limit=1&limit=2`],
    ["GET", `/api/storage/id/${bucketID}/inventories?cursor=a&cursor=b`],
    ["GET", `/api/storage/id/${bucketID}/inventories?order=asc`],
    ["GET", `/api/storage/id/${bucketID}/inventories?limit=1;status=x`],
    ["GET", `/api/storage/id/${bucketID}/inventories?limit=%zz`],
    ["GET", `/api/storage/id/${bucketID}/inventories#x`],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/cancel?x=1`],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/cancel?`],
    ["POST", `/api/storage/id/${bucketID}/inventory?inventory_id=x`],
    ["POST", `/api/storage/id/${bucketID}/inventories`],
    ["POST", `/api/storage/id/${bucketID}/inventories/${bucketInventoryID}/resume`],
    ["PATCH", `http://ui.local/api/storage/id/${filesystemID}/tags`],
  ]) {
    assert.ok((await screenUnauthenticatedAPI(screenedRequest(method, url))).refusal, `${method} ${url}`);
  }
});

test("SPA fallback and static asset decisions use raw explicit namespaces", () => {
  for (const pathname of ["/", "/setup", "/settings", "/add-storage", "/inventories", "/inventories/work", "/inventories/bk_00000000000000000000", "/s/work", "/s/work/logs/build.txt", "/s/archive", "/s/archive//a/%2E"]) assert.equal(isSPARoute(pathname), true);
  for (const pathname of ["/storage", "/filesystems", "/buckets", "/s", "/fs/work", "/bk/archive", "/api/filesystems", "/ui/other", "/assets/missing.js", "/unrelated", "/setupx", "/setup/", "/settingsx", "/settings/", "/add-storagex", "/add-storage/", "/inventoriesx", "/inventories/", "/inventories/work/x", "/inventories/a", "/m/devbox"]) assert.equal(isSPARoute(pathname), false);

  const assets = mkdtempSync(path.join(os.tmpdir(), "varve-proxy-assets-"));
  try {
    writeFileSync(path.join(assets, "index.html"), "shell");
    writeFileSync(path.join(assets, "asset.js"), "asset");
    assert.deepEqual(assetDecision("GET", "/s/work//child", assets), { status: 200, filename: path.join(assets, "index.html"), shell: true });
    assert.deepEqual(assetDecision("HEAD", "/s/work/log.txt", assets), { status: 200, filename: path.join(assets, "index.html"), shell: true });
    assert.deepEqual(assetDecision("GET", "/s%2Fwork", assets), { status: 404 });
    assert.deepEqual(assetDecision("GET", "/asset.js", assets), { status: 200, filename: path.join(assets, "asset.js"), shell: false });
    assert.deepEqual(assetDecision("GET", "/index.html", assets), { status: 200, filename: path.join(assets, "index.html"), shell: true });
    assert.deepEqual(assetDecision("GET", "/assets/missing.js", assets), { status: 404 });
    for (const pathname of ["/../", "/%2e%2e/", "//etc/passwd"]) assert.deepEqual(assetDecision("GET", pathname, assets), { status: 404 });
    assert.deepEqual(assetDecision("POST", "/s/work", assets), { status: 405 });
  } finally {
    rmSync(assets, { recursive: true, force: true });
  }
});

test("non-loopback binds require an exact browser-visible authority", () => {
  assert.equal(selectedAuthority("127.0.0.1", "", 4173), "127.0.0.1:4173");
  assert.equal(selectedAuthority("0.0.0.0", "varve-ui.lan", 8080), "varve-ui.lan:8080");
  assert.equal(selectedAuthority("::", "[2001:db8::1]:8080", 8080), "[2001:db8::1]:8080");
  assert.throws(() => selectedAuthority("0.0.0.0", "", 8080), /required/);
  assert.throws(() => selectedAuthority("0.0.0.0", "https:\/\/varve-ui.lan", 8080), /scheme/);
  assert.throws(() => selectedAuthority("0.0.0.0", "varve-ui.lan/path", 8080), /must not include/);
  assert.throws(() => selectedAuthority("0.0.0.0", "user@varve-ui.lan", 8080), /must not include/);
  assert.throws(() => selectedAuthority("0.0.0.0", "varve-ui.lan:8081", 8080), /must match/);
});

test("development listener enforces its exact configured authority", () => {
  assert.equal(formatAuthority("127.0.0.1", 4173), "127.0.0.1:4173");
  assert.equal(formatAuthority("::1", 4173), "[::1]:4173");
  assert.equal(isAllowedRequest("127.0.0.1:4173", "", "127.0.0.1:4173"), true);
  assert.equal(isAllowedRequest("127.0.0.1:4173", "http://127.0.0.1:4173", "127.0.0.1:4173"), true);
  assert.equal(isAllowedRequest("localhost:4173", "", "127.0.0.1:4173"), false);
  assert.equal(isAllowedRequest("127.0.0.1:4173", "https://attacker.test", "127.0.0.1:4173"), false);
});

test("session exchange requires JSON with one string bootstrap", () => {
  assert.equal(isJSONContentType("application/json; charset=utf-8"), true);
  assert.equal(isJSONContentType("text/plain"), false);
  assert.equal(parseBootstrapBody('{"bootstrap":"token"}'), "token");
  assert.throws(() => parseBootstrapBody("null"));
  assert.throws(() => parseBootstrapBody('{"bootstrap":42}'));
  assert.throws(() => parseBootstrapBody('{"bootstrap":"token","extra":true}'));
});

test("development launcher recognizes only the explicit no-auth flag", () => {
  assert.equal(noAuthRequested([]), false);
  assert.equal(noAuthRequested(["--no-auth"]), true);
  assert.equal(noAuthRequested(["--other", "--no-auth"]), true);
});

/** wireStatus writes raw request bytes to a loopback port and resolves to the answer's status, or null. */
function wireStatus(port, wire) {
  return new Promise((resolve, reject) => {
    const socket = net.connect(port, "127.0.0.1", () => socket.write(wire));
    let answer = "";
    socket.on("data", (chunk) => {
      answer += chunk.toString("latin1");
      const line = /^HTTP\/1\.1 (\d{3}) /.exec(answer);
      if (line) {
        socket.destroy();
        resolve(Number(line[1]));
      }
    });
    socket.once("error", reject);
    socket.once("close", () => resolve(null));
  });
}

/**
 * wireScreener listens for raw requests on a loopback port and answers each with the screener's
 * refusal status, or 204 when it would forward the request. Node's own HTTP parser reads every
 * request first, as it does in front of server.mjs and the Vite proxy.
 */
async function wireScreener() {
  const server = http.createServer((request, response) => {
    screenUnauthenticatedAPI(request).then((screen) => {
      response.writeHead(screen.refusal?.status ?? 204).end();
    }, () => response.writeHead(500).end());
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();

  return { status: (wire) => wireStatus(port, wire), close: () => new Promise((resolve) => server.close(resolve)) };
}

test("a machine's overview accepts its parts, one query and one resolution, and no other filter", () => {
  const target = "/api/v1/machines/devbox/usage";
  const route = apiRoute("GET", target);
  assert.ok(route, "a machine's overview needs a GET route");
  const query = target + "?include=tags&include=hints&query=project%3Aatlas+owner%3Aana&resolution=day";
  assert.equal(isAllowedQuery(query, route.shape, route.v1), true);
  assert.equal(isAllowedQuery(target + "?include=tags%2Chints", route.shape, route.v1), false);
  // One empty include is the empty list; an empty part among others is none.
  assert.equal(isAllowedQuery(target + "?include=", route.shape, route.v1), true);
  assert.equal(isAllowedQuery(target + "?include", route.shape, route.v1), true);
  assert.equal(isAllowedQuery(target + "?include=tags&include=", route.shape, route.v1), false);
  assert.equal(isAllowedQuery(target + "?include&include", route.shape, route.v1), false);
  assert.equal(isAllowedQuery(query + "&resolution=week", route.shape, route.v1), false);
  assert.equal(isAllowedQuery(query + "&query=ext%3Abam", route.shape, route.v1), false);
  for (const unknown of ["tag=project%3Datlas", "size_band=empty", "modified_at_gte=2026-01-01T00%3A00%3A00Z"]) {
    assert.equal(isAllowedQuery(`${target}?${unknown}`, route.shape, route.v1), false, unknown);
  }
});

test("the proxy agrees with the bridge on every shared case", async () => {
  const cases = JSON.parse(readFileSync(new URL("./bridge-v1-cases.json", import.meta.url), "utf8"));
  // A case is "METHOD target", or an object that adds a Content-Type, further raw header lines
  // and a body to it. body_padding appends spaces to the body on the wire.
  // Each is sent as the Go test sends it, in UTF-8.
  const request = (item) => (typeof item === "string" ? { request: item } : item);
  const wire = (item) => {
    const { request: line, content_type: contentType, headers = [], body, body_padding: padding = 0 } = request(item);
    const fields = ["Host: 127.0.0.1", ...(contentType === undefined ? [] : [`Content-Type: ${contentType}`]), ...headers];
    if (body !== undefined) fields.push(`Content-Length: ${Buffer.byteLength(body) + padding}`);
    return Buffer.from(`${line} HTTP/1.1\r\n${fields.map((field) => `${field}\r\n`).join("")}\r\n${body ?? ""}${" ".repeat(padding)}`);
  };
  const screener = await wireScreener();
  const screened = async (item) => {
    const status = await screener.status(wire(item));
    if (status !== 204 && status !== 405 && status !== 400) assert.fail(`${JSON.stringify(item)}: status ${status}`);
    return status === 204;
  };

  const mismatches = [];
  const expect = async (item, admitted) => {
    if (await screened(item) !== admitted) mismatches.push(`${JSON.stringify(item)}: want it ${admitted ? "forwarded" : "refused"}`);
  };

  try {
    const reached = new Set();
    for (const item of cases.admitted) {
      await expect(item, true);
      const [method, url] = request(item).request.split(" ");
      reached.add(apiRoute(method, url)?.v1);
    }
    for (const item of cases.refused) {
      if (item.require_route) {
        const [method, url] = item.request.split(" ");
        if (!apiRoute(method, url)?.v1) mismatches.push(`${JSON.stringify(item)}: want a matching route before testing refusal`);
      }
      await expect(item, false);
    }
    for (const item of cases.old_routes.admitted) await expect(item, true);
    for (const item of cases.old_routes.refused) await expect(item, false);
    for (const route of v1Routes) if (!reached.has(route)) mismatches.push(`${route.method} ${route.pattern}: no admitted case reaches it`);
  } finally {
    await screener.close();
  }
  assert.deepEqual(mismatches, []);
});

test("Node refuses a query framed both chunked and with a length before the screener runs", async () => {
  const screener = await wireScreener();
  try {
    const wire = "POST /api/v1/paths/query HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\nContent-Length: 2\r\n\r\n2\r\n{}\r\n0\r\n\r\n";
    assert.equal(await screener.status(Buffer.from(wire)), 400);
  } finally {
    await screener.close();
  }
});

test("the proxy holds the queryPaths body to the bridge's limit and forwards it whole", async () => {
  const rawHeaders = ["Content-Type", "application/json"];
  const largest = `{"cursor":"${"c".repeat(maxShapedBody - '{"cursor":""}'.length)}"}`;
  const query = (body) => screenUnauthenticatedAPI(Object.assign(screenedRequest("POST", "/api/v1/paths/query", body), { rawHeaders }));

  assert.deepEqual(await query(largest), { body: Buffer.from(largest) });
  assert.ok((await query(`${largest} `)).refusal);
});

test("the proxy forwards a path edit of exactly the API's body budget and refuses one byte more", async () => {
  const apiBodyBudget = 1048576;
  const rawHeaders = ["Content-Type", "application/merge-patch+json"];
  const largest = `{"tags":{"notes":"${"n".repeat(apiBodyBudget - '{"tags":{"notes":""}}'.length)}"}}`;
  const edit = (body) => screenUnauthenticatedAPI(Object.assign(screenedRequest("PATCH", "/api/v1/storage/fs_00000000000000000000/path?path=logs", body), { rawHeaders }));

  const admitted = await edit(largest);
  assert.equal(admitted.refusal, undefined);
  assert.equal(admitted.body.equals(Buffer.from(largest)), true);
  assert.ok((await edit(`${largest} `)).refusal);
});

test("the proxy refuses a body over the budget as soon as it reads one byte too many", async () => {
  const rawHeaders = ["Content-Type", "application/merge-patch+json"];
  // The body never ends, and any read after the first chunk fails the screen: a screener that
  // waits for EOF, or reads on, cannot answer. A high-water mark of zero keeps the stream from
  // reading ahead on its own.
  let reads = 0;
  const request = new Readable({
    highWaterMark: 0,
    read() {
      reads += 1;
      if (reads === 1) this.push(Buffer.alloc(maxShapedBody + 1, "n"));
      else this.destroy(new Error("the screener read past the byte over its budget"));
    },
  });
  Object.assign(request, { method: "PATCH", url: "/api/v1/storage/fs_00000000000000000000/path?path=logs", rawHeaders });

  assert.deepEqual(await screenUnauthenticatedAPI(request), {
    refusal: {
      status: 405,
      body: { error: { code: "INVALID_REQUEST", message: "The UI does not permit this API operation", details: {}, request_id: null } },
    },
  });
  assert.equal(reads, 1);
});

test("the proxy forwards the v1 inventory writes with the body it read", async () => {
  const rawHeaders = ["Content-Type", "application/json"];
  const screen = (url, body) => screenUnauthenticatedAPI(Object.assign(screenedRequest("POST", url, body), { rawHeaders }));
  const create = '{"anonymous":true}';
  const imported = '{"location":"/data/listings/run"}';

  assert.deepEqual(await screen("/api/v1/storage/archive/inventories", create), { body: Buffer.from(create) });
  assert.deepEqual(await screen("/api/v1/storage/archive/inventories/import", imported), { body: Buffer.from(imported) });
  assert.deepEqual(await screen("/api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0/cancel"), { body: Buffer.alloc(0) });
  assert.ok((await screen("/api/v1/inventories/inv_d6jd41gfctc5g3p2m7j0/resume", "{}")).refusal);
});

test("session tokens compare whole, past any byte count", () => {
  const token = "a".repeat(64);
  assert.equal(equalToken(`${token}x`, `${token}x`), true);
  assert.equal(equalToken(`${token}x`, `${token}y`), false);
  assert.equal(equalToken(token, `${token}x`), false);
  assert.equal(equalToken(undefined, token), false);
});

test("session tokens of unequal length still compare in constant time", (context) => {
  const compare = context.mock.method(crypto, "timingSafeEqual");
  syncBuiltinESMExports();
  try {
    assert.equal(equalToken("a", "a".repeat(100)), false);
    assert.equal(compare.mock.callCount(), 1);
    assert.deepEqual(compare.mock.calls[0].arguments.map((digest) => digest.length), [32, 32]);
  } finally {
    compare.mock.restore();
    syncBuiltinESMExports();
  }
});

/** withEndpointProxy runs the shipped proxy without auth in front of a loopback TCP upstream named by VARVE_ENDPOINT with userinfo. */
async function withEndpointProxy(run) {
  const port = await availablePort();
  const forwarded = [];
  const credentials = [];
  let child;
  const logs = [];
  const upstream = http.createServer((request, response) => {
    forwarded.push(request.url);
    credentials.push({
      authorization: request.headers.authorization,
      cookie: request.headers.cookie,
      proxyAuthorization: request.headers["proxy-authorization"],
      session: request.headers["x-varve-ui-session"],
    });
    response.setHeader("content-type", "application/json");
    response.setHeader("set-cookie", "upstream=1; Path=/");
    response.end("{}");
  });

  try {
    await new Promise((resolve, reject) => {
      upstream.once("error", reject);
      upstream.listen(0, "127.0.0.1", resolve);
    });

    const environment = {
      ...process.env,
      VARVE_ENDPOINT: `http://varve-user:varve-secret@127.0.0.1:${upstream.address().port}/?varve-query=varve-query-secret#varve-fragment-secret`,
      VARVE_UI_HOST: "127.0.0.1",
      VARVE_UI_PORT: String(port),
    };
    child = spawn(process.execPath, ["server.mjs", "--no-auth"], { cwd: import.meta.dirname, env: environment, stdio: ["ignore", "pipe", "pipe"] });
    child.stdout.on("data", (chunk) => logs.push(chunk.toString()));
    child.stderr.on("data", (chunk) => logs.push(chunk.toString()));
    await waitForProxy(port, child, logs);

    await run({ port, forwarded, credentials, logs, upstreamPort: upstream.address().port });
  } finally {
    if (upstream.listening) await new Promise((resolve) => upstream.close(resolve));
    if (child) await stopChild(child);
  }
}

test("shipped proxy logs its endpoint without userinfo, query or fragment", async () => {
  await withEndpointProxy(async ({ logs, upstreamPort }) => {
    const output = logs.join("");
    assert.match(output, new RegExp(`Proxying to http://127\\.0\\.0\\.1:${upstreamPort}/api\\n`));
    assert.doesNotMatch(output, /varve-user|varve-secret|varve-query|varve-fragment/);
  });
});

test("shipped proxy forwards none of the browser's credentials to an endpoint, and returns no upstream Set-Cookie", async () => {
  await withEndpointProxy(async ({ port, forwarded, credentials }) => {
    const response = await proxyRequest(port, {
      headers: {
        authorization: "Bearer varve-bearer-secret",
        cookie: "browser=varve-cookie-secret",
        "proxy-authorization": "Basic varve-proxy-secret",
        "x-varve-ui-session": "varve-session-secret",
      },
      pathname: "/api/v1/storage",
    });
    assert.equal(response.status, 200);
    assert.deepEqual(forwarded, ["/api/v1/storage"]);
    assert.deepEqual(credentials, [{ authorization: undefined, cookie: undefined, proxyAuthorization: undefined, session: undefined }]);
    assert.equal(response.headers["set-cookie"], undefined);
  });
});

test("shipped proxy refuses a malformed endpoint without printing its userinfo", { timeout: 10_000 }, async () => {
  const environment = {
    ...process.env,
    VARVE_ENDPOINT: "http://varve-user:varve-secret@127.0.0.1:99999/?varve-query=varve-query-secret#varve-fragment-secret",
    VARVE_UI_HOST: "127.0.0.1",
    VARVE_UI_PORT: String(await availablePort()),
  };
  const child = spawn(process.execPath, ["server.mjs", "--no-auth"], { cwd: import.meta.dirname, env: environment, stdio: ["ignore", "pipe", "pipe"] });
  const stdout = [];
  const stderr = [];
  child.stdout.on("data", (chunk) => stdout.push(chunk.toString()));
  child.stderr.on("data", (chunk) => stderr.push(chunk.toString()));

  try {
    const [code, signal] = await once(child, "close");
    assert.equal(code, 1);
    assert.equal(signal, null);
    assert.equal(stdout.join(""), "");
    assert.equal(stderr.join(""), "VARVE_ENDPOINT is not a valid URL\n");
  } finally {
    if (child.exitCode === null && child.signalCode === null) await stopChild(child);
  }
});
