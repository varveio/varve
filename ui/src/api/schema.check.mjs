import { mkdtemp, readFile, rm } from "node:fs/promises";
import { spawnSync } from "node:child_process";
import os from "node:os";
import path from "node:path";

const generated = "src/api/v1.gen.ts";
const contract = "../api/v1/openapi.yaml";
const temporaryDirectory = await mkdtemp(path.join(os.tmpdir(), "varve-schema-"));
const temporary = path.join(temporaryDirectory, "schema.gen.ts");

try {
  const result = spawnSync(process.execPath, ["node_modules/openapi-typescript/bin/cli.js", contract, "--default-non-nullable", "false", "-o", temporary], { stdio: "inherit" });
  if (result.status !== 0) process.exitCode = result.status ?? 1;
  else {
    const [current, next] = await Promise.all([readFile(generated), readFile(temporary)]);
    if (!current.equals(next)) {
      console.error("OpenAPI wire types are stale; run npm run generate:api:v1.");
      process.exitCode = 1;
    }
  }
} finally {
  await rm(temporaryDirectory, { recursive: true, force: true });
}
