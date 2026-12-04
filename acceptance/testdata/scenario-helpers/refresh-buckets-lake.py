# Writes bucket.json, the objects that s3-bucket.py serves as the bucket
# example-lake of the bucket-refresh-* scenarios.
#
#   lake.py base                  the bucket the scenarios start from
#   lake.py put KEY SIZE CLASS    writes KEY, a minute newer than any
#                                 object put before it and newer than
#                                 every object of the base
#   lake.py delete KEY            deletes KEY
#   lake.py delete-prefix PREFIX  deletes every key that begins with PREFIX
#
# The base, each object a second newer than the one before it in key order:
#
#   top.txt                1 B   STANDARD
#   reg/x.txt              2 B   STANDARD
#   reg/mid/f-1/c.txt      5 B   STANDARD     sorts before reg/mid/f/
#   reg/mid/f.txt          3 B   STANDARD     so does this
#   reg/mid/f/a.txt        4 B   STANDARD
#   reg/mid/f/b.txt        8 B   GLACIER
#   reg/mid/f/e-0000 … e-1049    1,050 empty objects, so that `ls` of
#                                f/ has more than one page
#   reg/mid/f/sub/d.bin   16 B   STANDARD_IA
#   reg/mid/f0.txt         6 B   STANDARD     sorts after reg/mid/f/
import json
import sys


def base():
    names = ["top.txt", "reg/x.txt", "reg/mid/f-1/c.txt", "reg/mid/f.txt",
             "reg/mid/f/a.txt", "reg/mid/f/b.txt", "reg/mid/f/sub/d.bin",
             "reg/mid/f0.txt"]
    names += ["reg/mid/f/e-%04d" % i for i in range(1050)]
    sizes = {"top.txt": 1, "reg/x.txt": 2, "reg/mid/f-1/c.txt": 5,
             "reg/mid/f.txt": 3, "reg/mid/f/a.txt": 4, "reg/mid/f/b.txt": 8,
             "reg/mid/f/sub/d.bin": 16, "reg/mid/f0.txt": 6}
    classes = {"reg/mid/f/b.txt": "GLACIER", "reg/mid/f/sub/d.bin": "STANDARD_IA"}
    objects = {}
    for index, key in enumerate(sorted(names)):
        stamp = "2026-11-20T10:%02d:%02d.000Z" % (index // 60 % 60, index % 60)
        objects[key] = [sizes.get(key, 0), classes.get(key, "STANDARD"), stamp]
    return objects


step = sys.argv[1]
if step == "base":
    objects = base()
else:
    with open("bucket.json") as held:
        objects = json.load(held)
    if step == "put":
        key, size, storage_class = sys.argv[2], int(sys.argv[3]), sys.argv[4]
        minute = 1 + sum(1 for value in objects.values() if value[2].startswith("2026-11-21"))
        objects[key] = [size, storage_class, "2026-11-21T10:%02d:00.000Z" % minute]
    elif step == "delete":
        objects.pop(sys.argv[2])
    elif step == "delete-prefix":
        for key in [key for key in objects if key.startswith(sys.argv[2])]:
            objects.pop(key)
    else:
        sys.exit("lake.py: no such step: %s" % step)
with open("bucket.json", "w") as held:
    json.dump(objects, held)
