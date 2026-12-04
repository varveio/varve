# Counts the rows a query returned by where they are: Varve's home itself,
# the database folder inside it (the row tagged varve.contents=database),
# and rows that are neither the home nor under it.
$place[0].home as $home
| if has("items") then .items else error("items is missing") end
| map(if has("path") and has("tags") then . else error("a row lacks its path or its tags") end)
| {
    home_rows: (map(select(.path == $home)) | length),
    database_rows: (map(select((.path | startswith($home + "/")) and .tags["varve.contents"] == "database")) | length),
    rows_elsewhere: (map(select(.path != $home and (.path | startswith($home + "/") | not))) | length)
  }
