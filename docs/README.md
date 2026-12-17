# Get started

Envoy Gateway Extensions adds an external authorization service to Envoy Gateway. The service checks every request
before it reaches a backend: a bearer token, an API key or a WebSocket ticket. Helm charts deploy it, and a local
sandbox runs it with dummy backends.

Pick the section that matches what you do:

- [Use the gateway](use-the-gateway.md): put your service's route behind the gateway, and learn how each mode checks a
  request.
- [Run the gateway](run-the-gateway.md): deploy and configure the charts, pick a version and plan for a part that is
  down.
- [Build and contribute](build-and-contribute.md): change the code, the charts or the docs, and run the sandbox and the
  tests.
- [Reference](reference.md): look up the service's configuration, the terms, the versioning rules and the pinned
  versions.

New to the terms? The [glossary](reference/glossary.md) explains each one. The [home page](../README.md) says what the
project is and how to try it locally.
