import { expect, it } from "vitest";
import { shellWord } from "./command";
import { printable, printablePath } from "./printable";

it.each([
  ["rtl\u202egnp.exe", "rtl\\u{202E}gnp.exe"],
  ["run\n1", "run\\u{A}1"],
  ["a\u0000b\u007fc\u0085d", "a\\u{0}b\\u{7F}c\\u{85}d"],
  ["zero\u200bwidth\u2028line\u2029paragraph", "zero\\u{200B}width\\u{2028}line\\u{2029}paragraph"],
  ["tag\u{e0041}", "tag\\u{E0041}"],
  ["back\\slash עברית 日本語 🦄", "back\\slash עברית 日本語 🦄"],
])("writes the characters that hide or reorder a name as the command line does: %j", (name, shown) => {
  expect(printable(name)).toBe(shown);
});

it.each([
  [" a/b /c d", "\\u{20}a/b\\u{20}/c d"],
  ["a/ /b", "a/\\u{20}/b"],
  ["a\u202e /b", "a\\u{202E}\\u{20}/b"],
  ["🦄 /x", "🦄\\u{20}/x"],
])("shows a space at an end of a path's component: %j", (path, shown) => {
  expect(printablePath(path)).toBe(shown);
});

it.each([
  ["archive:run\u202egnp.d", "$'archive:run\\342\\200\\256gnp.d'"],
  ["work:it's\\a\n\t\r", "$'work:it\\'s\\\\a\\n\\t\\r'"],
  ["work:a b", "'work:a b'"],
])("quotes a word of a command so that it hides nothing and still names %j", (word, quoted) => {
  expect(shellWord(word, "posix")).toBe(quoted);
});
