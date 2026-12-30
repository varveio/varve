import { expect, it, vi } from "vitest";

vi.mock("../basePath", () => ({ basePath: "/varve" }));

it("names the server by its origin and base path where the page comes from another machine under one", async () => {
  const { varveCommand } = await import("./command");
  expect(varveCommand(["show", "archive:runs/"], { location: { hostname: "varve.example.org", origin: "https://varve.example.org" } }).full)
    .toBe("varve show archive:runs/ --endpoint https://varve.example.org/varve");
});
