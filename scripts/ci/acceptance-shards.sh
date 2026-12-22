#!/usr/bin/env bash
# Splits the acceptance scenarios between the jobs of one system.
#
#   acceptance-shards.sh matrix SYSTEMS
#   acceptance-shards.sh names SHARD SHARDS
#   acceptance-shards.sh run SHARD SHARDS
#
# matrix prints the acceptance job matrix for SYSTEMS, the JSON array
# acceptance-systems.sh prints: one job for each shard of each system, three
# shards on macOS and Windows and one on Linux. names prints the scenarios of
# shard SHARD of SHARDS, one to a line: the names of the files
# acceptance/scenarios/*.txtar without .txtar, sorted bytewise, the i-th
# from 0 in shard i % SHARDS + 1. run prints the go test -run expression
# that selects those scenarios and no other test, with each name anchored,
# so that one name never selects another it begins.
#
# go test passes a -run that selects nothing. So a shard that holds no
# scenario fails the script, as do an argument out of range, an unknown
# system and a name that is not only lowercase letters, digits and '-'.
set -euo pipefail
export LC_ALL=C

fail() {
    echo "acceptance-shards: $*" >&2
    exit 1
}

# shards SYSTEM: how many shards the system's scenarios run in.
shards() {
    case $1 in
    ubuntu-*) echo 1 ;;
    macos-* | windows-*) echo 3 ;;
    *) fail "no shard count for the system $1" ;;
    esac
}

# names SHARD SHARDS: the scenarios of the shard, one to a line. It keeps to
# Bash 3, the one macOS ships.
names() {
    local shard=$1 count=$2 dir files file all name i=0 found=0
    [[ $count =~ ^[1-9][0-9]*$ ]] || fail "the shard count $count is not a positive number"
    [[ $shard =~ ^[1-9][0-9]*$ ]] && ((shard <= count)) || fail "there is no shard $shard of $count"
    dir=$(cd -- "$(dirname -- "$0")/../../acceptance/scenarios" && pwd)
    files=("$dir"/*.txtar)
    [[ -e ${files[0]} ]] || fail "$dir holds no scenario"
    all=
    for file in "${files[@]}"; do
        name=${file##*/}
        name=${name%.txtar}
        [[ $name =~ ^[a-z0-9-]+$ ]] || fail "the scenario name $name is not only lowercase letters, digits and '-'"
        all+=${all:+$'\n'}$name
    done
    all=$(sort <<< "$all")
    while IFS= read -r name; do
        if ((i % count + 1 == shard)); then
            echo "$name"
            found=$((found + 1))
        fi
        i=$((i + 1))
    done <<< "$all"
    ((found > 0)) || fail "shard $shard of $count holds none of the $i scenarios in $dir"
}

case ${1-} in
matrix)
    (($# == 2)) || fail "usage: acceptance-shards.sh matrix SYSTEMS"
    systems=$(jq -r 'if type == "array" and length > 0 and all(type == "string") then .[] else error("not a list of systems") end' <<< "$2") ||
        fail "SYSTEMS is not a JSON list of systems: $2"
    include='[]'
    while IFS= read -r system; do
        count=$(shards "$system")
        include=$(jq -c --arg os "$system" --argjson shards "$count" \
            '. + [range(1; $shards + 1) | {os: $os, shard: ., shards: $shards}]' <<< "$include")
    done <<< "$systems"
    jq -c '{include: .}' <<< "$include"
    ;;
names)
    (($# == 3)) || fail "usage: acceptance-shards.sh names SHARD SHARDS"
    names "$2" "$3"
    ;;
run)
    (($# == 3)) || fail "usage: acceptance-shards.sh run SHARD SHARDS"
    list=$(names "$2" "$3")
    echo "^TestScenarios\$/^(${list//$'\n'/|})\$"
    ;;
*)
    fail "usage: acceptance-shards.sh matrix SYSTEMS | names SHARD SHARDS | run SHARD SHARDS"
    ;;
esac
