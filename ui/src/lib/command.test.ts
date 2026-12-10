import { expect, it } from "vitest";
import { shellWord, varveCommand } from "./command";

it("quotes for a shell only the words that need it", () => {
  expect(shellWord("work:atlas/2026/")).toBe("work:atlas/2026/");
  expect(shellWord("work:my runs/it's")).toBe(`'work:my runs/it'\\''s'`);
});

it("shows the short command everywhere, and copies it with the server named where the page comes from another machine", () => {
  for (const hostname of ["localhost", "127.0.0.1", "[::1]"]) {
    expect(varveCommand(["summary", "work:atlas/"], { hostname, origin: `http://${hostname}:7400` })).toEqual({ shown: "varve summary work:atlas/", full: "varve summary work:atlas/", remote: false });
  }
  expect(varveCommand(["summary", "work:my runs/"], { hostname: "varve.example.org", origin: "https://varve.example.org" })).toEqual({
    shown: "varve summary 'work:my runs/'",
    full: "varve summary 'work:my runs/' --endpoint https://varve.example.org",
    remote: true,
  });
});
