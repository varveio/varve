# UI foundation provenance

The current UI adapts selected components from
[marmelab/shadcn-admin-kit](https://github.com/marmelab/shadcn-admin-kit),
release **v2.0.0**, commit `11983abe4afc60a3904991820526aafe4d0588d3`.
Its MIT license is retained in [shadcn-admin-kit.LICENSE](shadcn-admin-kit.LICENSE).
Adapted files in `src/components/ui/` identify that source. The release's
actual primitives use **Base UI**, not Radix. Source is copied and maintained
locally; the similarly named npm package is not used as the kit distribution.

## Approved dependencies

The owner approved these exact pins for the visual-foundation adaptation:

| Package | Version | Role |
|---|---|---|
| `@base-ui/react` | 1.6.0 | accessible unstyled interaction primitives |
| `lucide-react` | 0.506.0 | bundled icons |
| `class-variance-authority` | 0.7.1 | shared component variants |
| `clsx` | 2.1.1 | class composition |
| `tailwind-merge` | 3.5.0 | variant override composition |
| `tailwindcss`, `@tailwindcss/vite` | 4.2.1 | static CSS build |
| `tw-animate-css` | 1.4.0 | shared transition utilities |

These pins fall within the selected release's declared ranges and support the existing
React 19.1.1 / Vite 7.3.6 build. React, TypeScript, TanStack Router/Query,
generated types, API client, navigation and useful domain helpers are retained.
The authoritative installed dependency set remains `package.json` and its lockfile.

## Reuse and local ownership

Varve adopts the kit's sidebar/drawer structure, control variants, accessible
menus/popovers, form-field styling and visual conventions. It retains one
static SPA and one resource navigator at every width. `src/design.css`
centralizes Varve's neutral/petrol tokens, bundled Inter Variable and
Geist Mono Variable fonts, density and responsive adaptations.

The complete kit's `Admin`, `List`, `DataTable` and `Form` controllers depend
on `ra-core` resource/form conventions and routing/query contexts. They are not
adopted: Varve already owns typed operations, URL state, sparse path meaning and
opaque-cursor pagination. No fake CRUD resource or page-number adapter is added.
This choice leaves Varve owning filters, query/cursor orchestration, capability
checks, metadata forms/receipts and observation semantics. It is a visual-kit
adaptation, not a claim that bare components supply complete admin controllers,
and is never described as adopting the complete admin kit. The adaptation
removed MUI and Emotion, and new screens extend this single foundation.

Local adaptations include:

- Relative source imports and retained MIT notices.
- A 1024 px persistent-sidebar boundary with the same resource list in a Sheet
  below it; browser-local collapse preference replaces upstream cookie behavior.
- Varve's shared palette, typography, readable two-line list descriptions and
  phone layouts that place facts below path identity.
- A small System/Light/Dark provider. Base UI's CSP provider receives the
  existing validated nonce.
- Only required state variants from the kit stylesheet; no shadcn generator
  dependency, runtime registry fetch, `next-themes` initialization script or
  Next.js server. Native controls or Base UI serve interaction needs without
  introducing `cmdk` and another dialog family.
- Omission of demo data providers, rich-text editors, charts, auth/admin-account
  controls and unrelated paid or hosted features.

When updating upstream recipes, compare against this exact release, retain
license attribution, and recheck keyboard/focus, CSP, visual/readability and
Varve's domain behavior. Do not replace local controllers as incidental cleanup.
