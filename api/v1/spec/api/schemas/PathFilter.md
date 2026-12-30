# PathFilter: rules

## under_path

This selects and is
not the *above* rule of spec/api/wire-rules.md. It is given
with exactly one entry in `storage_ids`, or with none. With
one, it is a path of that storage, and one the storage
cannot hold is `INVALID_PATH`. With none, it is asked of
every storage the rest of the filter leaves:
`{"filter":{"under_path":"atlas"}}` matches the paths at
`atlas` and under it by whole components, `atlas/runs` in a
Filesystem and `atlas/runs/` in a Bucket, and never
`atlas-old` or `atlas-old/`. A storage
that cannot hold the path has nothing under it and matches
nothing, which is no error. With more than one entry in
`storage_ids` it is `INVALID_REQUEST` with the field
`filter.under_path`.

## strictly_under

With `strictly_under: true`, the path `under_path`
names does not match, and the paths under it do:
`{"filter":{"under_path":"atlas","strictly_under":true}}` matches
`atlas/runs` and never `atlas`. A summary of a registered location's
contents then adds up the paths inside it, each object under the
outermost of them, and never the location's own totals. Without
`under_path` it is `INVALID_REQUEST` with the field
`filter.strictly_under`.

## query

Conditions in Varve's search syntax: the text of the UI's search bar
and of `varve find --query`. It is the only way to send a condition;
the other members of the filter say where to look.

```
env:prod @task.exit-code:137,143 -stage:tmp path:runs/*.log size:>10GiB sigma
```

Conditions separated by spaces must all hold. A condition is free text
or `FIELD:MATCH`:

| Field | Names | Match | In the response |
|---|---|---|---|
| `key` | the effective value of a tag: set on the path, or on the nearest path above that sets the key | text | `effective_tags.KEY.value` |
| `direct:key` | the value of a tag set on the path itself | text | `tags.KEY` |
| `@key` | an attribute, always set on the path itself | typed | `attributes.KEY` |
| `path` | the path | text | `path` |
| `size` | the figure the path is shown by: space on disk in a machine's Filesystem, length in a Bucket and in a Filesystem of no machine | size | none of its own: `on_disk`'s figure in a machine's Filesystem, `file_size`'s elsewhere |
| `file_size` | the sum of the lengths of its files | size | `size_bytes` of `observation.subtree`, or of `observation.entry` for a file or object |
| `on_disk` | its space on disk; a path of a Bucket has none | size | `allocated_bytes` of `observation.subtree` or `observation.entry` |
| `files` | its files: 1 for a file or object | whole number | `observation.subtree.file_count` |
| `modified` | the newest modification the last refresh found | time | `last_modified_at` of `observation.subtree` or `observation.entry` |
| `registered` | when it was registered | time | `registered_at` |
| `refreshed` | when it was last refreshed | time | `observation.observed_at` |
| `refresh` | the state of its last refresh: `never`, `absent`, `truncated` or `full` | one or more of those words | none of its own: `observation` null, else its `kind` and `coverage` |
| `registration_method` | how it came to be registered: `manual`, or automatically by an inventory analysis, `object_count` or `parent` | one or more methods, a word of lower-case letters, digits and `_` each, known or not | `registration_method` |
| `automatic` | whether an inventory analysis registered it: shorthand for any `registration_method` but `manual` | `true`, `false` or both | none of its own: `registration_method` |
| `"key"`, `direct:"key"` | a tag whose key is a reserved word | text | as `key` and `direct:key` |

A key is in the `Key` grammar. Keys are lower-case: an item that starts
with ASCII letters, digits, `.`, `_` or `-`, holds a capital before its first
`:` and would be a condition in lower case is refused, as `Env:prod`;
quote it, as `"Env:prod"`, to search for the text. Values keep their
letter case.

