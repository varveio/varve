# What the stability rule covers

[Stability](README.md#stability) states the rule for 0.x and says what a minor version and a patch release are.

## What the rule covers

The rule covers these parts:

- A route and its method.
- An `operationId`.
- The name, type and meaning of a parameter and of a member.
- Which members a request must give.
- The guarantee that a response member which is never null stays so.
- What an enumeration value means.
- A failure's `code`, its HTTP status and the `details` listed for it.
- Each rule under [Rules that hold everywhere](README.md#rules-that-hold-everywhere).

## What may be added

In any release, without notice, the API may add:

- An operation.
- A parameter or member of a request that is optional and whose absence means what the request meant before.
- A member of a response. A client ignores a member it does not know.
- A value of an enumeration that a response carries: a kind, a provider, a source, a status, a reason, an outcome, an `ErrorCode`, a warning's code, a feature of `Server.features`.
- A key in a failure's `details`.

For a response enumeration, a client accepts a value it does not know. It shows it or passes it on as the word it is, and never takes it for a value it knows.
The `enum` lists in the HTTP contract give the values of this release, not a closed set.

## What a client does not rely on

A client does not rely on the words of a `message`, the order of an object's members or what a cursor holds.
A line that begins `x-go-` is for this repository's own generator.

## Left out, null or empty

Where a member of a response may be left out, these meanings apply everywhere and in every release.

| Response member that may be left out | Meaning |
|---|---|
| Left out | The member does not apply here, as a price does not apply to a Filesystem, or the request did not ask for it. |
| Null | It applies and its value is unknown or there is none. |
| Empty (`[]`, `{}`) | It applies and holds nothing. |

A client never reads a member left out as null or as empty.
