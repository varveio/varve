# call.sh METHOD ROUTE [HEADER|-|--no-token] [BODY-FILE] [CONTENT-TYPE]
# Asks the server with its token, writes the body it answers to body.json
# and prints the status.
set -eu
method=$1
route=$2
header=${3:--}
body=${4:-}
kind=${5:-application/json}
url="http://127.0.0.1:$PORT/api/v1$route"
set -- -s --noproxy 127.0.0.1 -o body.json -w '%{http_code}' -X "$method"
if [ "$header" != --no-token ]; then
	token=$(cat "$VARVE_HOME/serve-token")
	set -- "$@" -H "Authorization: Bearer $token"
	if [ "$header" = - ]; then
		header='X-Scenario: http'
	fi
	set -- "$@" -H "$header"
fi
if [ -n "$body" ]; then
	set -- "$@" -H "Content-Type: $kind" --data-binary "@$body"
fi

# Let sh print the newline so native Windows curl cannot translate it to CRLF.
status=$(curl "$@" "$url")
printf '%s\n' "$status"
