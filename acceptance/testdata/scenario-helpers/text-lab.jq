# Reads what varve printed and writes the registered path of lab, which
# lab-path.txt holds, as LAB: work:<…>/lab/atlas becomes work:LAB/atlas. It
# replaces that exact path and no other, so a path under some other folder
# called lab is left as it is and matches nothing the scenario expects. And
# it stops there and then when varve printed work:LAB itself: the rewriting
# is then one to one, and a line reads work:LAB/atlas only if varve printed
# the path that lab-path.txt holds. The scenario's patterns say what may
# stand on either side of an address.
($lab | sub("[\r\n]+$"; "")) as $path
| split("work:" + $path)
| map(if contains("work:LAB") then "varve printed work:LAB itself: \(.)\n" | halt_error else . end)
| join("work:LAB")
