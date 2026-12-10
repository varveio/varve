# Writing the manual

How pages in `docs/` are shaped and worded. It names no product, so a
sibling project can use it with its own glossary. For terms, see the
[glossary](glossary.md).

The limits come from measuring the manuals of uv, the GitHub CLI, kubectl,
Stripe, Cloudflare, Fly.io, Supabase, DuckDB and others (December 2026).

## A guide is not a contract

The contracts in `api/v1/` are complete. A manual page is not, and must not
try to be. Say the normal case and link to the rule for the others.

Put every consequence in one short block directly before the command it concerns.
Give the cost, who pays and roughly how long it takes. Say what it records
(every file name for a listing), overwrites or deletes, and whether deletion
is silent. Name who else is affected and what an incomplete answer leaves out.

If a behavior needs several paragraphs to explain, ask first whether the
behavior should be simpler.

## Page kinds

Each page has one kind and does one job. A page named below is its own
kind; any other page takes the kind of its directory. An index page
(`README.md`) only navigates.

| Kind | Where | Its one job | Prose words |
|---|---|---|---|
| Getting started | `guide/getting-started.md` | One path from install to a first answer | 600, at most 1,200 |
| How-to | `guide/` | Complete one goal the reader already has | 600, at most 1,200 |
| Concept | `concepts/` | Explain one idea and why it works that way | 500, at most 1,000 |
| Reference | `reference/`, generated | Say what one command or operation takes and returns | description at most 120 |
| Known limits | `guide/known-limits.md` | What does not work, and the way round it | 60 an entry, at most 150 |
| Troubleshooting | `guide/troubleshooting.md` | Symptom, cause, fix | 150 an entry |
| Internals | `internals/` | How it is built, for contributors | no limit |

Prose words leave out code blocks, tables and headings. The first number is
the target, the second the limit. An entry is one second-level heading.

The exact rules of a mechanism, in full, are the contract's: the YAML
files in `api/v1/` and the prose beside them in `api/v1/spec/`. They are
not a manual page. A manual page links to the rule that governs.

## When to split a page

- It is over its limit.
- Its title joins two goals with "and".
- It has more than eight second-level headings (exclude *Next* in getting started).
- A how-to explains why for more than three sentences: move that to a
  concept page.
- Two pages state the same rule: one page owns it, the other links.
- A how-to shows two ways to do the task: keep the recommended one. Keep
  a branch the reader's own setup requires, such as a provider or an
  operating system.

## Section order

**How-to.** Title, an imperative phrase ("Import a listing"). One sentence
on the reader's goal. *Before you begin*, if anything is needed. Numbered steps.
*Check it worked*. *Next*.

A how-to links to a concept for an explanation. Keep every step on the how-to.
*Before you begin* starts with the reader's own storage, then introduces the example.

**Concept.** No steps. Title, a noun. One paragraph: what it is and why it matters.
*How it works*. One example. *What it does not do*. *Related*.

**Getting started.** One path only. At most eight steps. No limits, no
alternatives, no notes on how the manual is tested. Ends with *Next*.
How-tos and getting started use `## 1. Verb phrase` for steps.

**Command page.** Generated; its order is the generator's. A command's `description` in
`api/v1/cli/commands/` says what the command does, what it reads and writes, and
whether it changes anything. A paragraph that would be the same in another
command's description belongs in `api/v1/spec/`.

**API operation.** Method and path, summary, description (one paragraph),
parameters, responses, examples. Errors, paging and other shared rules are
stated once, not in each operation.

## Edge cases

- A how-to carries an edge case only if it changes a step or is one of
  the consequences above. Keep it in that step's block before the command. A page
  that needs more than three has the wrong normal case, or is two pages.
- A limit goes in `guide/known-limits.md`.
- A failure goes in troubleshooting. Its heading is the symptom as the
  reader meets it; the exact message is quoted below the heading.
- Everything else stays in the contract, and the page links to it.

## Sentences

1. Address the reader as "you". Steps are imperative: "Run `varve du`".
2. Name the actor: "Varve skips symbolic links", not "a symbolic link is
   not followed".
3. Aim for 18 words a sentence. Rewrite one that passes 30, as two
   sentences or a list, not as shorter words.
4. A paragraph has at most three sentences. Three or more parallel cases
   are a list or a table.
5. Plain word order. No "one that was made elsewhere is imported".
6. Say what to do, then when: "To discard a path's description and tags
   with it, run `varve unregister TARGET --force`".
7. Use at most two introductory sentences before a command. Give its consequences room when needed.
8. Show the shortest output that proves the step worked, ten lines or
   fewer where the example test allows it (`docs/examples_test.go` runs
   the examples and compares their output). Do not print the same output
   twice.
9. One caveat a step.
10. No operation IDs, schema names or error codes in getting started or a
    how-to, unless the task is scripting.
11. Nothing about how the manual is tested, and nothing about features not
    built.
12. A link is the end of a sentence or its own line, and its text names
    where it goes.
13. Vary sentence openings, especially the verbs that introduce output.
14. No "simply", "just", "note that", "please".
15. Write American English: "color", "behavior", "labeled", "summarize".

## Examples

- Change an example value only once.
- Keep `…` away from a line whose presence, absence or completeness the prose asserts.
- Reserve `real-run` for provider reads. Check each value the prose names with an exact example against the stand-in.

## Writing with an agent

- Start from a page that already follows this guide and match it. The
  model pages are listed at the top of `docs/pages_test.go`.
- Stop when the reader can do the task and check it worked. Then read
  the page again and cut what repeats.
- Do not meet a limit by packing clauses into fewer sentences, or by
  moving sentences into a table. A page that is shorter and harder to
  read has failed.
- The limits and the section orders are prompts for editing. The test is
  whether a reader who follows only the page reaches the outcome.

## Checks

`go test ./docs` holds getting started, each how-to and each concept
page to its limit (`pages_test.go`).
It checks each known-limits and troubleshooting entry against 150 words.
Use at most 25 words for each CLI output description, argument or flag request mapping, and error sentence or step that describes a rule.
The same limit applies to bullets and table cells under Output, Prints and Arguments on generated command pages.
For other CLI contract fields and generated reference entries the limit is 60 words.
Help pages, command descriptions and literal error messages and steps that the binary prints are exempt from the contract limits.
An HTTP contract description has at most 120 words, with named exceptions in `reference_limits_test.go`.
