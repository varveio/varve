import { randomBytes } from "node:crypto";
import type { IncomingMessage } from "node:http";
import { Readable } from "node:stream";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { createSocketProxyAgent, injectBasePath, isLoopbackHost, screenUnauthenticatedAPI, sendProxyUnavailable } from "./proxy-policy.mjs";

/**
 * The dev server compiles from source in memory and never writes
 * `internal/ui/dist`; only `npm run build` produces the embedded bundle.
 *
 * It binds loopback unless `VARVE_UI_DEV_HOST` says otherwise, and it
 * deliberately does not inherit `VARVE_UI_HOST`: that variable configures the
 * `server.mjs` proxy, which enforces session auth and Host/Origin policy, and
 * silently adopting it here would publish an unauthenticated API to every
 * interface.
 */
const devHost = process.env.VARVE_UI_DEV_HOST ?? "127.0.0.1";
const socketPath = process.env.VARVE_SOCKET;
const socketAgent = socketPath ? createSocketProxyAgent() : undefined;

/**
 * screenedBodies holds the body the API screen read from a request, which
 * the proxy uses in place of the spent request stream.
 */
const screenedBodies = new WeakMap<IncomingMessage, Buffer>();

/**
 * varveDev supplies what `server.mjs` and the Go handler provide and Vite does
 * not: the substituted CSP nonce, without which the UI refuses to start, the
 * base path (none: it serves at the root), the `/ui/config` document, and the shipped API policy of a UI without a session,
 * route, query and body shapes included. It performs no session exchange, so
 * it reports no auth; use `npm run serve` to exercise the session, CSP
 * header, and Host/Origin behavior that actually ships.
 */
function varveDev(): Plugin {
  const nonce = randomBytes(32).toString("base64url");

  return {
    name: "varve-dev",
    apply: "serve",
    transformIndexHtml: (html) => injectBasePath(html.replace("__VARVE_CSP_NONCE__", nonce)),
    configureServer(server) {
      server.httpServer?.once("close", () => socketAgent?.destroy());

      if (!isLoopbackHost(devHost)) {
        server.config.logger.warn(
          `\nWARNING: the dev server is bound to ${devHost}, without authentication, so anyone who can reach it can, when the API proxy is configured, read and edit the record, add a disk and write a marker file at its top, write inventory listings into a folder under the record's home, and list storage using the server's credentials. Use a trusted private network only.\n`,
        );
      }

      // Registered from the hook body so it runs ahead of the proxy middleware.
      // The /api proxy matches the raw target's prefix, so screen a request
      // when either that prefix or its normalized path is under /api.
      server.middlewares.use((request, response, next) => {
        const target = request.url ?? "/";
        const pathname = new URL(target, "http://ui.local").pathname;
        if (!target.startsWith("/api") && pathname !== "/api" && !pathname.startsWith("/api/")) return next();

        screenUnauthenticatedAPI(request).then((screen) => {
          if (screen.refusal) {
            response.statusCode = screen.refusal.status;
            response.setHeader("content-type", "application/json");
            response.end(JSON.stringify(screen.refusal.body));
            return;
          }
          if (screen.body !== null) screenedBodies.set(request, screen.body);
          next();
        }, next);
      });

      server.middlewares.use("/ui/config", (request, response, next) => {
        if (request.method !== "GET") return next();

        response.setHeader("content-type", "application/json");
        response.end(JSON.stringify({ auth_required: false, clients_read: true }));
      });
    },
  };
}

export default defineConfig({
  // The bundle names its own files relatively, so one build serves under any
  // base path. The server that sends index.html rewrites the document's
  // addresses to start at its base path (injectBasePath here and in
  // internal/ui/handler.go), since a page's address can be at any depth.
  base: "./",
  plugins: [react(), tailwindcss(), varveDev()],
  server: {
    host: devHost,
    port: Number(process.env.VARVE_UI_DEV_PORT ?? 5174),
    proxy: socketPath
      ? {
          "/api": {
            target: { socketPath, host: "localhost", protocol: "http:" },
            agent: socketAgent,
            configure(proxy) {
              // The API screen spent the stream of a body-shaped request, so
              // forward the body it read through http-proxy's buffer option.
              // A session, cookie, bearer or proxy credential the browser
              // holds for the UI host is not the API host's to read.
              const web = proxy.web.bind(proxy);
              proxy.web = (request, response, options, ...rest) => {
                delete request.headers["x-varve-ui-session"];
                delete request.headers.cookie;
                delete request.headers.authorization;
                delete request.headers["proxy-authorization"];
                const body = screenedBodies.get(request);
                return web(request, response, body ? { ...options, buffer: Readable.from([body]) } : options, ...rest);
              };
              // The UI origin keeps no cookie state; this listener runs before
              // http-proxy copies the upstream headers to the browser.
              proxy.on("proxyRes", (upstreamResponse) => {
                delete upstreamResponse.headers["set-cookie"];
              });
              // This listener runs before Vite's default empty-body 500 handler.
              proxy.on("error", (_error, _request, proxyResponse) => {
                if ("writeHead" in proxyResponse) sendProxyUnavailable(proxyResponse);
              });
            },
          },
        }
      : undefined,
  },
  build: {
    outDir: "../internal/ui/dist",
    emptyOutDir: true,
    sourcemap: false,
    // scripts/release/notices.sh reads this report for the bundled npm packages.
    license: { fileName: "npm-licenses.json" },
  },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
