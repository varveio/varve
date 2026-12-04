# Reads what varve printed and writes the registered path of lab as LAB, of
# other as OTHER and of Varve's home as HOME: work:<…>/lab becomes work:LAB.
# It replaces those exact paths after that exact slug and no other, so a
# path under some other folder called lab is left as it is and matches
# nothing the scenario expects. And it stops there and then when varve
# printed one of the words itself after the slug, as in work:LAB: the
# rewriting is then one to one, and a line reads work:LAB only if varve
# printed the path that place.json holds. The scenario's patterns say what
# may stand on either side of an address.
$place[0] as $p
| [["lab", "LAB"], ["other", "OTHER"], ["home", "HOME"]] as $folders
| (reduce $folders[] as [$key, $word] (.; split($slug + ":" + $p[$key]) | join("\n"))) as $rest
| if any($folders[]; . as [$key, $word] | $rest | contains($slug + ":" + $word))
  then "varve printed \($slug):LAB, \($slug):OTHER or \($slug):HOME itself: \(.)\n" | halt_error
  else . end
| reduce $folders[] as [$key, $word] (.;
    split($slug + ":" + $p[$key]) | join($slug + ":" + $word))
