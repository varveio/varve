import { expect, it, vi } from "vitest";
import { vocabulary } from "./api/vocabulary.gen";
import { inventoryState } from "./inventories/model";
import { workNamesRefused } from "./test/v1-inventories";

it("keeps vocabulary in use and out of handwritten browser copy", async () => {
  const { readdirSync, readFileSync } = await vi.importActual<{
    readdirSync(path: URL, options: { recursive: true; withFileTypes: true }): {
      name: string;
      parentPath: string;
      isFile(): boolean;
    }[];
    readFileSync(path: URL | string, encoding: "utf8"): string;
  }>("node:fs");
  const { URL: NodeURL, fileURLToPath } = await vi.importActual<{
    URL: typeof URL;
    fileURLToPath(url: URL): string;
  }>("node:url");
  const { join, relative } = await vi.importActual<{
    join(...paths: string[]): string;
    relative(from: string, to: string): string;
  }>("node:path");
  const sourceRoot = new NodeURL("./", import.meta.url);
  const sourceDirectory = fileURLToPath(sourceRoot);
  const contract = readFileSync(new NodeURL("../../api/v1/cli.yaml", sourceRoot), "utf8");
  const topics = contract.match(/^topics:\s*\n((?:[ \t].*|)\n)*/m)?.[0] ?? "";
  const helpKeys = new Set(Array.from(
    topics.matchAll(/^ +\{\{vocabulary\.([\w-]+)\}\}[ \t]*$/gm),
    ([, key]) => key,
  ));

  const sources = readdirSync(sourceRoot, { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile())
    .map((entry) => relative(sourceDirectory, join(entry.parentPath, entry.name)))
    .filter((path) => path !== join("api", "vocabulary.gen.ts"))
    .sort()
    .map((path) => ({
      path,
      source: readFileSync(join(sourceDirectory, path), "utf8").replace(/\s+/g, " "),
    }));

  const problems: string[] = [];
  for (const [key, { sentence }] of Object.entries(vocabulary)) {
    const reference = new RegExp(`\\bvocabulary\\s*(?:\\[\\s*["']${key}["']\\s*\\]|\\.${key}(?![\\w-]))`);
    if (!helpKeys.has(key) && !sources.some(({ source }) => reference.test(source))) {
      problems.push(`Unused vocabulary key: ${key}`);
    }

    for (const { path, source } of sources) {
      if (/\.(test|spec)\.[^.]+$/.test(path)) continue;
      if (source.includes(sentence)) {
        problems.push(`Handwritten vocabulary sentence: ${key} in ${path}`);
      }
    }
  }

  expect(problems).toEqual([]);

  expect(inventoryState(workNamesRefused).detail).toBe(vocabulary["inventory-not-usable-unreadable"].sentence);
});
