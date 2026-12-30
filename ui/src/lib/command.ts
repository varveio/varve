import { basePath } from "../basePath";
import { isPlain } from "./printable";

/**
 * shellWord is a word as a POSIX shell reads it back: itself where it is plain, else in single
 * quotes. One with a character that printable replaces is a `$'…'` word, as the command line's
 * own Type as, so the command shown hides nothing and still names the path.
 */
export function shellWord(word: string) {
  if (!isPlain(word)) return dollarWord(word);

  return /^[A-Za-z0-9_@%+=:,./-]+$/.test(word) ? word : `'${word.replaceAll("'", `'\\''`)}'`;
}

/**
 * dollarWord writes a path as one $'…' word of a POSIX shell, as the command line does: a backslash,
 * a single quote, a line feed, a tab and a carriage return by their short escapes, every other
 * hostile character as the octal escapes of its UTF-8 bytes, and every other character as it is.
 */
export function dollarWord(path: string) {
  const short: Record<string, string> = { "\\": "\\\\", "'": "\\'", "\n": "\\n", "\t": "\\t", "\r": "\\r" };
  let word = "";
  for (const character of path) {
    if (short[character]) word += short[character];
    else if (!isPlain(character)) {
      for (const byte of new TextEncoder().encode(character)) word += `\\${byte.toString(8).padStart(3, "0")}`;
    } else word += character;
  }

  return `$'${word}'`;
}

/** serverEndpoint is the address a client gives `--endpoint` to reach the server of this page: its origin and base path. */
export function serverEndpoint(location: Pick<Location, "origin"> = window.location) {
  return `${location.origin}${basePath}`;
}

/** isLoopback says a host name is this machine's own: `localhost`, `127.0.0.0/8` or `::1`. */
function isLoopback(hostname: string) {
  return hostname === "localhost" || hostname.endsWith(".localhost") || /^127(\.\d{1,3}){3}$/.test(hostname) || hostname === "[::1]" || hostname === "::1";
}

/** Command is a `varve` command line in its two forms: `shown`, as the page writes it, and `full`, as it is copied. They differ only where `remote`. */
export type Command = { shown: string; full: string; remote: boolean };

/**
 * varveCommand is a `varve` command line as every page shows and copies it, each word quoted for a
 * shell. The page shows the short form. Where the page is served from another machine, the
 * reader's own `varve` has another record, so the copied form names this server with
 * `--endpoint`; on this machine the two are one.
 */
export function varveCommand(words: string[], location: Pick<Location, "hostname" | "origin"> = window.location): Command {
  const shown = ["varve", ...words].map(shellWord).join(" ");
  const remote = !isLoopback(location.hostname);
  return { shown, full: remote ? `${shown} --endpoint ${shellWord(serverEndpoint(location))}` : shown, remote };
}
