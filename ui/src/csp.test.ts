import { CSPProvider } from "@base-ui/react/csp-provider";
import { ScrollArea } from "@base-ui/react/scroll-area";
import { cleanup, render } from "@testing-library/react";
import { createElement } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { readCSPNonce } from "./csp";

const nonce = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ";

afterEach(() => {
  cleanup();
  document.querySelectorAll('meta[name="csp-nonce"], style[data-href="base-ui-disable-scrollbar"]').forEach((element) => element.remove());
});

describe("CSP nonce bootstrap", () => {
  it("applies the document nonce to styles injected by Base UI", () => {
    const meta = document.createElement("meta");
    meta.name = "csp-nonce";
    meta.content = nonce;
    document.head.appendChild(meta);

    expect(readCSPNonce(document)).toBe(nonce);
    // ScrollArea renders Base UI's shared scrollbar style through CSPProvider.
    render(createElement(CSPProvider, { nonce: readCSPNonce(document) }, createElement(ScrollArea.Root)));

    const styles = [...document.querySelectorAll<HTMLStyleElement>('style[data-href="base-ui-disable-scrollbar"]')];
    expect(styles.length).toBeGreaterThan(0);
    expect(styles.every((style) => style.nonce === nonce)).toBe(true);
    expect(styles.map((style) => style.textContent).join("\n")).toContain("scrollbar-width:none");
  });

  it("rejects missing and unpopulated nonces", () => {
    const bootstrapDocument = document.implementation.createHTMLDocument();
    expect(() => readCSPNonce(bootstrapDocument)).toThrow(/valid CSP nonce/);

    bootstrapDocument.head.innerHTML = '<meta name="csp-nonce" content="__VARVE_CSP_NONCE__">';
    expect(() => readCSPNonce(bootstrapDocument)).toThrow(/valid CSP nonce/);
  });
});