The reserved words are `path`, `size`, `file_size`, `on_disk`, `files`,
`modified`, `registered`, `refreshed`, `refresh`, `registration_method`,
`automatic`, `ext`, `direct`,
`cost`, `is` and `has`. `cost`, `is` and `has` name nothing yet and are
refused. `ext` is a file's extension, which a usage report's `query`
reads ([UsageQueryParam](UsageQueryParam.md)), with the same syntax and
the fields of a file; a paths query refuses it, as `ext: is a file's
extension, read in a usage report's query; quote it, as "ext":…, for the
tag`.
The response's names for the figures are refused too, each with the word
to write: `shown_bytes` (`size`), `size_bytes` (`file_size`),
`allocated_bytes` (`on_disk`), `file_count` (`files`),
`last_modified_at` (`modified`), `registered_at` (`registered`) and
`observed_at` (`refreshed`), as `size_bytes is the response's name; in a
query write file_size`. So are `file-size` and `on-disk`, as
`file-size is written file_size`. A built-in word never holds a dot, so a key with
a dot, as `team.owner`, is never reserved; keys that begin `varve.` are
Varve's.
After `direct:` comes a tag key: a reserved word there is quoted too, as
`direct:"size":big`; `direct:@key:…` is refused, since an attribute is
always set on the path itself.

A match is:

