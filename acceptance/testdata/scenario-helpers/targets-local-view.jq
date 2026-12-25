# What varve answered about a storage or a registered path, ready to
# compare with a want file. Times are written TIME, and the day of a price
# list DAY, when they have that form. A registered path's observation is
# cut down to what does not depend on the disk. On a Mac (--argjson mac
# true) the boot disk's boot_volume_group, which lists its firmlinks, is
# written null when it has the contract's shape, so that one want file
# serves every system. A Filesystem's volume_id, which only some systems
# report, is left out for the same reason.
#
# It reads a storage, a page of storages, a registered path, and the
# answers to storage add and to register, edit, tag and untag. A member
# the contract always prints is checked with need before it is read, since
# jq reads a missing member as null, and a TIME or DAY that varve printed
# itself stops the view.
def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

def never($word): if . == $word then error("varve returned \($word) itself") else . end;

def time:
  never("TIME")
  | if type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\\.[0-9]{9}Z\\z")
    then "TIME"
    else . end;

def day:
  never("DAY")
  | if type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}\\z") then "DAY" else . end;

def or_null(f): if . == null then . else f end;

def firmlink:
  type == "object"
  and keys == ["filesystem_path", "machine_path"]
  and (.machine_path | type == "string" and test("^/[^/]"))
  and (.filesystem_path | type == "string" and length > 0);

def boot_group:
  if $ARGS.named.mac == true
    and type == "object"
    and keys == ["firmlinks"]
    and (.firmlinks | type == "array")
    and all(.firmlinks[]; firmlink)
  then null
  else . end;

def storage:
  need(["id", "slug", "kind", "uri", "description", "tags", "live_listing", "inventory_retention", "inventory_id",
        "created_at", "updated_at", "filesystem", "options", "pricing_settings", "protocol", "cloud_account_id", "anonymous", "pricing"])
  | .created_at |= time
  | .updated_at |= time
  | if .kind == "filesystem" then
      .filesystem |= (need(["machine_id", "path", "marker_required", "boot_volume_group"])
        | .boot_volume_group |= boot_group
        | del(.volume_id))
    else . end
  | .pricing |= or_null(.rates_as_of |= day);

def path:
  need(["storage_id", "path", "registered_at", "updated_at", "description", "tags", "effective_tags", "attributes",
        "observation"])
  | .registered_at |= time
  | .updated_at |= time
  | .observation |= or_null(
      need(["observed_at", "source", "inventory_id", "kind", "coverage", "entry", "subtree", "exclusions"])
      | {kind, source, coverage});

def result:
  need(["registration", "created", "changed", "refresh"])
  | .registration |= or_null(path);

if has("items") then need(["total", "next_cursor"]) | .items |= map(storage)
elif has("storage") then need(["created", "registration_result", "marker"]) | .storage |= storage | .registration_result |= or_null(result)
elif has("refresh") then result
elif has("registered_at") then path
else storage end
