# What a `summary -o json` answered, as the scenario built the bucket: the
# path, the coverage, every measure, the rows with their group, fields and
# examples, what is outside them, the descriptors, the folders and the
# largest files. Its `ids` say whether the answer names the scenario's own
# Bucket ($storage, what `storage show` printed), the inventory that
# Bucket has in use ($list, what `inventory list` printed) and the time
# that inventory's listing ended: each has to be the record's value, and
# of the right form. `made` says whether the answer names the way its rows
# were made, a name that is the build's, and how many patterns were found
# in the names the rows were learned from, which the scenario's keys
# decide. `uncovered_branches` is each folder the rows say little of: its
# name, what it holds, the bytes of it that the rows hold, and the bytes
# of it that no row holds.
# A row's `combinations` are how many of its fields' values it has, and how
# many are possible.
# A field is its whole profile: its place, key and kind; its two ends,
# whether every number between them was seen, how many were not and the first
# of those; how many values, counted or past counting, and how many numbers
# they spell where that is fewer; the earlier field it is spelled
# as; the short codes; the width and whether it reads as a time; and the
# values that the most files have, each with its files. A member that is
# missing stops the scenario here, and so does one the contract does not
# have.
def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | if (keys - $names) != [] then error("unknown members \(keys - $names | tojson) in \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

def measure: need(["file_count", "size_bytes", "allocated_bytes", "unsized_files", "unmeasured_entries"]) | [.file_count, .size_bytes, .allocated_bytes];
def file: need(["path", "size_bytes", "allocated_bytes"]) | [.path, .size_bytes, .allocated_bytes];
def group:
  if type == "number" and . == floor and . >= 1 and . <= 15 then . else error("the group \(tojson) is not a whole number from 1 to 15") end;
def field:
  need(["placeholder", "name", "type", "min", "max", "values", "same_as_field", "distinct",
        "distinct_more_than", "distinct_numbers", "range_status", "missing_count", "missing_examples", "fixed_width", "calendar_timestamp", "top_values"])
  | {field: [.placeholder, .name, .type],
     range: [.min, .max, .range_status, .missing_count, .missing_examples],
     distinct: [.distinct, .distinct_more_than, .distinct_numbers],
     same_as_field, values,
     width: [.fixed_width, .calendar_timestamp],
     top: [.top_values[] | need(["value", "file_count"]) | [.value, .file_count]]};

need(["storage_id", "path", "inventory_id", "observed_at", "current_through", "coverage", "subtree", "direct", "algorithm_version",
      "sampled_file_count", "candidate_count", "caps", "abstained", "rows", "covered", "outside",
      "outside_unnamed_count", "outside_folder_marker_count", "outside_skipped_count", "outside_examples", "descriptors", "descriptor_files",
      "immediate_folders", "uncovered_branches", "next_folder", "largest_files"])
| {ids: [(.storage_id | test("^bk_[0-9a-v]{20}$")) and .storage_id == $storage[0].id,
         (.inventory_id | test("^inv_[0-9a-v]{20}$")) and .inventory_id == $storage[0].inventory_id
           and .inventory_id == $list[0].items[0].id,
         (.observed_at | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\\.[0-9]{9}Z$"))
           and .observed_at == $list[0].items[0].result.listing_finished_at
           and .current_through == .observed_at],
   made: [(.algorithm_version | type == "string" and length > 0), .candidate_count],
   path, coverage, sampled_file_count, caps, abstained,
   subtree: (.subtree | measure), covered: (.covered | measure), outside: (.outside | measure),
   outside_unnamed_count, outside_folder_marker_count, outside_skipped_count, next_folder,
   rows: [.rows[] | need(["pattern", "group", "matched", "combination_count", "possible_combination_count", "fields", "examples"])
          | {pattern, group: (.group | group), matched: (.matched | measure), combinations: [.combination_count, .possible_combination_count], examples,
             fields: [.fields[] | field]}],
   outside_examples: [.outside_examples[] | file],
   descriptors: (.descriptors | measure),
   descriptor_files: [.descriptor_files[] | need(["name", "nearest", "matched"])
                      | [.name, .nearest, (.matched | measure)]],
   immediate_folders: [.immediate_folders[] | need(["name", "subtree", "pattern_confirmed"])
                       | [.name, (.subtree | measure), .pattern_confirmed]],
   uncovered_branches: [.uncovered_branches[]
                        | need(["name", "subtree", "covered", "unexplained_bytes"])
                        | [.name, (.subtree | measure), (.covered | measure), .unexplained_bytes]],
   largest_files: [.largest_files[] | file]}
