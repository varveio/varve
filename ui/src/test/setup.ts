import { afterEach, beforeEach } from "vitest";
// @ts-expect-error The bridge's policy is plain JavaScript with no declarations.
import { apiRoute, isAdmittedBody, isAllowedQuery } from "../../proxy-policy.mjs";
import { MAX_GET_ADDRESS, pathQueryParameters, setGetAddressLimitForTest, type PathQuery } from "../api/v1/query";
import { observeRequestsForTest, route, withQuery } from "../api/v1/request";

// Pages' tests read the queries of paths as bodies: queryPaths posts each one. Its own tests ask
// with GET (src/api/v1/query.test.ts).
beforeEach(() => setGetAddressLimitForTest(0));

// Every request a test makes must be one the browser's bridge admits (ui/proxy-policy.mjs, which
// internal/ui/handler.go matches): a page that sends a parameter or a body the bridge refuses
// fails there in `varve ui`, whatever the API itself accepts. A query of paths posted only because
// the tests lower the GET limit is checked as the GET the browser would send. The fixtures' IDs
// need not be well formed, so each is checked as a well-formed ID of its kind.
let refused: string[] = [];
const fixtureID = /\/(fs|bk|mch|inv)_[0-9a-z_]+(?=\/|\?|$)/gi;
beforeEach(() => {
  refused = [];
  observeRequestsForTest((method, fixtureURL, body) => {
    const url = fixtureURL.replace(fixtureID, (_, kind: string) => `/${kind}_${"0".repeat(20)}`);
    const admitted = apiRoute(method, url);
    if (admitted === null) {
      refused.push(`${method} ${url}: no route of the bridge`);
      return;
    }
    if (!isAllowedQuery(url, admitted.shape, admitted.v1)) refused.push(`${method} ${url}: a query the bridge refuses`);
    if (admitted.shape !== "v1Query" && !isAdmittedBody(body ?? "", admitted.shape)) refused.push(`${method} ${url} ${body}: a body the bridge refuses`);
    if (method === "POST" && url === "/api/v1/paths/query" && body !== undefined) {
      const parameters = pathQueryParameters(JSON.parse(body) as PathQuery);
      const address = parameters && withQuery(route`/paths`, parameters);
      if (address && address.length <= MAX_GET_ADDRESS && !isAllowedQuery(address, "v1Query", apiRoute("GET", address)?.v1)) {
        refused.push(`GET ${address}: a query of paths the bridge refuses`);
      }
    }
  });
});
afterEach(() => {
  observeRequestsForTest(undefined);
  if (refused.length > 0) throw new Error(`the browser's bridge refuses:\n${refused.join("\n")}`);
});

// jsdom has no layout/media engine. Individual responsive tests can override this adapter.
if (!window.matchMedia) {
  window.matchMedia = (media: string): MediaQueryList => ({
    matches: false,
    media,
    onchange: null,
    addListener() {},
    removeListener() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() { return false; },
  });
}

// Base UI hover follows PointerEvent.pointerType; jsdom does not implement it.
if (!window.PointerEvent) {
  class TestPointerEvent extends MouseEvent {
    readonly pointerType: string;
    readonly pointerId: number;
    readonly isPrimary: boolean;
    constructor(type: string, options: PointerEventInit = {}) {
      super(type, options);
      this.pointerType = options.pointerType ?? "";
      this.pointerId = options.pointerId ?? 0;
      this.isPrimary = options.isPrimary ?? false;
    }
  }
  Object.defineProperty(window, "PointerEvent", { configurable: true, value: TestPointerEvent });
}
