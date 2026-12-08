#!/usr/bin/env bash
# Generate the notices for one release binary, or for the union of several
# binaries from one build; several binaries end with "--" so that a forgotten
# OUTPUT cannot overwrite the last binary. Embedded builds need Vite's JSON
# license report from the same UI build (build.license.fileName:
# "npm-licenses.json").
set -euo pipefail

if [[ $# -lt 2 ]]; then
    printf 'usage: %s BINARY OUTPUT [NPM_LICENSE_REPORT]\n' "$0" >&2
    printf '       %s BINARY... -- OUTPUT [NPM_LICENSE_REPORT]\n' "$0" >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
exec node - "$root" "$@" <<'JS'
const { execFileSync } = require("node:child_process");
const { readFileSync, readdirSync, statSync, writeFileSync } = require("node:fs");
const { join, resolve } = require("node:path");

const [root, ...args] = process.argv.slice(2);
const read = (path) => readFileSync(path, "utf8");
const go = (...args) => execFileSync("go", args, { cwd: root, encoding: "utf8" });
const separator = "=".repeat(80);
const sections = ["Third-party notices for Varve"];

function section(label, text) {
    if (!text.trim()) throw new Error(`empty license or notice for ${label}`);
    sections.push(`${separator}\n${label}\n\n${text.trimEnd()}`);
}

function licenseFiles(label, dir) {
    const files = readdirSync(dir, { withFileTypes: true })
        .filter((entry) => entry.isFile())
        .map((entry) => entry.name)
        .sort();
    const isLicense = (file) => /^(licen[cs]e|copying)([._-]|$)/i.test(file);
    if (!files.some(isLicense)) throw new Error(`no license file for ${label} in ${dir}`);
    for (const file of files) {
        if (isLicense(file) || /^(notice|authors|patents)([._-]|$)/i.test(file)) {
            section(`${label} (${file})`, read(join(dir, file)));
        }
    }
}

// A package with a license of its own, apart from its module's. The module's
// files do not cover it, so each one Varve imports is named here.
const packageLicenses = { "github.com/klauspost/compress": ["gzhttp"] };

function addGoNotices(binaries) {
    const toolchain = go("env", "GOVERSION").trim();
    const modules = new Map();
    for (const metadata of binaries) {
        const lines = metadata.split("\n");
        if (!lines.includes("\tpath\tgithub.com/varveio/varve/cmd/varve")) {
            throw new Error("expected a varve binary with Go build metadata");
        }
        const built = lines[0].split(": ").at(-1);
        if (toolchain !== built) throw new Error(`expected Go ${built}, got ${toolchain}`);
        for (let index = 0; index < lines.length; index++) {
            const [, kind, name, version] = lines[index].split("\t");
            if (kind !== "dep") continue;
            const [, replacement, source, sourceVersion] = lines[index + 1].split("\t");
            if (replacement === "=>" && !sourceVersion) {
                throw new Error(`cannot read a versioned license for local replacement of ${name}`);
            }
            const module = replacement === "=>" ? `${source}@${sourceVersion}` : `${name}@${version}`;
            const label = replacement === "=>" ? `Go module ${name} ${version} => ${module}` : `Go module ${name} ${version}`;
            modules.set(label, module);
        }
    }

    // The space after each path sorts the labels in Go's module path order.
    for (const label of [...modules.keys()].sort()) {
        const { Dir } = JSON.parse(go("mod", "download", "-json", modules.get(label)));
        licenseFiles(label, Dir);
        for (const dir of packageLicenses[modules.get(label).split("@")[0]] ?? []) {
            licenseFiles(`${label}, package ${dir}`, join(Dir, dir));
        }
    }
    licenseFiles(`Go runtime and standard library ${toolchain}`, go("env", "GOROOT").trim());
}

function addBrowserNotices(npmReport) {
    const packages = JSON.parse(read(npmReport));
    if (!Array.isArray(packages) || packages.length === 0) {
        throw new Error("Vite's browser license report is empty");
    }
    for (const { name, version, identifier, text } of packages) {
        const label = `npm package ${name} ${version}`;
        section(identifier ? `${label} (${identifier})` : label, text ?? "");
    }

    // Tailwind inlines these CSS imports before Rollup tracks chunk modules.
    for (const name of ["tailwindcss", "tw-animate-css"]) {
        const dir = join(root, "ui", "node_modules", name);
        const { version } = JSON.parse(read(join(dir, "package.json")));
        if (!packages.some((pkg) => pkg.name === name && pkg.version === version)) {
            licenseFiles(`npm package ${name} ${version}`, dir);
        }
    }
}

try {
    const metadata = (binary) => go("version", "-m", resolve(binary));
    const isEmbedded = (text) => (text.match(/^\tbuild\t-tags=(.*)$/m)?.[1] ?? "").split(/[\s,]+/).includes("embedui");

    const split = args.indexOf("--");
    const paths = split === -1 ? args.slice(0, 1) : args.slice(0, split);
    const [output, npmReport, ...extra] = split === -1 ? args.slice(1) : args.slice(split + 1);
    if (paths.length === 0 || !output || extra.length > 0) {
        throw new Error("expected BINARY OUTPUT [NPM_LICENSE_REPORT] or BINARY... -- OUTPUT [NPM_LICENSE_REPORT]");
    }

    const binaries = paths.map(metadata);
    if (split !== -1) {
        // Device and inode, after following symlinks, also catch an alias of a binary.
        const target = statSync(output, { bigint: true, throwIfNoEntry: false });
        const same = (path) => {
            const binary = statSync(path, { bigint: true });
            return binary.dev === target.dev && binary.ino === target.ino;
        };
        if (target && paths.some(same)) throw new Error(`OUTPUT ${output} is one of the binaries`);
    }
    const embedded = isEmbedded(binaries[0]);
    if ((npmReport !== undefined) !== embedded || binaries.some((text) => isEmbedded(text) !== embedded)) {
        throw new Error("supply the Vite license report exactly when the binaries were built with embedui");
    }
    addGoNotices(binaries);
    if (embedded) addBrowserNotices(npmReport);
    writeFileSync(output, sections.join("\n\n") + "\n");
} catch (error) {
    console.error(`notices: ${error.message}`);
    process.exitCode = 1;
}
JS
