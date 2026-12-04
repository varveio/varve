import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ScanProgress } from "./ScanProgress";

afterEach(cleanup);

const bar = (running: boolean, done?: number) => {
  const { container } = render(<ScanProgress done={done} entries={0} label="Listing" running={running} size={null} startedAt={Date.now()} />);
  return container.querySelector(".scan-progress-bar") as HTMLElement;
};

describe("ScanProgress", () => {
  it("moves its band only while the work runs, over the part not yet filled", () => {
    const running = bar(true, 0.25);
    expect(running.className).toBe("scan-progress-bar scan-progress-running");
    expect(running.style.getPropertyValue("--scan-filled")).toBe("25%");
    cleanup();

    expect(bar(false, 1).className).toBe("scan-progress-bar");
    cleanup();

    // A single listing has no known whole, so no fill; its band crosses the whole track.
    const single = bar(true);
    expect(single.children).toHaveLength(0);
    expect(single.style.getPropertyValue("--scan-filled")).toBe("0%");
  });

  it("moves the band by its keyframes over the part not yet filled, and stills it under reduced motion as a tint", async () => {
    // jsdom lays nothing out and runs no animation, so the mechanism is asserted in the stylesheet.
    const { readFileSync } = await vi.importActual<{ readFileSync(path: URL, encoding: "utf8"): string }>("node:fs");
    const { URL: NodeURL } = await vi.importActual<{ URL: typeof URL }>("node:url");
    const css = readFileSync(new NodeURL("../design.css", import.meta.url), "utf8");
    const opens = css.indexOf("\n.scan-progress-running::after {\n");
    const band = css.slice(opens, css.indexOf("\n}\n", opens));

    expect(opens).toBeGreaterThan(-1);
    expect(band).toContain("\n  left: var(--scan-filled, 0%);");
    expect(band).toContain("\n  animation: scan-band 1.6s ease-in-out infinite;");
    // The animation the band names exists and moves it across the track.
    expect(css).toMatch(/\n@keyframes scan-band \{ from \{ background-position: -\d+% 0; \} to \{ background-position: \d+% 0; \} \}\n/);
    expect(css).toContain("@media (prefers-reduced-motion: reduce) { .scan-progress-running::after { animation: none; background: var(--accent-tint); } }");
  });
});
