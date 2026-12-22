#!/usr/bin/env bash
# Tests acceptance-shards.sh: for every shard count the matrix uses, its
# shards select each scenario of acceptance/scenarios once and nothing
# else; and the script refuses what would select nothing.
set -euo pipefail
export LC_ALL=C
here=$(cd -- "$(dirname -- "$0")" && pwd)
script=$here/acceptance-shards.sh
all=$("$here/acceptance-systems.sh" push)

fail() {
    echo "acceptance-shards: $*" >&2
    exit 1
}

# check SCRIPT COUNT: the COUNT shards of SCRIPT's scenarios are disjoint
# and together select exactly the scenarios there are. Each name is matched
# against the subtest part of each shard's -run expression, as go test
# matches TestScenarios/<name>.
check() {
    local script=$1 count=$2 dir shard run runs=() names name hits want got
    dir=$(cd -- "$(dirname -- "$script")/../../acceptance/scenarios" && pwd)
    want=$(cd -- "$dir" && printf '%s\n' *.txtar | sed 's/\.txtar$//' | sort)
    got=
    for ((shard = 1; shard <= count; shard++)); do
        run=$("$script" run "$shard" "$count")
        names=$("$script" names "$shard" "$count")
        [[ $run =~ ^\^TestScenarios\$/\^\(([a-z0-9-]+)(\|[a-z0-9-]+)*\)\$$ ]] ||
            fail "shard $shard of $count: $run is not one anchored list of names"
        [[ $run == "^TestScenarios\$/^(${names//$'\n'/|})\$" ]] ||
            fail "shard $shard of $count: the expression does not list the names the shard holds"
        got+=${got:+$'\n'}$names
        runs+=("${run#*/}")
    done
    got=$(sort <<< "$got")
    [[ $got == "$want" ]] ||
        fail "the $count shards do not hold each scenario once: $(diff <(echo "$want") <(echo "$got") || true)"

    while IFS= read -r name; do
        hits=0
        for run in "${runs[@]}"; do
            if [[ $name =~ $run ]]; then hits=$((hits + 1)); fi
        done
        ((hits == 1)) || fail "$name is selected by $hits of the $count shards"
    done <<< "$want"
}

# Every shard count the matrix uses, each shard once in its system.
matrix=$("$script" matrix "$all")
jq -e --argjson all "$all" '.include | (map(.os) | unique) == ($all | unique)
    and all(.shards >= 1)
    and (group_by(.os) | all((map(.shard) | sort) == [range(1; .[0].shards + 1)] and (map(.shards) | unique | length) == 1))' \
    <<< "$matrix" > /dev/null || fail "the matrix does not give each system its shards once: $matrix"
[[ $("$script" matrix '["ubuntu-latest"]') == '{"include":[{"os":"ubuntu-latest","shard":1,"shards":1}]}' ]] ||
    fail "a pull request's Linux run is not one job"
for count in $(jq -r '.include | map(.shards) | unique | .[]' <<< "$matrix"); do
    check "$script" "$count"
done

# A scratch tree, with the script copied where it finds the scenarios.
repo=$(mktemp -d)
trap 'rm -rf -- "$repo"' EXIT
mkdir -p "$repo/scripts/ci" "$repo/acceptance/scenarios"
cp -- "$script" "$repo/scripts/ci/"
scratch=$repo/scripts/ci/acceptance-shards.sh

refuses() {
    if "$scratch" "$@" > /dev/null 2>&1; then
        fail "$* passed: $("$scratch" "$@")"
    fi
}

refuses run 1 1
# One name begins another, and one sorts before another bytewise alone.
touch "$repo"/acceptance/scenarios/{du,du-x,du2,b-1,b9}.txtar
for count in 1 2 3 5; do
    check "$scratch" "$count"
done
[[ $("$scratch" names 1 2) == $'b-1\ndu\ndu2' ]] || fail "the shards are not taken in bytewise order"
refuses run 6 6
refuses run 0 3
refuses run 4 3
refuses run 1 0
refuses run x 3
refuses names 1
refuses matrix '[]'
refuses matrix '["solaris-latest"]'
refuses matrix 'ubuntu-latest'
touch "$repo/acceptance/scenarios/a.b.txtar"
refuses run 1 1
echo "acceptance-shards: ok"
