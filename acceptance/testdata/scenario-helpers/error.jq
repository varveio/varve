# Reads a failure as the one object the contract gives it, and writes its
# code and then the details named after --args. Output that is not that
# object, or that lacks a member asked for, stops the scenario here.
def need($names):
  . as $it
  | if type != "object" then error("expected an object, got \(tojson)") else . end
  | reduce $names[] as $name (.;
      if $it | has($name) then . else error("the member \($name) is missing from \($it | tojson)") end);

need(["error"])
| .error
| need(["code", "message", "details", "request_id"])
| . as $failure
| [$failure.code] + [$ARGS.positional[] as $name | $failure.details | need([$name]) | .[$name]]
