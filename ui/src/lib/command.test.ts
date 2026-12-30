import { expect, it } from "vitest";
import { shellWord, UNTYPABLE, varveCommand } from "./command";

it("quotes for a shell only the words that need it", () => {
  expect(shellWord("work:atlas/2026/", "posix")).toBe("work:atlas/2026/");
  expect(shellWord("work:my runs/it's", "posix")).toBe(`'work:my runs/it'\\''s'`);
});

it("shows the short command everywhere, and copies it with the server named where the page comes from another machine", () => {
  for (const hostname of ["localhost", "127.0.0.1", "[::1]"]) {
    expect(varveCommand(["patterns", "work:atlas/"], { location: { hostname, origin: `http://${hostname}:7400` } })).toEqual({ shown: "varve patterns work:atlas/", full: "varve patterns work:atlas/", remote: false });
  }
  expect(varveCommand(["patterns", "work:my runs/"], { location: { hostname: "varve.example.org", origin: "https://varve.example.org" } })).toEqual({
    shown: "varve patterns 'work:my runs/'",
    full: "varve patterns 'work:my runs/' --endpoint https://varve.example.org",
    remote: true,
  });
});

// TestTypedWord of internal/cli/shell_test.go; keep them alike. Its two words of bytes that are not
// UTF-8 have no spelling in a JavaScript string.
it.each([
  ["work:atlas/runs-42", "posix", "work:atlas/runs-42"],
  ["work:my runs/42", "posix", `'work:my runs/42'`],
  ["it's", "posix", `'it'\\''s'`],
  ["", "posix", `''`],
  ["second:line\nbreak", "posix", `$'second:line\\nbreak'`],
  [String.raw`second:line\u{A}break`, "posix", String.raw`'second:line\u{A}break'`],
  ["nul\0here", "posix", undefined],

  ["archive:a,b", "windows", "archive:a,b"],
  ["@missing", "windows", `"@missing"`],
  ["C:\\trailing\\", "windows", "C:\\trailing\\"],
  ["archive:my folder", "windows", `"archive:my folder"`],
  ["line\nbreak", "windows", undefined],
  ["http://localhost:8080/$bucket", "windows", undefined],
  ["archive:folder space\\", "windows", undefined],
  ["--%", "windows", undefined],
  ["archive:folder\u201dname", "windows", undefined],
  ["archive:folder\u201cname", "windows", undefined],
  ["archive:folder\u201ename", "windows", undefined],
  [`archive:folder"name`, "windows", undefined],
] as const)("quotes %j for a %s shell as the command line does", (word, system, quoted) => {
  expect(shellWord(word, system)).toBe(quoted);
});

it.each(["D:\\My Data\\", "--%"])("prints no command for %j on Windows, in the command line's words", (word) => {
  const location = { hostname: "localhost", origin: "http://localhost:7400" };
  expect(varveCommand(["storage", "add", { value: word, missing: "PATH" }], { location, system: "windows" }))
    .toEqual({ shown: UNTYPABLE, full: UNTYPABLE, remote: false, untypable: true });
});
