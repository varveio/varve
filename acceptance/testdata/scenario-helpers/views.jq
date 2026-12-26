# Views of varve's JSON, for comparison with the files under want/.
#
# What depends on where and when the suite runs is replaced by a word: the
# mount point that place.json holds by MOUNT, a well-formed time by TIME, a
# well-formed ID by the code of its kind. A value of the wrong form, and a
# mount point that is not exactly the one expected, is left as it is, so
# the comparison fails and shows it. A value that is already one of those
# words, as varve printed it, stops the view: left as it is, it would be
# taken for the value the word stands for. Everything else is passed through
# whole, so a member the contract does not have fails the comparison too.
# A member the contract requires is checked with `need` before anything
# reads it: jq reads a missing member as null, and null is often the value
# expected. The scenario compares IDs and times themselves where it says
# that a command left them alone.

def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

def place: $place[0];

# Stops the view when varve printed one of the views' own words.
def never($word): if . == $word then error("varve returned \($word) itself") else . end;

def a_time:
  never("TIME")
  | if type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\\.[0-9]{9}Z\\z")
    then "TIME"
    else . end;

def an_id($code; $word):
  never($word)
  | if type == "string" and test("\\A" + $code + "_[0-9a-v]{19}[0g]\\z")
    then $word
    else . end;

def or_null(f): if . == null then . else f end;

# The mount point, written MOUNT. MOUNT itself stops the view.
def a_mount:
  if . == place.mount then "MOUNT"
  elif . == "MOUNT" then error("varve returned MOUNT itself as a mount point")
  else . end;

# A Filesystem's URI is file:// and its path, written plainly or with each
# component percent-encoded. The path of a drive, D:\, follows a third
# slash with / between its folders: file:///D:/.
def file_uri($path):
  if $path | test("^[A-Za-z]:\\\\") then "file:///" + ($path | gsub("\\\\"; "/"))
  else "file://" + $path, "file://" + ($path | split("/") | map(@uri) | join("/")) end;

# A firmlink as the contract has it: those two members and no other, an
# absolute machine path that is not / itself, and a path inside the
# Filesystem that is not empty.
def is_firmlink:
  type == "object"
  and keys == ["filesystem_path", "machine_path"]
  and (.machine_path | type == "string" and test("^/[^/]"))
  and (.filesystem_path | type == "string" and length > 0);

# boot_volume_group is null everywhere but on a Mac's boot disk. Only on a
# Mac is a group of the contract's shape accepted, and written as null so
# that one expected file serves; anywhere else, and in any other shape,
# whatever is there is left as it is and must be null.
def boot_group:
  if place.mac and type == "object" then
    need(["firmlinks"])
    | if keys == ["firmlinks"]
        and (.firmlinks | type) == "array"
        and all(.firmlinks[]; is_firmlink)
      then null
      else . end
  else . end;

def a_filesystem:
  need(["machine_id", "path", "marker_required", "boot_volume_group"])
  | .machine_id |= an_id("mch"; "MCH")
  | .path |= a_mount
  | .boot_volume_group |= boot_group;

def a_storage:
  need(["id", "slug", "kind", "uri", "description", "tags", "live_listing", "inventory_id", "created_at", "updated_at",
        "filesystem", "options", "pricing_settings", "protocol", "cloud_account_id"])
  | .uri as $uri
  | (if .kind == "filesystem" and any(file_uri(place.mount); . == $uri) then .uri = "file://MOUNT"
     elif $uri == "file://MOUNT" then error("varve returned file://MOUNT itself as a URI")
     else . end)
  | .id |= (an_id("fs"; "FS") | an_id("bk"; "BK"))
  | .created_at |= a_time
  | .updated_at |= a_time
  | (if .pricing != null then
       .pricing.rates_as_of |= (never("DAY")
         | if type == "string" and test("\\A[0-9]{4}-[0-9]{2}-[0-9]{2}\\z") then "DAY" else . end)
     else . end)
  | if .kind == "filesystem" then .filesystem |= a_filesystem else . end;

# ── For the scenarios of the inventories section ─────────────────────────

