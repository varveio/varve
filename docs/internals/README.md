# Internals

These pages explain how the code does what `api/v1/` promises and never override that contract.

## Find the code

- [Package map](packages.md) locates the CLI, HTTP server, record and Swath adapters.
- [The record and the inventory](model.md) explains why Varve stores registrations separately from listings.
- [Resolving a target](targets.md) follows an operand from parsing to a printable storage address.
- [Printing names safely](printing-names.md) covers escaped display text and shell spellings.
- [How Varve is tested](testing.md) locates package, acceptance and example tests.

## Change a write

- [SQLite record invariants](record.md) identifies the keys, constraints and checks owned by the adapter.
- [Inspect a registration in SQLite](inspect-record.md) traces one fixture from a CLI write to its rows.
- [Managed inventory attempts](inventories.md) covers ownership, cancellation, recovery and resume, and how a commit copies a client's listing from its drop-off.
- [Inventory selection and retention](inventory-selection.md) follows the manifest, selection transaction and post-commit file removal.
- [Inputs to a refresh](refresh-sources.md) identifies the source and scope each writer measures.
- [Publishing a path observation](refresh-publication.md) covers settlement, concurrent registrations and version checks.

## Change a figure

- [Where a displayed figure comes from](reading-figures.md) identifies its source, timestamp and missing-data rules.
- [Counting hard links](hard-links.md) explains identity evidence, independent folder counts and the memory limit.
- [Ownership of grouped figures](grouped-figures.md) distinguishes exclusive inventory shares from overlapping observations.
- [Add a figure to a usage report](adding-figures.md) walks through the tally, wire result, display and checks.
- [Pricing a Bucket measurement](cost-estimates.md) traces a listed object from rate selection to a rounded amount.
- [How Varve summarizes file patterns](file-patterns.md) explains sampling and recounting.
