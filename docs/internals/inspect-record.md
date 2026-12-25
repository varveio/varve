# Inspect a registration in SQLite

Use the saved S3 fixture to trace a registration from the CLI to its storage, metadata
and observation rows. This exercise needs no provider credentials. Use a disposable
record so the observed IDs and row counts belong to this run.

For the constraints behind the rows, see [SQLite record invariants](record.md).

## 1. Make a scratch record

Run these commands from the repository root in a shell with Go and Python 3. Use a
Python build with SQLite 3.37 or newer for the strict tables. Build the CLI from the
same checkout as the migration you are reading.

```sh
scratch=$(mktemp -d)
export VARVE_HOME="$scratch/record"
unset VARVE_ENDPOINT
go build -o "$scratch/varve" ./cmd/varve
cp -R internal/swathtest/testdata/s3-classes "$scratch/listing"
```

## 2. Create the rows through the CLI

Add the fixture's Bucket and import the listing's folder. The import keeps its own copy in the
record. Registration reads the selected inventory for the prefix.

A repeat against an existing registration exercises a different observation path.

```sh
"$scratch/varve" storage add s3://fixture-bucket --s3-region us-east-1 --anonymous --slug sample
"$scratch/varve" inventory import sample "$scratch/listing"
"$scratch/varve" register sample:mixed/ --tag team=lab --attr-json copies=2
```

## 3. Follow the keys

Open the database read-only. Joining the registration to its storage finds the slug.
Joining the observation's inventory ID to the inventory row identifies the source of
its figures.

The tag and attribute need both the registration's storage and its path.

```sh
python3 - "$VARVE_HOME/db/varve.db" <<'PY'
from pathlib import Path
import sqlite3
import sys

db = sqlite3.connect(Path(sys.argv[1]).as_uri() + "?mode=ro", uri=True)
query = """
    SELECT s.slug, p.path, p.subtree_file_count, i.ownership,
           t.value, a.value_json
    FROM paths AS p
    JOIN storage_resources AS s USING (storage_pk)
    JOIN inventories AS i ON i.id = p.observation_inventory_id
    JOIN path_tags AS t USING (storage_pk, path)
    JOIN path_attributes AS a USING (storage_pk, path)
    WHERE p.path = 'mixed/' AND t.key = 'team' AND a.key = 'copies'
"""
print(db.execute(query).fetchone())
PY
```

## Check it worked

The row is `('sample', 'mixed/', 3, 'received', 'lab', '2')`. `received` says
that the files are Varve's copy. The final value is
serialized JSON text. A JSON number and a JSON string containing the same digits have
different stored representations.

The storage also has a root registration with an empty path. It has no machine because
it is a Bucket. Compare the inventory ID in the storage selection with the source ID in
the observation.

They agree immediately after this import, but deleting or changing a selection can
leave the observation naming an older source. For rejected writes, the
[schema tests](../../internal/sqlite/schema_baseline_test.go) insert invalid counters
and nonscalar attributes into a fresh database.

## Read a stored profile

Count the Bucket's inventory to store figures for the root and `mixed/`.
The profile, layouts and rules columns hold a format byte and then JSON,
usually zstd-compressed, so SQLite alone cannot show them.
[Stored totals](record.md#stored-totals) describes the format.

```sh
"$scratch/varve" inventory analyze sample
```

Save a decoder in the scratch folder. Run it from the repository root so that Go finds
the zstd package in this module.

```sh
cat > "$scratch/storedjson.go" <<'GO'
// Command storedjson prints the JSON of a stored value read from stdin.
package main

import (
	"io"
	"log"
	"os"

	"github.com/klauspost/compress/zstd"
)

func main() {
	stored, err := io.ReadAll(os.Stdin)
	if err != nil || len(stored) < 2 {
		log.Fatal("no stored value")
	}
	value := stored[1:]
	if stored[0] == 0x01 {
		decoder, _ := zstd.NewReader(nil)
		value, err = decoder.DecodeAll(value, nil)
	} else if stored[0] != 0x00 {
		log.Fatalf("unknown format %#02x", stored[0])
	}
	if err != nil {
		log.Fatal(err)
	}
	os.Stdout.Write(value)
}
GO
python3 - "$VARVE_HOME/db/varve.db" <<'PY' | go run "$scratch/storedjson.go"
from pathlib import Path
import sqlite3
import sys

db = sqlite3.connect(Path(sys.argv[1]).as_uri() + "?mode=ro", uri=True)
query = "SELECT profile FROM path_profiles WHERE path = 'mixed/'"
sys.stdout.buffer.write(db.execute(query).fetchone()[0])
PY
```

The output is the profile of `mixed/` as one JSON object. Its `total` holds 3 files
and 1053 bytes. Select `patterns` in place of `profile` for the summary of its patterns.
