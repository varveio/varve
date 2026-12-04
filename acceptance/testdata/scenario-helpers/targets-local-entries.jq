# A live listing as varve answered it, ready to compare with a want file:
# the listing, and each entry in the order varve gave them, with its name,
# path, kind, length and folder totals, whether it carries the raw bytes
# of its name, its issue, and whether it is registered. Space on disk,
# which the disk decides, is compared with du apart. Every member the
# contract always prints is checked with need first, since jq reads a
# missing member as null.
def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

need(["items", "total", "next_cursor", "listing", "warnings"])
| {
    total,
    next_cursor,
    warnings,
    listing,
    entries: [
      .items[]
      | need(["path", "display_name", "raw_key", "kind", "entry", "subtree", "issue", "raw_link_target", "registration"])
      | {
          name: .display_name,
          path,
          has_raw_key: (.raw_key != null),
          kind,
          size_bytes: (.entry | if . == null then null else need(["size_bytes", "allocated_bytes", "last_modified_at"]) | .size_bytes end),
          subtree,
          issue,
          registered: (.registration != null)
        }
    ]
  }
