# Descriptions and tags

A path, a storage, a machine and a cloud account each have a description and tags.
The rules of this page hold for all of them, in every request that writes either: one that adds the thing, and one that edits it.
No operation adds a limit of its own.

## What is accepted

| Input | Stored as | Refused |
|---|---|---|
| A tag key ([`Key`](../../openapi/components/schemas/Key.yaml)) | As sent | Outside the key grammar: `INVALID_KEY`, reason `grammar`. Beginning `varve.`: `INVALID_KEY`, reason `reserved`. Both hold for a key set and for a key removed. |
| A tag value ([`TagValue`](../../openapi/components/schemas/TagValue.yaml)) | Without leading and trailing white space | Holds U+0000, is then empty, or is then longer than 2,048 UTF-8 bytes: `INVALID_REQUEST`, with `field` `tags.KEY` |
| A description ([`Description`](../../openapi/components/schemas/Description.yaml)) | Without leading and trailing white space | Holds U+0000, or is then empty: `INVALID_REQUEST`, with `field` `description` |

White space is what Unicode calls `White_Space`, a no-break space and a line break included.
Every other character is kept, a line break or another control character inside the text included. A client escapes what it prints.

A tag value that is not a string is `INVALID_REQUEST` with `field` `tags.KEY`, and `tags` that is not an object has `field` `tags`.
These are refused with [the form of the body](request-checks.md#the-first-checks-of-a-body), before any other check of this page.
In an item of [`applyPathBatch`](applyPathBatch.md), `field` begins with the item, as in `items[2].tags.team`.

Text that is not UTF-8 is not refused. Bytes of the body that are not UTF-8, and an escaped surrogate without its pair, are read as U+FFFD and stored so, in a value and in a description. A key that holds one is outside the key grammar.

A description has no length limit of its own. [The size of a body](request-checks.md#the-size-of-a-body) bounds it.

## An edit of tags

In a patch, `tags` maps each key to its new value, or to null to remove it.
A key the patch does not name keeps its value. Removing a key that is not set changes nothing.
Null in place of the whole map removes every tag a request may remove. A tag whose key begins `varve.` stays.

The empty string removes nothing: it is refused, for a tag value and for a description. Null removes a description.

## Null in a request that adds

[`registerPath`](registerPath.md) and [`applyPathBatch`](applyPathBatch.md) take null for `description`, for `tags` and for a tag, with the meaning it has in an edit: on a path registered already, they write what is given.
On a new path there is nothing to remove, and null writes nothing.

[`addStorage`](addStorage.md), [`addMachine`](addMachine.md) and [`addCloudAccount`](addCloudAccount.md) change nothing that is recorded.
They refuse each of these nulls with `INVALID_REQUEST`, and `field` `description`, `tags` or `tags.KEY`. A member with no value is left out.

## What is stored already

These rules hold for what a request gives. A value already recorded that they would refuse is shown as it is, and does not keep the rest of the thing from being edited.
It can be replaced or removed, and it cannot be given again.
The same holds for the name of a credential ([`AWSProfile`](../../openapi/components/schemas/AWSProfile.yaml)).

## The order of the checks

Check `description` before `tags`.
Check the keys of `tags` in ascending order of their bytes, and each key before its value. Report the first refusal.
A refused request writes nothing.
