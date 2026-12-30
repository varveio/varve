import { basePath } from "../basePath";
import { isPlain } from "./printable";

/** ShellSystem is the kind of shell a command is quoted for: Windows's, or a POSIX one. */
export type ShellSystem = "windows" | "posix";

/**
 * clientSystem is the system the browser says it runs on, whose shell will read a command copied
 * from the page; undefined when the browser does not say.
 */
export function clientSystem(): ShellSystem | undefined {
  const agentData = (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData;
  const said = agentData?.platform || navigator.platform || navigator.userAgent;
  if (!said) return undefined;

  return /\bWin(dows|32|64)\b/.test(said) ? "windows" : "posix";
}

// A character no shell can be given.
const untypable = /[\0\p{Cs}]/u;

// A character PowerShell reads inside double quotes, as an expansion, an escape or their end.
const powerShellActive = /[$`"\u201c\u201d\u201e]/;

/**
 * shellWord writes a word as the command line writes a word of a step: as it is when it holds only
 * letters, digits and _ @ % + = : , . / -, and otherwise in single quotes, or in double quotes for
 * Windows, where a backslash is one of those characters. A word with a character that printable
 * replaces is one $'…' word for a POSIX shell, so the command shown hides nothing, and no word for
 * Windows, whose shells cannot carry it; nor is a word with U+0000 or half a surrogate pair, or,
 * for Windows, one that PowerShell would not read literally inside double quotes ($HOME, a
 * backquote, a double quote).
 */
export function shellWord(word: string, system: ShellSystem) {
  const windows = system === "windows";
  if (untypable.test(word) || (windows && (!isPlain(word) || powerShellActive.test(word)))) return undefined;
  if (!isPlain(word)) return dollarWord(word);
  // PowerShell treats a bare token starting with `@` as splatting, so quote leading `@` on Windows.
  if (word !== "" && (windows ? /^(?!@)[\w@%+=:,./\\-]+$/ : /^[\w@%+=:,./-]+$/).test(word)) return word;

  return windows ? `"${word}"` : `'${word.replaceAll("'", "'\\''")}'`;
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

/** Command is a `varve` command line in its two forms: `shown`, the short one, and `full`, as it is copied. They differ only where `remote`. */
export type Command = { shown: string; full: string; remote: boolean };

/**
 * Word is one word of a command: text as it is, or text with what stands in its place, a word in
 * capitals, where it is empty or the client's shell cannot be given it.
 */
export type Word = string | { value: string; missing: string };

type CommandOptions = {
  location?: Pick<Location, "hostname" | "origin">;
  system?: ShellSystem;
  /** Further `varve` commands, each run only when the one before it succeeded. */
  then?: Word[][];
};

/**
 * varveCommand is a `varve` command line as every page shows and copies it, the one place that
 * writes one: each word quoted for the client's shell. Where the page is served from another
 * machine, the reader's own `varve` has another record, so the full form names this server with
 * `--endpoint` in every command of the line; on this machine the two forms are one.
 */
export function varveCommand(words: Word[], { location = window.location, system = clientSystem() ?? "posix", then = [] }: CommandOptions = {}): Command {
  const write = (word: Word) => typeof word === "string"
    ? shellWord(word, system) ?? "VALUE"
    : (word.value && shellWord(word.value, system)) || word.missing;
  const lines = [words, ...then].map((step) => ["varve", ...step.map(write)].join(" "));
  const remote = !isLoopback(location.hostname);
  const endpoint = remote ? ` --endpoint ${write(serverEndpoint(location))}` : "";

  return { shown: lines.join(" && "), full: lines.map((line) => `${line}${endpoint}`).join(" && "), remote };
}
