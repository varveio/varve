/// <reference types="vite/client" />

import ts from "typescript";
import { expect, it } from "vitest";

const sourceFiles = import.meta.glob<string>("./**/*.{ts,tsx}", {
  eager: true,
  import: "default",
  query: "?raw",
});

it("keeps UI imports on the shared foundation without MUI or Emotion", () => {
  const legacyImports: string[] = [];

  for (const [path, source] of Object.entries(sourceFiles)) {
    const file = ts.createSourceFile(path, source, ts.ScriptTarget.Latest, true);
    for (const statement of file.statements) {
      if (!ts.isImportDeclaration(statement) && !ts.isExportDeclaration(statement)) continue;
      const specifier = statement.moduleSpecifier;
      if (!specifier || !ts.isStringLiteral(specifier)) continue;
      if (/^@(?:mui|emotion)\//.test(specifier.text)) legacyImports.push(`${path}: ${specifier.text}`);
    }
  }

  expect(legacyImports).toEqual([]);
});