- `VALUE`, or `VALUE,VALUE,…`, one of which the field has. An unquoted
  `*` in a value matches any characters, `/` included; a value that is
  `*` alone means the field is present. `FIELD:*` is presence for every
  field but `refresh`, `registration_method` and `automatic`. Among the
  built-in fields, only `refresh`, `registration_method`, `automatic`
  and `path` take a list in a paths query, and `ext` in a usage report's
  query; sizes, counts and times take one value, a comparison or a
  range. `path` and `ext` take values and `*` patterns alone: a
  comparison or a range is refused, as `path takes text or a pattern,
  not a comparison`. A tag also meets VALUE as a write would store it
  ([*A filter by a tag's value*](../tags-and-descriptions.md#a-filter-by-a-tags-value)).
- `>VALUE`, `>=VALUE`, `<VALUE` or `<=VALUE`, and `LOW..HIGH`, both ends
  included. On a tag, a bound that reads as a number and is not quoted
  meets only values that read as numbers, compared as numbers; any
  other bound compares bytes with every value. Quote the bound of a
  version, as `nextflow.version:>="24.04"`, since `24.10.1` is not a
  number.

`-` before a condition leaves out the paths that meet it, and a path
with no value for a field meets no condition on it: `-stage:tmp` keeps
every path whose effective `stage` is not `tmp`, paths with no `stage`
included, `stage:* -stage:tmp` keeps only those with a `stage`, and
`-size:>10GiB` keeps a path never refreshed. `OR` between conditions and
parentheses group them; `-` also goes before a group, as
`-(a:x b:y)`. `OR` is not mixed with conditions side by side without
parentheses: `a b OR c` is refused, since languages differ on which binds
first. `AND` may be written between conditions and changes nothing.
Parentheses nest at most 5 deep.

Values:

- **Text** is matched as written, letter case included. A value in
  double quotes is taken to the letter, wildcards included; `\` takes
  the character after it to the letter, in quotes or out.
- **Attributes** are typed: scalar string, string array (a sorted
  deduplicated string set), number or boolean. A string-array attribute
  matches a text equality, list or wildcard condition when any member
  of the array matches. An unquoted value that reads as a number
  matches the number or the same text (scalar string or string-array
  member), and `true` and `false` match the boolean or the same text
  (scalar string or string-array member): `@task.exit-code:137` matches
  `137`, `"137"` and `["137","143"]`. A quoted value matches only text
  (scalar string or string-array member): `@task.exit-code:"137"`
  matches `"137"` and `["137","143"]`, never the number `137`.
  A comparison or a range compares numbers when its bounds are unquoted
  numbers (matching only numeric attributes) and text otherwise
  (matching scalar strings or any member of a string array); a path
  whose value is of the other type does not meet it: `@n:>5` never
  meets the text `"9"` or `["9"]`.
  Negation (`-@key:match`) is path-level (`NOT EXISTS`): it leaves out
  every path that matches `@key:match` (for a string array, if any
  member matches, the path is left out) and keeps paths that do not
  carry the key.
- **Sizes** are a number and an optional unit, in either letter case:
  `10GiB`, `500M`, `1.5TB`, `1k` ([the grammar](../../quantities.md#sizes)).
  `files` takes a whole number, with no unit.
  A size or a time that holds a space is quoted or written without it,
  as `size:>="1.2 TiB"` or `size:>=1.2TiB`: a space ends a value, and
  `size:>=1.2 TiB` is refused with those two forms, since it would mean
  1.2 bytes and the word `TiB`. So is `modified:>now-1d 4h`, and
  `modified:>2026-11-25 16:48`, where `16:48` would be a tag. A word to
  look for that would go on the value before it is quoted, as `"k"` in
  `size:>10 "k"` ([the rule](../../quantities.md#in-a-query)).
- **Times** are `now`, `now-N` with N a duration (`now-90d`, `now-1.5h`,
  `now-1w`), a date as `2026-01-31`, which stands for its whole day in
  UTC, a time as Varve prints one, `"2026-11-25 16:48 UTC"`, which
  stands for that whole minute, or an RFC 3339 time, spelled as any
  timestamp of a request (`TimestampInput`)
  ([the grammar](../../quantities.md#times)).
  `modified:<now-90d` keeps the paths with no
  file modified in the last 90 days. A bare `90d` is refused, since it
  reads both ways. Every page of a request reads the same `now`, the
  first page's.
- **Refresh states** are `refresh:never`, `refresh:absent`,
  `refresh:truncated` and `refresh:full`. `refresh:` takes no time and
  `refreshed:` no state: each refusal names the other.
- **Registration methods** are `registration_method:manual`, and for
  the automatic registrations `registration_method:object_count` and
  `registration_method:parent`; a method a later release adds is read
  too. `automatic:true` is shorthand for any method but `manual`, and
  `automatic:false` for `manual`. Every filter leaves out the
  automatic registrations, unless `include_automatic` is true or its
  query reads `registration_method` or `automatic` anywhere:
  `automatic:true,false` matches every method.

Characters the syntax reads:

| Character | Means | To the letter |
|---|---|---|
| space, tab, newline | ends a condition | `owner:"Ana Diaz"` or `owner:Ana\ Diaz` |
| `,` in a match | any of | `owner:"Diaz, Ana"` or `owner:Diaz\,\ Ana` |
| `*` in a match | any characters | `note:"5*"` or `note:5\*` |
| `..` in a match | a range | `note:"a..b"` |
| `>` `>=` `<` `<=` first in a match | a comparison | `note:">5"` |
| `(` `)` | a group | in quotes, or `\(` |
| `"` | starts and ends text taken to the letter | `\"` |
| `\` | takes the next character to the letter | `\\` |
| `-` first in a condition | leaves it out | quote the word: `"-tmp"` |
| `OR`, `AND` alone | join conditions | `"OR"` |

Inside double quotes `\` still takes the character after it, so `\"`
and `\\` write a quote and a backslash. Quoted characters are taken to
the letter, so `note:"*"` is an asterisk, never a wildcard or presence;
an unquoted `*` beside them is still a wildcard, so `env:"prod"*`
matches what starts with `prod`. On a tag or an attribute, a value any
part of which is quoted is text, never a number or a boolean:
`@task.exit-code:"137"` matches only the text `137`, and `@x:"a"*` only
text. A built-in field reads the text of its value, quoted or not:
`size:"10 GiB"` means `size:10GiB`.

Free text is words to look for: `sigma "exit code"` looks for `sigma`
and for `exit code`, each found in a path, its description, a tag value
set on it, or an attribute key, scalar string value or string-array
member, and ASCII letters match in either case. It goes at the top level only, outside parentheses and `OR`, and not
after `-`. A word that starts with a key and `:` is a condition; quote it
to search for it. A word finds values **set on** a path, in its path,
description, tags or attributes, while `KEY:word` finds the paths the
value **applies to**, inherited ones included.

### Grammar

The syntax in EBNF. Spaces, tabs and newlines end an item, and `(` and
`)` are items of their own, so they need no space around them.

```ebnf
query     = sequence ;
sequence  = condition , { [ "AND" ] , condition }        (* all hold *)
          | condition , "OR" , condition , { "OR" , condition } ;
condition = [ "-" ] , "(" , sequence , ")"               (* "-(" written together; 5 deep at most *)
          | [ "-" ] , field , ":" , match                (* a term *)
          | word ;                                       (* top level only, outside OR *)
field     = [ "direct:" ] , [ "@" ] , key                (* no "direct:@" *)
          | [ "direct:" ] , '"' , key , '"' ;
key       = ( lower | digit ) , { lower | digit | "." | "_" | "-" } ;   (* 128 at most *)
match     = [ ">" | ">=" | "<" | "<=" ] , value
          | value , "," , value , { "," , value }
          | value , ".." , value ;
value     = piece , { piece } ;                          (* empty only as "" *)
piece     = char | "*" | quoted | escape ;               (* an unquoted * is a wildcard *)
word      = wordpiece , { wordpiece } ;                  (* not OR, AND, or, and, NOT, not; no leading - *)
wordpiece = char | "," | "*" | quoted | escape ;         (* all to the letter *)
quoted    = '"' , { any - ( '"' | "\" ) | escape } , '"' ;
escape    = "\" , any ;
char      = any - ( space | "(" | ")" | '"' | "\" | "," | "*" ) ;   (* no ".." in a match *)
space     = " " | tab | newline | carriage return ;
```

An item that starts with a `field` and `:` is read as a term, never as
a word. A term on a size or a time and the words after it that together
are one size or time, as `size:>1.2 TiB` or
`modified:>2026-11-25 16:48 UTC`, are refused.

### How the server reads it

The server reads a query into its own filter where that expresses it;
the rest is a condition checked for each path the filter matches. The
table names that filter as [the shared table of queries](../filter-query.golden.json)
does, and writes a condition as that table prints it, for reading only.
These names are the table's, for how the server reads a query; they are
not members of `PathFilter`.

| Typed | Holds as |
|---|---|
| `sigma` | `terms: ["sigma"]` |
| `env:prod,dev` | `effective_tags: {"env": ["prod", "dev"]}` |
| `direct:owner:dana` | `direct_tags: {"owner": ["dana"]}` |
| `-owner:*` | `missing_tags: ["owner"]` |
| `refresh:never,absent` | `observation_status: ["never", "absent"]` |
| `automatic:true` | `automatic: true` |
| `registration_method:parent,object_count` | `registration_methods: ["parent", "object_count"]` |
| `size:>10GiB` | `shown_bytes: {"gte": 10737418241}` |
| `file_size:>=1GiB` | `size_bytes: {"gte": 1073741824}` |
| `modified:<now-90d` | `last_modified_at: {"lt": …}` |
| `-size:>10GiB` | `NOT size >= 10737418241` |
| `-stage:tmp` | `NOT stage = "tmp"` |
| `pipeline:my-*` | `pipeline = glob "my-*"` |
| `@task.exit-code:137,143` | `@task.exit-code in [137, "137", 143, "143"]` |
| `@cpu-hours:10..100` | `@cpu-hours >= 10 AND @cpu-hours <= 100` |
| `path:runs/*/work/*.log` | `path = glob "runs/*/work/*.log"` |

Only conditions at the top level are read into that filter: inside
`OR`, after `-` or in parentheses they are conditions, which mean the
same.

A query whose conditions cannot all hold, as `env:prod env:dev`, matches nothing and
is no error.

A query that cannot be read is `INVALID_REQUEST` with the field
`filter.query`. When one part of the text is at fault, `details.start`
and `details.end` are the first character at fault and the one after
its last, counted in characters (Unicode code points) from 0, and the
message ends with the first of them counted from 1:
`filter.query: a quote is not closed (at character 6)` for `café "x`.
A query is also refused, with no offsets, when it names more than 32
keys. A key counts once however often it is named, and once in each of
tags, tags set on the path (`direct:`) and attributes (`@`):
`env:a -env:* direct:env:b @env:c` names three.

## Related rules

- [Above and under](../wire-rules.md#above-and-under)
