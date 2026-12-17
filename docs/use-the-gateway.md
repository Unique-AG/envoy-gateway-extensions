# Use the gateway

For application teams whose service runs behind the gateway. Start with the task, then read how the mode you chose
checks a request.

- [Put your route behind the gateway](how-to/put-a-route-behind-the-gateway.md): pick a mode, annotate your HTTPRoute
  and test it with curl.
- [How a request is checked](concepts/request-flows/README.md): the path from a client through the proxy and the
  service to your backend.
- [JWT mode](concepts/request-flows/jwt.md): send a bearer token, and what each refusal means.
- [API-key mode](concepts/request-flows/api-key.md): send an API key, and which roles reach your backend.
- [WebSocket tickets](concepts/request-flows/websocket-ticket.md): trade a token for a single-use ticket to open a
  WebSocket.
- [Public and blocked routes](concepts/request-flows/public-and-blocked.md): routes without authentication, and routes
  that refuse everything.
- [Header trust](concepts/request-flows/header-trust.md): which headers the gateway removes and sets, and what your
  backend can trust.

When a part of the gateway is down, the client gets a refusal, never your backend's answer unchecked.
[When a part fails](concepts/request-flows/failure-paths.md) lists each case.