# A registered path, written by the word of its folder: LAB, HOME, and
# under HOME/inventories a storage's own folder and an inventory folder by
# the code of the ID that names them. The scenario checks the IDs
# themselves where it says which storage or inventory a folder is. One of
# the words printed by varve itself stops the view.
def a_path:
  if type != "string" then .
  elif test("^(LAB|HOME)(/|$)") then error("varve returned \(.) itself as a path")
  elif . == place.lab then "LAB"
  elif startswith(place.lab + "/") then "LAB" + ltrimstr(place.lab)
  elif . == place.home then "HOME"
  elif startswith(place.home + "/") then
    "HOME" + ltrimstr(place.home)
    | sub("^HOME/inventories/fs_[0-9a-v]{19}[0g](?<rest>/|$)"; "HOME/inventories/FS\(.rest)")
    | sub("^HOME/inventories/bk_[0-9a-v]{19}[0g](?<rest>/|$)"; "HOME/inventories/BK\(.rest)")
    | sub("^(?<folder>HOME/inventories/(FS|BK))/inv_[0-9a-v]{19}[0g]$"; "\(.folder)/INV")
  else . end;

# A path of this machine as the machine spells it: under a drive, D:\,
# one \ stands between folders, and elsewhere the path is as it is.
def native: if place.mount | test("^[A-Za-z]:\\\\") then gsub("[/\\\\]+"; "\\") else . end;

# The absolute path on this machine of a path inside the Filesystem.
def absolute($inside): (place.mount | sub("/+$"; "")) + "/" + $inside | native;

# Whether a location is the folder $beside of the scenario's work
# directory, which is the path $inside of the Filesystem. It may be spelled
# from the mount point df names or as the work directory is spelled to the
# scenario; the two differ where the way to it holds a symbolic link.
def spelled($inside; $beside): . == absolute($inside) or . == ($ENV.WORK + "/" + $beside | native);

def a_storage_id: an_id("fs"; "FS") | an_id("bk"; "BK");

# Space on disk is whatever the disk gives: its type is kept here, and the
# scenario compares the number with du.
def a_subtree:
  need(["file_count", "size_bytes", "allocated_bytes", "last_modified_at"])
  | .allocated_bytes |= type
  | .last_modified_at |= or_null(a_time);

def an_entry:
  need(["size_bytes", "allocated_bytes", "last_modified_at"])
  | .allocated_bytes |= type
  | .last_modified_at |= or_null(a_time);

def an_observation:
  need(["observed_at", "current_through", "source", "inventory_id", "kind", "coverage", "entry", "subtree", "exclusions"])
  | .observed_at |= a_time
  | if has("observed_from") then .observed_from |= or_null(a_time) else . end
  | .current_through |= a_time
  | .inventory_id |= an_id("inv"; "INV")
  | .entry |= or_null(an_entry)
  | .subtree |= or_null(a_subtree);

def a_registered_path:
  need(["storage_id", "path", "registered_at", "updated_at", "description", "tags", "effective_tags", "attributes", "observation"])
  | .storage_id |= a_storage_id
  | .path |= a_path
  | .registered_at |= a_time
  | .updated_at |= a_time
  | .observation |= or_null(an_observation);

# Why a listing failed: the message is for a person. The code and the
# reason are compared as they are.
def a_failure:
  need(["code", "message", "details", "request_id"])
  | .message |= (never("MESSAGE") | if type == "string" and length > 0 then "MESSAGE" else . end);

# What a listing of the whole mount holds is the machine's: a count and
# sizes of the right form are written by a word. The scenario compares the
# figures of its own folders, which it knows.
def a_result:
  need(["coverage", "file_count", "size_bytes", "allocated_bytes", "listing_started_at", "listing_finished_at", "report", "current_through", "manifest_digest"])
  | .coverage |= (never("COVERAGE") | if . == "full" or . == "truncated" then "COVERAGE" else . end)
  | .file_count |= (never("COUNT") | if type == "number" and . == floor and . >= 1 then "COUNT" else . end)
  | .size_bytes |= (never("SIZE") | if type == "number" and . == floor and . >= 1 then "SIZE" else . end)
  | .allocated_bytes |= (never("ALLOCATED") | if type == "number" and . == floor and . >= 0 then "ALLOCATED" else . end)
  | .listing_started_at |= a_time
  | .listing_finished_at |= a_time
  | .current_through |= a_time
  | .manifest_digest |= (never("DIGEST") | if type == "string" and test("^sha256:[0-9a-f]{64}$") then "DIGEST" else . end);

