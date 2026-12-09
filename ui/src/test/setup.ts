import { beforeEach } from "vitest";
import { setGetAddressLimitForTest } from "../api/v1/query";

// Pages' tests read the queries of paths as bodies: queryPaths posts each one. Its own tests ask
// with GET (src/api/v1/query.test.ts).
beforeEach(() => setGetAddressLimitForTest(0));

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
