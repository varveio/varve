# Where things are, from what where.sh printed: the mount point, and the
# registered paths of the folders the scenario uses. Varve's home is the
# folder .varve-home beside them, and ext is where the scenario keeps a
# listing that no record owns.
def line: sub("[\r\n]+$"; "");

def under($name):
  ($inside | line) as $way
  | if $way == "" then $name else $way + "/" + $name end;

{
  mount: ($mount | line),
  lab: under("lab"),
  other: under("other"),
  home: under(".varve-home"),
  ext: under("ext"),
  mac: $mac
}