# An inventory. A managed one's location is written MANAGED only when it
# is the folder the contract gives it: inventories, the storage's ID and
# the inventory's ID, under Varve's home. A listing that failed may or may
# not have begun to list, so its attempt_started_at is a time or null.
def an_inventory:
  need(["id", "storage_id", "origin", "files_kept", "refreshable", "imported_from", "status", "in_use", "location", "scope_prefix", "anonymous", "created_at",
        "attempt", "attempt_started_at", "finished_at", "cancel_requested_at", "resumable", "progress", "result",
        "error", "use_error"])
  | . as $it
  | .location |= (
      if . == "MANAGED" or . == "EXT" then error("varve returned \(.) itself as a location")
      elif (("inventories/" + ($it.storage_id | tostring) + "/" + ($it.id | tostring)) as $folder
            | spelled(place.home + "/" + $folder; ".varve-home/" + $folder)) then "MANAGED"
      elif spelled(place.ext; "ext") then "EXT"
      else . end)
  | .imported_from |= or_null(never("EXT") | if spelled(place.ext; "ext") then "EXT" else . end)
  | .attempt_started_at |= (
      never("TIME-OR-NULL")
      | if $it.status == "failed" and (. == null or (a_time == "TIME")) then "TIME-OR-NULL"
        else or_null(a_time) end)
  | .id |= an_id("inv"; "INV")
  | .storage_id |= a_storage_id
  | .created_at |= a_time
  | .finished_at |= or_null(a_time)
  | .cancel_requested_at |= or_null(a_time)
  | .result |= or_null(a_result)
  | .error |= or_null(a_failure);

# One row that find returned: where it is and what is written on it.
def a_found:
  need(["path", "description", "tags", "attributes", "effective_tags"])
  | {
      path: (.path | a_path),
      tags: (.tags | with_entries(if .key == "varve.storage_id" then .value |= a_storage_id else . end)),
      attributes: (.attributes | with_entries(if .key == "varve.inventory_id" then .value |= an_id("inv"; "INV") else . end)),
      effective_tags: (.effective_tags | with_entries(
        (.value |= (need(["value", "inherited", "inherited_from"]) | .inherited_from |= a_path))
        | if .key == "varve.storage_id" then .value.value |= a_storage_id else . end))
    };

if $view == "removal" then
  need(["storage", "path_count", "inventory_count", "in_place_inventory_locations", "marker_path"])
  | (.storage.id | tostring) as $storage
  | .storage.inventory_id as $inventory
  | .storage |= (a_storage | .inventory_id |= an_id("inv"; "INV"))
  | .storage.inventory_use |= or_null(
      need(["location", "manifest_digest", "published_at", "put_in_use_at"])
      | .location |= (
          if . == "MANAGED" or . == "EXT" then error("varve returned \(.) itself as a location")
          elif (("inventories/" + $storage + "/" + ($inventory | tostring)) as $folder
                | spelled(place.home + "/" + $folder; ".varve-home/" + $folder)) then "MANAGED"
          elif spelled(place.ext; "ext") then "EXT"
          else . end)
      | .manifest_digest |= (never("DIGEST")
          | if type == "string" and test("\\Asha256:[0-9a-f]{64}\\z") then "DIGEST" else . end)
      | .published_at |= a_time
      | .put_in_use_at |= a_time
      | if has("space") then
          .space |= or_null(
            need(["available_bytes", "free_bytes", "measured_at", "total_bytes"])
            | .available_bytes |= (never("AVAILABLE") | if type == "number" and . == floor and . >= 0 then "AVAILABLE" else . end)
            | .free_bytes |= (never("FREE") | if type == "number" and . == floor and . >= 0 then "FREE" else . end)
            | .measured_at |= a_time
            | .total_bytes |= (never("TOTAL") | if type == "number" and . == floor and . >= 0 then "TOTAL" else . end))
        else . end)
  | .in_place_inventory_locations |= map(never("EXT") | if spelled(place.ext; "ext") then "EXT" else . end)
elif $view == "refresh" then
  need(["target", "registration", "source", "inventory_id", "observed_at", "updated_count", "unchanged_count", "unchanged"])
  | .target |= (need(["storage_id", "path"]) | .storage_id |= a_storage_id | .path |= a_path)
  | .registration |= or_null(a_registered_path)
  | .inventory_id |= an_id("inv"; "INV")
  | .observed_at |= a_time
  | .unchanged |= map(need(["path", "reason"]) | .path |= a_path)
elif $view == "observation" then
  need(["observation"])
  | .observation
  | or_null(an_observation)
elif $view == "inventories" then
  need(["items", "total", "next_cursor"])
  | .items |= map(an_inventory)
elif $view == "import" then
  need(["inventory", "created"])
  | .inventory |= an_inventory
elif $view == "found" then
  need(["items", "total"])
  | {total, items: (.items | map(a_found) | sort_by(.path))}
else
  error("views.jq: no view called \($view)")
end
