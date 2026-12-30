# addMachine: rules

A machine is an environment in which the paths of its Filesystems are valid ([`Machine`](../../openapi/components/schemas/Machine.yaml)).
This operation records a machine the server does not run on, so that its Filesystems can be added ([`addStorage`, *A Filesystem of another machine*](addStorage.md#a-filesystem-of-another-machine)).
It writes the record and nothing else. It reads no disk and contacts nothing.

## Which machine it is

`slug` settles which machine the request is about.
When a machine has that slug, the request is about that one. Otherwise it is a new machine.

## A repeat is safe

A request about a machine that is already recorded adds none. It answers 200 with `created: false` and changes nothing.
What it gives is compared with what is recorded and never applied, by the rule of [`addStorage`](addStorage.md#a-repeat-is-safe).
An absent member is not compared. `description` must equal the recorded value. `tags` is compared key by key, and a recorded tag the request does not name is skipped.
A difference is `MACHINE_CONFLICT`. Its details give `machine_id`, the machine found, and `field`, the first member that differs.
Compare `description` first, then the keys of `tags` in ascending order of their bytes (`tags.owner`).
Make changes with [`updateMachine`](updateMachine.md).

## A new machine

A new machine takes the slug given, with `description` and `tags`.
Machines, Filesystems and Buckets share slugs ([`Slug`](schemas/Slug.md)). A slug that a Filesystem or a Bucket has is `SLUG_IN_USE`.
A slug with the shape of an ID, or a reserved one, is `INVALID_REQUEST`.
[Descriptions and tags](tags-and-descriptions.md) gives the rules of `description` and `tags`.

## It is never the record's own

A machine this operation adds is not the record's own machine, whatever its slug.
The server reads no disk of it, and reads its Filesystems from inventories alone ([`FilesystemSettings.machine_id`](../../openapi/components/schemas/FilesystemSettings.yaml)).
A request whose slug is the record's own machine's is a repeat about that machine.

The record's own machine is created as before: by the first Filesystem added on the server's machine, or by `updateRecordMachine`.
When the slug it would take from the host name is a machine's added here, a request that would create it without a slug is refused with `SLUG_REQUIRED` and the reason `in_use` ([`addStorage`, *A Filesystem*](addStorage.md#a-filesystem)).
