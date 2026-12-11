# IdP module: mock

The default identity provider of every target but `make sandbox/up`, which takes `IDP=mock` for it: the `idp` role of the mock-services image, answering as the JWT plugin of the gateway
expects. It serves the key set (`/oauth/v2/keys`) on the identity provider host, and a token endpoint that mints any
token a test asks for, including the invalid ones (expired, not yet valid, wrong issuer, signed with an unknown key).
Nothing here can sign a person in: there is no login page, so a browser has no flow against it (`browserSignIn: false`).
The role itself is described in [test/mock-services/README.md](../../../../test/mock-services/README.md).

| File | Purpose |
| --- | --- |
| `Tiltfile` | `setup(cfg, deps)`: the release `mock-idp` and `idp-ready` |
| `values.yaml` | the one `roles` entry of this release, which `make sandbox/values` also reads for the endpoint, and `browserSignIn` |
| `e2e.env` | the capability `mock-idp`: the [tests that need a token the mock alone can mint](../../../../test/e2e/README.md#tests-that-need-the-mock-idp) run with this module only; the Service the node-level tests stop and probe |

The release uses the chart of the workloads' mock services
([`workloads/mock-services`](../../workloads/mock-services/values.yaml)) with `values.yaml` replacing its roles, so the
identity provider and the other mock services are separate releases of one chart. The mock is a
plain Service behind the sandbox Gateway. `idp-ready` proves the key set through the gateway on the identity provider
host, as the gateway's JWT plugin fetches it. The links to the key set and the discovery document are in the Tilt UI,
on `idp-ready`.

## Placement

One replica, pinned to worker 1, which the node-level tests never disturb: the signing key is generated at start, so a
restart would invalidate every token.
