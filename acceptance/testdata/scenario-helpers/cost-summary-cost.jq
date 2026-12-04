# What a `du -o json` of the Bucket answered about cost: the price line,
# and the cost of the prefix, of each child and of each storage class,
# with the files and the size it is the cost of. The day of the price
# table is checked for its form, and the basis of the price line is its
# last value. A member that is missing stops the scenario here.
def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

def cost: need(["monthly_usd", "billable_bytes", "unpriced_objects", "unpriced_bytes", "price_basis"]);
def row:
  need(["path", "subtree", "estimated_storage_cost", "children"])
  | {path, files: .subtree.file_count, size: .subtree.size_bytes,
     cost: (.estimated_storage_cost | cost), children: [.children[] | row]};

need(["path", "pricing", "subtree", "estimated_storage_cost", "children", "classes"])
| {pricing: (.pricing | if . == null then null else
              need(["service", "region", "dimensions", "currency", "rates_as_of", "price_basis"])
              | [.service, .region, .dimensions, .currency,
                 (.rates_as_of | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}$")), .price_basis] end),
   path, files: .subtree.file_count, size: .subtree.size_bytes,
   cost: (.estimated_storage_cost | cost),
   children: [.children[] | row],
   classes: [.classes[] | need(["storage_class", "subtree", "estimated_storage_cost"])
             | {storage_class, files: .subtree.file_count, size: .subtree.size_bytes,
                cost: (.estimated_storage_cost | cost)}]}
