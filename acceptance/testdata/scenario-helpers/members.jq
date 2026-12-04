# Writes the members named after --args, in that order, as one array. A
# name may lead into an object with dots, as path.observation. A member
# that is not there stops the scenario here: jq reads a missing member as
# null, and null is often the value expected.
def at($name):
  reduce ($name | split(".") | .[]) as $step (.;
    if type == "object" and has($step) then .[$step]
    else error("the member \($name) is missing") end);

. as $it
| [$ARGS.positional[] as $name | $it | at($name)]
