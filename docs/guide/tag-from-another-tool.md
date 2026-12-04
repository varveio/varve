# Set tags from another tool

Use each Git checkout's `origin` to set its owner tag.

## Before you begin

Choose a folder of Git checkouts on a disk you have already added. Use it
in place of `lab/runs`.

For the example, use an empty folder and a [practice record](../concepts/record.md#example).
Create two local checkouts and set their remote addresses.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
git init -q lab/runs/42
git -C lab/runs/42 remote add origin https://github.com/dana/atlas.git
git init -q lab/runs/43
git -C lab/runs/43 remote add origin git@github.com:lee/atlas.git
varve storage add lab --slug work
```

## 1. Tag the checkouts

The loop finds checkouts under `lab/runs` and skips those without a GitHub
`origin` in either form shown above. Varve registers new matches and
replaces any existing `owner` tag on each matching checkout.

<!-- example: continue -->
```console
$ find ./lab/runs -name .git -prune -exec sh -c ' \
  for gitdir do \
    checkout=${gitdir%/.git}; \
    url=$(git -C "$checkout" config --local --get remote.origin.url 2>/dev/null) || continue; \
    case "$url" in \
      https://github.com/*/*) repo=${url#https://github.com/} ;; \
      git@github.com:*/*) repo=${url#git@github.com:} ;; \
      *) continue ;; \
    esac; \
    varve tag "$checkout" "owner=${repo%%/*}" >/dev/null || exit 1; \
  done' sh {} +
```

## Check it worked

In the example, Dana and Lee each have one registered checkout.

<!-- example: continue -->
```console
$ varve tag --list owner
VALUE  PATHS
dana       1
lee        1
```

## Next

[Total sizes by owner](total-by-owner.md)
