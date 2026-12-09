import { basePath } from "../basePath";

/** shellWord is a word as a POSIX shell reads it back: itself where it is plain, else in single quotes. */
export function shellWord(word: string) {
  return /^[A-Za-z0-9_@%+=:,./-]+$/.test(word) ? word : `'${word.replaceAll("'", `'\\''`)}'`;
}

/** serverEndpoint is the address a client gives `--endpoint` to reach the server of this page: its origin and base path. */
export function serverEndpoint(location: Pick<Location, "origin"> = window.location) {
  return `${location.origin}${basePath}`;
}

/** isLoopback says a host name is this machine's own: `localhost`, `127.0.0.0/8` or `::1`. */
function isLoopback(hostname: string) {
  return hostname === "localhost" || hostname.endsWith(".localhost") || /^127(\.\d{1,3}){3}$/.test(hostname) || hostname === "[::1]" || hostname === "::1";
}

/**
 * varveCommand is a `varve` command line as every page shows and copies it, each word quoted for a
 * shell. Where the page is served from another machine, the reader's own `varve` has another
 * record, so the command names this server with `--endpoint`; on this machine it is the short form.
 */
export function varveCommand(words: string[], location: Pick<Location, "hostname" | "origin"> = window.location) {
  const endpoint = isLoopback(location.hostname) ? [] : ["--endpoint", serverEndpoint(location)];
  return ["varve", ...words, ...endpoint].map(shellWord).join(" ");
}
