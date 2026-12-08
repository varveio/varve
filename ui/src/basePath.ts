/**
 * readBasePath reads the path the server serves the UI under from the document: empty at the root,
 * or `/PREFIX` without a trailing slash, as `varve ui --base-path` holds it. The server writes it
 * into the `varve-base-path` meta element of the page (internal/ui/handler.go). A page without the
 * element is served at the root; any other value is refused, the build's own placeholder and a `.`
 * or `..` segment included, as the server refuses them (cleanBasePath in internal/ui/options.go).
 */
export function readBasePath(document: Document): string {
  const value = document.querySelector<HTMLMetaElement>('meta[name="varve-base-path"]')?.content ?? "";
  if (!/^(?:\/(?!\.{1,2}(?:\/|$))[A-Za-z0-9._~-]+)*$/.test(value)) throw new Error("Varve UI requires a valid base path");

  return value;
}

/** basePath is the path this page's server serves the UI under: empty, or `/PREFIX`. */
export const basePath = readBasePath(document);

/** withBase is the address the server answers for one of its own paths, such as `/ui/config`. */
export function withBase(path: string): string {
  return `${basePath}${path}`;
}

/** absoluteAddress is the whole address, origin included, of one of the app's own paths, as a link to copy holds it. */
export function absoluteAddress(path: string): string {
  return new URL(withBase(path), window.location.origin).href;
}

/**
 * appPathname is the address bar's path as the app's routes name it, below the base path and still
 * encoded as the browser holds it, which the router's own pathname is not.
 */
export function appPathname(): string {
  const pathname = window.location.pathname;
  if (basePath === "" || !pathname.startsWith(`${basePath}/`)) return pathname;

  return pathname.slice(basePath.length);
}
