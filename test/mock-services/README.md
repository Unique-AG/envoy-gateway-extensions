# mock-services

One Go binary, `mock-services`, that stands in for the backends, the identity provider and the API key validator
in gateway tests. It also provisions a real identity provider for the sandbox. The dev sandbox deploys it.

- `MOCK_ROLE` chooses the role.
- The image is built from `Dockerfile`, with this directory as the build context.
- It is a multi-platform image. The binary is cross-compiled on the build platform, and the base images are pinned to
  multi-platform index digests.

Every setting that depends on the deployment comes from a `MOCK_` variable. The binary checks them at start. It exits
with a message that names a missing or malformed variable. The sandbox chart sets them.

| Variable | Default | Meaning |
| --- | --- | --- |
| `MOCK_ROLE` | none, required | `backend`, `idp`, `api-key-validator`, `webclient`, `guide`, `hostproxy` or `idp-setup` |
| `MOCK_PORT` | 8080 (backend, idp), 8088 (api-key-validator) | listen port |
| `MOCK_INSTANCE` | hostname | name reported by the backend in its answers (use the pod name) |
| `MOCK_UPLOAD_LIMIT` | 536870912 | largest `PUT /upload` body in bytes (backend) |
| `MOCK_IDLE_TIMEOUT` | `0s` (none) | keep-alive of the backend, a Go duration such as `75s`: a request on a connection idle for longer gets a TCP reset and is not handled; the connection is not closed before, so a client cannot see the expiry coming |
| `MOCK_ROUTE_PREFIXES` | none | comma-separated path prefixes the gateway routes keep, such as `/public,/scoped`; the backend answers under each as under `/` |
| `MOCK_IDP_ISSUER` | none, required (idp) | `iss` claim and discovery base, an `http(s)` URL without trailing slash; the `unknown-issuer` token uses the same URL with the first host label replaced by `unknown-issuer` |
| `MOCK_IDP_PROJECT_ID` | none, required (idp) | project of the roles claim and the `aud` claim |
| `MOCK_WEB_CONFIG_DIR` | none, required (webclient) | directory with one file per published identity provider setting (`issuer`, `clientId`, `scope`), read on every request; the sandbox mounts the ConfigMap the setup run fills |
| `MOCK_WEB_SERVICES_ORIGIN` | none, required (webclient) | `https` origin of the gateway host the page calls with its token, such as `https://api.example.test:8443` |
| `MOCK_GUIDE_CONFIG` | none, required (guide) | one JSON document with the settings of the page: the identity provider (`mock` or `zitadel`), the gateway and CNI modules, the origins of the four test hosts, the optional metrics and Tilt URLs and, for Zitadel, the sign-in path and the dummy test user; an unknown field is an error (`Config` in `internal/guide`) |
| `MOCK_PROXY_TARGET` | none, required (hostproxy) | `http` upstream URL without path, such as `http://login.example.test:3000` |
| `MOCK_WEB_PATH` | `/sandbox-client` | route prefix the page is served under, no trailing slash |
| `MOCK_SETUP_CONFIG` | none, required (idp-setup) | path of the JSON file that says what to provision and where to publish it ([idp-setup](#idp-setup)) |

Every serving role also answers `GET /healthz`. After SIGTERM the server keeps answering for 3 s before it closes its listener. So a gateway that still has the pod in
its targets does not hit a refused connection during a drain or a deploy. It then exits once the requests in flight
have finished, after at most 5 s more.

## Image

Publishing the image to `ghcr.io/unique-ag/mock-services` is off: the job in `.github/workflows/mock-services.yaml` is
disabled in the file itself, and enabling it takes a commit. Once enabled, it runs on pushes to `main`:

- It pushes one multi-platform image; the Go binary is cross-compiled without emulation.
- It tags the image with a timestamp and the commit.
- It attaches provenance and an SPDX SBOM as signed attestations to the digest of the multi-platform index.

`make image/meta`
prints the image name, platforms and registry the workflow uses (`IMAGE_REGISTRY`, `MOCK_SERVICES_IMAGE` and
`IMAGE_PLATFORMS`).

## backend

All endpoints answer the same under `/` and under each prefix of `MOCK_ROUTE_PREFIXES`.
Header names are Go's canonical form (`X-User-Id`), `Host` included.

| Endpoint | Behaviour |
| --- | --- |
| any method `/echo/*` | JSON `method`, `path`, `rawQuery`, `headers` (name to values), `remoteAddr`, `instance`, `body` (up to 1 MiB). `?status=` (200 to 599) sets the status, each `?set-header=Name:Value` adds a response header |
| `POST /graphql` | `{ me { userId companyId roles } }` answered from `x-user-id`, `x-company-id`, `x-user-roles` (split on commas, `[]` when absent). The GraphQL endpoint is a stub, not a conforming server: it answers only the `me` query and the identity subscription (no parsing, validation or introspection), because the gateway tests do not inspect the GraphQL body |
| `GET /graphql` with Upgrade | graphql-transport-ws (subprotocol required, else close 4406). `connection_ack` carries `{headers, rawQuery, instance, remoteAddr}` of the upgrade request. `subscribe` streams one `next` per second with `{data: {me: {...}, seq: N}}`, then `complete`; `variables.count` sets the number of events (default 5, 0 = until the client completes). `ping` is answered with `pong` |
| `GET /ws/echo` | WebSocket echo; the first message is JSON `{headers, rawQuery, path, remoteAddr, instance}` of the upgrade request |
| `GET /sse?events=&gap=` | `events` events (1 to 100000, default 5) with `gap` seconds (default 1) between them, `data: {"seq":n,"instance":"...","remoteAddr":"..."}`, each flushed, with `X-Accel-Buffering: no` as streaming services behind an nginx-based gateway send it (nginx-based gateways buffer an event stream otherwise); `remoteAddr` is the peer address, which names the gateway pod carrying the stream |
| `GET /slow?seconds=` | 200 after the given time (up to 3600) |
| `PUT /upload` | 200 `{"bytes":N}`; 413 above `MOCK_UPLOAD_LIMIT` (the body is read to the end either way) |
| `GET /metrics` | 200 `sandbox-backend-metrics-reached`: reaching it means the gateway's block route failed |
| `GET /probe` | 200 |
| gRPC `grpc.health.v1.Health/Check` | `SERVING`, over HTTP/2 without TLS on the same port; each `x-` header of the call comes back as the response header `echo-<name>`, so a test sees the identity the gateway added |

## idp

Run a single replica: the signing key is generated at start, so tokens do not survive a restart.
Like a Zitadel instance chosen by host, the key set answers only requests for the issuer's host: the first
`host=` of `Forwarded`, else `Host`; any other host gets 404.

| Endpoint | Behaviour |
| --- | --- |
| `GET /oauth/v2/keys` | JWKS of RS256 keys (`kid`, `n`, `e`): the signing key first, then the one it replaced, if any |
| `GET /.well-known/openid-configuration` | `issuer`, `jwks_uri` |
| `POST /sandbox/token` | body `{variant, sub, companyId, companyName, companyDomain, roles, exp}`, all optional; answer `{"token": "<jwt>"}` |
| `POST /sandbox/rotate-key` | signs with a new key from then on and keeps the replaced one published until the next rotation; answer `{"kid": "<new kid>"}` |

Variants:

- `valid` (default)
- `expired`
- `not-yet-valid`
- `hs256-public-key` (HS256, the PEM public key as secret)
- `unknown-key` (RS256 by an unpublished key)
- `unknown-issuer` (correct signature, the sibling issuer described under `MOCK_IDP_ISSUER`)
- `no-company` (valid, without the three `urn:zitadel:iam:user:resourceowner:*` claims, like a machine user's token)

`exp` is an absolute unix time replacing the one-hour lifetime; `expired` and `not-yet-valid` ignore it. The claims are:

- `iss`
- `sub`
- `aud`
- `iat`
- `nbf`
- `exp`
- `jti`
- `urn:zitadel:iam:user:resourceowner:id|name|primary_domain`, except in `no-company`
- when `roles` is not empty, `urn:zitadel:iam:org:project:<project>:roles` as `{"<role>": {"<companyId>": "<companyDomain>"}}`

## api-key-validator

`GET /api-keys/validate?company-id=&app-id=[&user-id=]&api-key=` answers 200 with the key's `roles` as
the fixture has them (left out when it has none). Like the real validator it never answers 401 or 403: a refused key
gets 422, and the app `sandbox-app-without-key` gets 404 for any key. The keys are the committed fixture
`internal/apikeyvalidator/keys.json`:

| Key | Company | Result |
| --- | --- | --- |
| `sandbox-valid-key` | `sandbox-company` | 200, roles `api.read`, `api.write` |
| `sandbox-revoked-key` | `sandbox-company` | 422 |
| `sandbox-other-company-key` | `sandbox-other-company` | 422 for any other company |
| `sandbox-no-roles-key` | `sandbox-company` | 200 `{}` |
| `sandbox-unusable-roles-key` | `sandbox-company` | 200, `roles` an object instead of a list |

Any other key gives 422; a missing parameter gives 400.

## webclient

A static sign-in page for a browser, served under `MOCK_WEB_PATH`: Authorization Code with PKCE against the identity
provider in `issuer`, then a call to a JWT route and a ticketed WebSocket on `MOCK_WEB_SERVICES_ORIGIN`. It is for a real
identity provider with a login page ([Zitadel module](../../dev/sandbox/idps/zitadel/README.md#browser-walkthrough)); the
mock identity provider has none. The page keeps the tokens in memory, loads no external script and ships a content
security policy that allows only its own script and the two hosts it talks to.

| Endpoint | Behaviour |
| --- | --- |
| `GET <path>/` | the page; `<path>` itself redirects to it |
| `GET <path>/app.js`, `GET <path>/app.css` | its script and style |
| `GET <path>/config.json` | `issuer`, `clientId`, `scope` from the files of `MOCK_WEB_CONFIG_DIR` and `servicesOrigin`; 503 until the setup run has published them |

## guide

The sandbox guide: one static page, rendered once at start from `MOCK_GUIDE_CONFIG`, so every link carries the host and
port the sandbox resolved. It lists, for the identity provider named in the config:

- the components
- every endpoint, as a link
- the dummy test credentials, labelled as such
- the short flows to try

The mock has no login, so its page shows the token endpoint instead of the sign-in page. It has no script at all and its content security policy allows
only its own style sheet. The sandbox serves it under `/sandbox-guide/` on the web host.

| Endpoint | Behaviour |
| --- | --- |
| `GET /sandbox-guide/` | the page; `/sandbox-guide` itself redirects to it |
| `GET /sandbox-guide/guide.css` | its style |

## hostproxy

A reverse proxy to `MOCK_PROXY_TARGET` that passes the host the browser dialled, port included, as `Host`,
`X-Forwarded-Host` and `X-Zitadel-Public-Host`, replacing what the gateway sent. A gateway that drops the port breaks an
upstream that compares the forwarded host with the `Origin` of the browser, as the Zitadel login UI does
([why](../../dev/sandbox/idps/zitadel/README.md#issuer-and-host-header)). `/healthz` is answered without the upstream.

## idp-setup

A one-shot run, not a server: it provisions the identities of the sandbox in a real Zitadel instance and exits 0 when
they match the config, non-zero otherwise. The fields of the config file are documented on `Config` in
`internal/idpsetup/config.go`; the Zitadel module renders the file from its values
([module README](../../dev/sandbox/idps/zitadel/README.md)).

Every object has a fixed ID or name. So the run finds or creates each one, and corrects what drifted, such as role
grants and redirect URIs. A second run against the same instance writes nothing.

It calls Zitadel with the official Go client ([`zitadel-go`](https://github.com/zitadel/zitadel-go)) over gRPC, without
TLS, at the in-cluster address. Every call presents the instance host as the authority and as the instance host header.
It authenticates with the token of the instance's first machine user, read from a file. A missing object (NotFound) is created, an existing one
(AlreadyExists) is left alone. It then publishes, through the Kubernetes API of its own namespace:

- a ConfigMap with the issuer, project ID, client ID and scope
- a Secret with the client credentials of the machine users (a secret is created only once and kept afterwards)

 Last, it checks through the sandbox Gateway that discovery
names the configured issuer and that a client-credentials token carries it. A SIGTERM ends the run early with an error.
