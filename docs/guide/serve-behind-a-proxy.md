# Serve the browser behind a proxy

Publish a read-only record in the browser at an address of your own, such as `https://varve.example.com/demo/`.

## Before you begin

Have a record you are willing to show, and a reverse proxy or load balancer that ends TLS.
Varve serves plain HTTP and never reads forwarded headers.
To see what a read-only server shows and leaves out, read [Open the browser](open-the-browser.md#show-a-record-without-letting-it-be-changed).

To try the example, use a fresh [practice record](../concepts/record.md#example) and have `curl` ready.
The setup adds `archive` to that record and makes a private folder for the server's messages.

<!-- example: seed=empty -->
```sh
(umask 077; mkdir ui-launch)
varve storage add s3://example-archive --s3-region eu-west-1 --slug archive
```

## 1. Start Varve for the public address

Start the server with the host name your visitors use and the path you serve it under.

- With `--insecure-no-auth`, anyone who can reach the proxy can read everything the record holds.
- `--read-only` refuses every edit and reads no storage, so a visitor costs the Bucket's owner nothing.
- `--base-path` makes Varve answer only under `/demo`. Leave it out to serve at the root of a host.

<!-- example: continue -->
```console
$ varve ui --read-only --insecure-no-auth --no-open --listen 127.0.0.1:0 --allowed-host varve.example.com --base-path /demo 2>ui-launch/url & ui=$!
$ until grep -q '^http://' ui-launch/url || ! kill -0 "$ui" 2>/dev/null; do sleep 0.1; done
$ grep -m 1 '^http://' ui-launch/url
http://varve.example.com:…/demo/
```

The printed address names the port Varve listens on. Your visitors use the proxy's address.

## 2. Pass the path through the proxy

Forward `/demo` and everything under it to Varve without removing the prefix, and keep the `Host` header.
Varve redirects `/demo` to `/demo/` and answers 404 outside the prefix.

### nginx

With nginx on the same machine, forward to the loopback port:

```nginx
location /demo {
    proxy_pass http://127.0.0.1:7400;
    proxy_set_header Host $http_host;
}
```

- A `proxy_pass` without a path keeps the prefix.
- `location /demo`, without a trailing slash, also forwards `/demo` itself. With `location /demo/`, nginx would answer that address with a redirect of its own.
- `$http_host` is the `Host` the browser sent, port included, which Varve compares with the page's origin. `$host` drops the port.

If nginx listens on another port than 80 or 443, allow the name with that port, such as `--allowed-host varve.example.com:8443`.

### Cloud Run behind a Google load balancer

The container must listen on every interface.
Varve accepts such an address only with `--read-only` and `--allowed-host`, and then answers for the allowed names alone:

```text
varve ui --read-only --insecure-no-auth --no-open \
  --listen 0.0.0.0:8080 --allowed-host varve.example.com --base-path /demo
```

- In the load balancer's URL map, send both `/demo` and `/demo/*` on your host to the service, with no path rewrite. The load balancer forwards the `Host` it received.
- Set the service's ingress to `internal-and-cloud-load-balancing`, so its `run.app` address cannot be used to go round the load balancer.
- Leave end-to-end HTTP/2 off. Varve speaks HTTP/1.1 to the proxy in front.
- Put the home in the image and set `VARVE_HOME` to it: `db/varve.db` and the `inventories` folder, made by the same release.
- Where the home's folder cannot be written, the image must also hold `db/varve.db-wal` and `db/varve.db-shm`. Varve cannot create them there and refuses to start without them.

## 3. Point the health check at Varve

Use `/demo/ui/health` for a startup or liveness probe.
It needs no session, reads nothing of the record, and answers whatever `Host` the probe sends.

<!-- example: continue -->
```console
$ port=$(sed -n 's|^http://varve.example.com:\([0-9]*\)/demo/$|\1|p' ui-launch/url)
$ curl -s "http://127.0.0.1:${port:?no port}/demo/ui/health"
{"status":"ok"}
```

## Check it worked

Ask for a page as the proxy would, with the public host name. Varve answers under the prefix and nowhere else.

<!-- example: continue -->
```console
$ curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: varve.example.com' "http://127.0.0.1:$port/demo/"
200
$ curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: varve.example.com' "http://127.0.0.1:$port/"
404
$ curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: other.example.com' "http://127.0.0.1:$port/demo/"
403
```

Then open the public address in a browser, follow a link and reload the page.

When you finish the example, interrupt the server and wait for it to exit.

<!-- example: continue -->
```console
$ kill -INT "$ui" && wait "$ui"
```

## Next

- Give each deployment that needs sign-in its own host name. Paths on one host share the browser's storage.
- Limit request rates and add HTTPS-only headers at the proxy.
- For the exact rules of the address, the `Host` check and the base path, see [the rules of `varve ui`](../../api/v1/spec/cli/commands/ui.md).
