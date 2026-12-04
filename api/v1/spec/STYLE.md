# Writing a contract rule

An implementer should be able to find the rule for one input and determine what the caller observes. The CLI and HTTP contracts include these pages.

## Shape the page around a decision

Open with a short paragraph naming the mechanism. Use descriptive `##` headings. Keep a single mechanism in one file. Split only files over 250 lines. When mechanisms need separate pages, keep the original path as an entry page and link its parts in reading order.

Use a numbered list when order decides the outcome. Use a decision table when conditions interact. Put one rule in each sentence or row. Name the actor, use active voice and keep each sentence under 30 words. Preserve examples. Put literal strings, codes and flags in code spans with their exact spelling. Link to the owning section, or name the schema or entry and link to its file. Never link by line number.

## Rewrite and verify one file

1. Assign each worker one original file and its inbound references. Edit shared files one after another, including `errors.md` and the fragments under `api/v1/cli/` and `api/v1/openapi/`. Record the starting commit.
2. Before editing, make a numbered checklist outside the repository. Give every condition, exception, precedence, default, refusal, observable effect and literal its own row. State the full condition in every row, including conditions carried over from earlier sentences, paragraphs or headings. Quote the source and give its line numbers. Include error codes and exit statuses.
3. Rewrite from the checklist. Never merge rules or reorder precedence. A table cell restates only a combination the source states. Dropping a condition changes the rule. Keep disputed wording verbatim. Move only unobservable implementation details to internals, verbatim and with a link. Get a human's approval first. Error precedence, writes and atomicity stay in the contract.
4. Trace each row to its new file, heading and wording. Trace each new sentence or table row back to its sources. Before merge, a second model that has never seen the writer's checklist builds its own from the original and traces both directions. Resolve every unexplained difference.
5. Repoint inbound links in the specs, YAML, code comments and manual. Update path-specific export exceptions where needed. Regenerate affected reference pages.
6. Exercise the ten most easily misread rules against the built binary with a throwaway `VARVE_HOME`. Record commands, observations and untested cases.
7. Run the comparison below. Keep every quantifier and scope condition, including *no other*, *whatever*, *in any case* and *begins with*. Explain each count difference against the source.
8. Run `go build ./...`, `go vet ./...`, `make fmt-check`, `make generate-check`, `go test ./docs ./internal/cli/... ./internal/speccheck`, `scripts/export/test.sh` and `git diff --check`. Check every relative link and anchor under the specs and docs. Repeat the generation check on the commit.
9. Report word counts, checklist size, verbatim rows, internals moves, trace coverage, checks and residual risk. Identify the rows to review first.

From the repository root, give the ref and its original files, then `--` and the rewritten files. For Targets, run

```sh
go run ./internal/speccheck origin/main api/v1/spec/cli/targets.md -- api/v1/spec/cli/targets*.md
```

The check compares every code span, error code, exit figure and quoted literal byte for byte, counting repeats. Any difference fails the rewrite. It prints scope-word differences for review.
