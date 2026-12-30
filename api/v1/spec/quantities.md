# Sizes, durations and times as typed

A size, a duration or a time is typed in one grammar everywhere: in a flag whose value is SIZE, DURATION or TIME, in a [query](api/schemas/PathFilter.md#query), and in the browser's fields.
A member of a request or an answer that holds a number or a [`Timestamp`](../openapi/components/schemas/Timestamp.yaml) is no such text.

[The shared table of cases](quantities.golden.json) gives texts and what each means. Every implementation is tested against it.

```ebnf
size     = number , [ [ " " ] , sizeunit ] ;
sizeunit = "B" | ( "K" | "M" | "G" | "T" | "P" | "E" ) , [ "B" | "iB" ] ;   (* in either letter case *)
duration = part , { [ " " ] , part } ;
part     = number , [ " " ] , ( "s" | "m" | "h" | "d" | "w" ) ;             (* lower case only *)
time     = date | instant | "now" | "now-" , duration ;
number   = digit , { digit } , [ "." , digit , { digit } ] ;
```

No other space, sign, comma or exponent is read.

## Sizes

| Unit | Bytes in one |
|---|---|
| none, `B` | 1 |
| `K`, `M`, `G`, `T`, `P`, `E` and `KiB`, `MiB`, `GiB`, `TiB`, `PiB`, `EiB` | 1024 to the power 1 to 6 |
| `KB`, `MB`, `GB`, `TB`, `PB`, `EB` | 1000 to the power 1 to 6 |

Letter case never changes a size: `1k`, `1K` and `1KiB` are 1024 bytes, and `1kb` is 1000.
Every size Varve prints for a person can be typed back: `1.2 TiB` means what it says.
The largest size is 9223372036854775807 bytes.

A size may stand between two whole numbers of bytes, as `1.1K` stands for 1126.4 bytes. A bound means what it says of whole bytes:

| Bound | `1.1K` | `1K` |
|---|---|---|
| at least (`>=`, `--min-size`) | 1127 and more | 1024 and more |
| above (`>`) | 1127 and more | 1025 and more |
| at most (`<=`, `--max-size`) | 1126 and less | 1024 and less |
| under (`<`) | 1126 and less | 1023 and less |
| exactly | no size | 1024 |

A flag or member that takes whole bytes alone may refuse such a size.

## Durations

`s`, `m`, `h`, `d` and `w` are a second, a minute, an hour, 24 hours and 7 days.
The parts are added up. No order of units is asked, and a unit may be given twice.
The total is rounded down to the nanosecond.
It is above zero and at most 9223372036.854775807 seconds, about 292 years.

A place that takes a duration may ask for more: `--max-duration` takes at least one second, and rounds down to whole seconds.

## Times

| Typed | Stands for |
|---|---|
| A date, `2026-12-01` | That whole day in UTC, whatever the time zone of the machine |
| An RFC 3339 time, `2026-12-01T09:30:00Z` or `2026-12-01T09:30:00+02:00` | That instant, spelled as a [`TimestampInput`](../openapi/components/schemas/TimestampInput.yaml) |
| `now` | When the command ran; in a query, when the server read the first page |
| `now-DURATION`, `now-1w` | That long before `now` |

A time with no zone, as `2026-12-01T09:30:00`, is refused.

A bound by a date never cuts the day in two:

| Bound | `2026-12-01` | An instant |
|---|---|---|
| at or after (`>=`, `--…-since`) | from `2026-12-01T00:00:00Z`, the day included | from the instant, itself included |
| after (`>`) | from `2026-12-02T00:00:00Z` | after the instant |
| before (`<`, `--…-before`) | before `2026-12-01T00:00:00Z`, the day left out | before the instant |
| at or before (`<=`) | before `2026-12-02T00:00:00Z`, the day included | up to the instant, itself included |
| exactly | that day | that instant |
| `LOW..HIGH` | as `>=LOW` and `<=HIGH` | as `>=LOW` and `<=HIGH` |

Where the name of a flag says which way it reads, as `--modified-since` does, DURATION alone is `now-DURATION`: `--modified-since 7d` is `--modified-since now-7d`.
A query refuses a DURATION alone, since `modified:<7d` reads both ways, and says to write `now-7d`.

## Accepted and refused

| Form | Accepted | Refused |
|---|---|---|
| Size | `0`, `512B`, `1k`, `1K`, `1kb`, `1.1K`, `10GiB`, `10 GiB`, `1.5TB`, `2p` | `K`, `1Ki`, `1X`, `.5G`, `1,000`, `1e3`, `-1K`, `8EiB` |
| Duration | `90s`, `5m`, `1.5h`, `1h30m`, `1d 4h`, `7d`, `1w`, `0.5s` | `0s`, `5`, `1D`, `1mo`, `500ms`, `-1h`, `1h `, `P1D` |
| Time | `2026-12-01`, `2026-12-01T09:30:00Z`, `now`, `now-1w`, `now-1.5h` | `2026-12`, `2026-02-29`, `2026-12-01 09:30`, `today`, `now+1d`, `now-0s` |

A refusal says what the form takes and gives texts that are accepted.
