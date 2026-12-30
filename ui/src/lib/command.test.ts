import { expect, it } from "vitest";
import { shellWord, varveCommand } from "./command";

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
