/**
 * HOSTILE is a character that can hide or reorder the text around it: a control character, a
 * Unicode format character (an override of the writing direction among them), and the line and
 * paragraph separators. It is the command line's rule (docs/internals/printing-names.md).
 */
const HOSTILE = /[\p{Cc}\p{Cf}\u2028\u2029]/gu;

/** isPlain says that a text holds no character printable would replace. */
export function isPlain(text: string) {
  return text.search(HOSTILE) < 0;
}

/** printable is a name as the command line prints it: each HOSTILE character as `\u{HEX}`, in capitals without leading zeros. */
export function printable(text: string) {
  return text.replace(HOSTILE, (character) => `\\u{${character.codePointAt(0)!.toString(16).toUpperCase()}}`);
}

/**
 * printablePath is a path, or a part of one, as printable writes it, and with a space that is the
 * first or the last character of a component as `\u{20}`, since a page shows none.
 */
export function printablePath(path: string) {
  return printablePart(path, 0, path.length);
}

/** printablePart is path[start, end) as printablePath writes it within the whole path. */
export function printablePart(path: string, start: number, end: number) {
  const atEnd = (index: number) => index === 0 || index === path.length - 1 || path[index - 1] === "/" || path[index + 1] === "/";
  let text = "";
  for (let index = start; index < end; index += 1) text += path[index] === " " && atEnd(index) ? "\\u{20}" : path[index];

  return printable(text);
}
