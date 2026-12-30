/**
 * TemplatePart is a run of a row's `pattern`: a placeholder by its number, or the names' own text, as
 * the pattern writes it (`written`, with escapes) and as the names have it (`text`).
 */
export type TemplatePart = { placeholder: number } | { written: string; text: string };

/**
 * An escape, or a placeholder, which alone has a group (`PathPatterns`, *Escaped names*). A
 * placeholder is looked for only past each escape: the `{1}` of `\u{1}` is none.
 */
const TOKEN = /\\(?:[ux]\{[0-9A-F]+\}|.)|\{([0-9]+)\}/gsu;

/** unescaped is the text an escape stands for. A byte that is not UTF-8 is the replacement character, as in every other name of an answer. */
function unescaped(escape: string) {
  if (escape.startsWith("\\u{")) return String.fromCodePoint(parseInt(escape.slice(3, -1), 16));
  return escape.startsWith("\\x{") ? "\uFFFD" : escape.slice(1);
}

/** templateParts reads a row's `pattern`. Runs of text are joined, so no two stand side by side. */
export function templateParts(pattern: string): TemplatePart[] {
  const parts: TemplatePart[] = [];
  const add = (written: string, text = written) => {
    const last = parts.at(-1);
    if (last && "text" in last) parts[parts.length - 1] = { written: last.written + written, text: last.text + text };
    else if (written) parts.push({ written, text });
  };

  let at = 0;
  for (const match of pattern.matchAll(TOKEN)) {
    add(pattern.slice(at, match.index));
    if (match[1] === undefined) add(match[0], unescaped(match[0]));
    else parts.push({ placeholder: Number(match[1]) });
    at = match.index + match[0].length;
  }
  add(pattern.slice(at));
  return parts;
}
