# The group of one tag key as `find --group-by KEY -o json` answered it:
# the rule, each storage with its rule and its price line, sorted, and each value
# that is not null, in the order of the values, with its paths, files,
# size, cost (the amount, and what has no price by its count and by its
# bytes) and the count of paths whose cost is not known. A member that
# is missing stops the scenario here.
def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

need(["groups"]) | .groups | need([$key]) | .[$key]
| need(["basis", "storages", "values"])
| [.basis,
   ([.storages[] | need(["basis", "pricing"])
     | [.basis, (.pricing | if . == null then null else
          need(["service", "region", "currency", "price_basis"])
          | [.service, .region, .currency] end)]] | sort),
   ([.values[] | need(["value", "path_count", "file_count", "size_bytes", "estimated_storage_cost", "cost_unknown_count"])
     | select(.value != null)
     | [.value, .path_count, .file_count, .size_bytes,
        (.estimated_storage_cost | if . == null then null else
           need(["monthly_usd", "unpriced_objects", "unpriced_bytes", "price_basis"])
           | [.monthly_usd, .unpriced_objects, .unpriced_bytes] end),
        .cost_unknown_count]] | sort)]
