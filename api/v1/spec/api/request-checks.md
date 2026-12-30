# Request checks

A request can fail because of its route, its method, its query parameters or the form of its body.

## A method a route does not take

| Route and method | Response |
|---|---|
| An operation has the route, but no operation on that route takes the method | Status 405 and `INVALID_REQUEST`. The `Allow` header lists the methods of the route's operations. |
| No operation has the route | `NOT_FOUND` (404) whatever the method. |

For example, `PUT /storage/work/path` is answered with `Allow:
DELETE, GET, PATCH`.
No operation takes `HEAD`, so a `HEAD` request on a route an operation has gets the same method refusal.

## The first checks of a body

On every operation but `uploadDropOffFile`, check the form of the request body in this order. The first check that fails decides the answer.
The body of `uploadDropOffFile` is a file's bytes, read as it arrives, with its own size and its own checks ([`uploadDropOffFile`](uploadDropOffFile.md#the-body)).
None of the rules of this page about a body apply to it.

1. Check [the size of the body](#the-size-of-a-body).
2. Check that the body is JSON. Refuse unreadable JSON with `INVALID_REQUEST` and no `field`, whatever names it repeats before the place where it breaks.
3. Check for [a member given twice](#a-member-given-twice), at any depth.
4. Check the rest of the body's form: [members the operation does not take](#unknown-members-and-parameters) and the rules of the body's schema.

A repeat is reported before any other fault of the body's members, wherever each stands.
For example, `{"bogus": 0, "source": "live",
"source": "inventory"}` gives `details.field` `source` instead of `bogus`, although `bogus` comes first and no operation takes it.

Where an operation numbers its checks, these four are its first, *the form of the body*, in this order.
In such an operation, what its own description refuses of a body that has passed them (a member that does not go with the source, or with the storage's kind) comes where that operation puts it, and so after them.

## The size of a body

On every operation but `uploadDropOffFile` and `completePathRefresh`, a request body is at most 1 MiB (1,048,576 bytes as sent). This is the server's body budget.
A body of exactly the budget passes the size check.
A `queryPaths` body's `cursor` member is not counted against the budget: such a body passes when it is within the budget without the characters of its `cursor` string and the 12 of `,"cursor":""`, and within the budget and 95,927 bytes more with them, so that a continuation can repeat a request exactly as long as the budget. Whitespace around the member is counted.
A description has no limit of its own: the budget is its bound. A tag value has one ([Descriptions and tags](tags-and-descriptions.md)).

`completePathRefresh` is the one JSON operation with a budget of its own: 32 MiB (33,554,432 bytes as sent).
Its body gives one result for each registered path at or under the path read, so it grows with them.
Every other rule of this page applies to its body.

If the body exceeds the budget, refuse it with status 413 and `INVALID_REQUEST` whatever it holds.
Give `details.limit_bytes` as the number of bytes of the operation's budget, 1048576 or 33554432, with no `field`.
The server does not read that body as a request. It reports no other fault of it and writes nothing.

## A member given twice

On every operation, refuse a request body with `INVALID_REQUEST` when one object gives a member name twice.
This rule holds at every depth: the body itself, a nested object, an array item or a map of tags or attributes.
The keys of a map are its member names.

Decode JSON escapes before comparing names. Two names are one name if they are the same string (`"a"` and `"a"`).
The values do not matter: the same value given twice is refused as two values are.

For a duplicate, `details.field` gives the name preceded by its enclosing member names, joined by `.`.
Use the zero-based index in brackets for an array item. Examples are `slug`, `tags.team` and `items[2].attributes.seed`.

Of several names given twice, report the one whose second occurrence comes first in the body as sent.
For a body refused for a duplicate, nothing is read or written: no reader takes the first value, the last, or both.

## Unknown members and parameters

Refuse a request with `INVALID_REQUEST` if its body has a member the operation does not take, or its query string has a parameter the operation does not take.
Return the member's or parameter's name as sent in `details.field`. Nothing is read or written for such a request.
Of several members the operation does not take, name the first in the body as sent.

The server never drops what it does not know. If a later client asks an earlier server for something new, such as a `dry_run`, the server reports the unknown input.
The server does not make the write the client meant to hold back.
