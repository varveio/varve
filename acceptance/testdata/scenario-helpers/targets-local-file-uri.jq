# The file:// URI of the absolute path $path, escaped as varve escapes it
# (Go's url.URL): each component percent-encoded, except for the
# characters a path may carry as they are, $ & + , : ; = and @.
"file://"
+ ($path
  | split("/")
  | map(@uri)
  | join("/")
  | gsub("%(?<c>24|26|2B|2C|3A|3B|3D|40)"; {"24": "$", "26": "&", "2B": "+", "2C": ",", "3A": ":", "3B": ";", "3D": "=", "40": "@"}[.c]))
