"use strict";

// Authorization Code with PKCE against the sandbox identity provider. The verifier and state live in sessionStorage
// only across the redirect; the tokens live in these variables and are gone on a reload.
(function () {
  const $ = (id) => document.getElementById(id);
  const base = location.pathname.replace(/[^/]*$/, "");
  const redirectUri = location.origin + base;
  const flowKey = "sandbox-client-flow";
  let config = null;
  let discovery = null;
  let tokens = null;

  function say(text, isError) {
    const status = $("status");
    status.textContent = text;
    status.className = isError ? "error" : "";
  }

  function b64url(bytes) {
    return btoa(String.fromCharCode(...new Uint8Array(bytes))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }

  function random() {
    return b64url(crypto.getRandomValues(new Uint8Array(32)));
  }

  function decodeJwt(token) {
    const parts = token.split(".");
    const text = (part) => new TextDecoder().decode(Uint8Array.from(atob(part.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0)));
    return { header: JSON.parse(text(parts[0])), payload: JSON.parse(text(parts[1])) };
  }

  // A request that fails before an answer is almost always the certificate of a host not accepted yet.
  function describeError(err, origin) {
    if (err instanceof TypeError) {
      return "no answer from " + origin + ": accept its certificate warning in a new tab first (see Hosts), then retry";
    }
    return String(err.message || err);
  }

  async function fetchJson(url, options) {
    const response = await fetch(url, options);
    const text = await response.text();
    let body = text;
    try { body = JSON.parse(text); } catch (e) { /* not JSON: show the text */ }
    return { status: response.status, headers: response.headers, body: body };
  }

  function show(id, value) {
    $(id).textContent = typeof value === "string" ? value : JSON.stringify(value, null, 2);
  }

  function renderHosts() {
    const list = $("hosts");
    list.replaceChildren();
    const targets = [
      [config.servicesOrigin + "/sandbox-echo/probe", "services (the gateway routes)"],
      [config.issuer + "/.well-known/openid-configuration", "identity provider (login page)"],
    ];
    for (const [href, label] of targets) {
      const item = document.createElement("li");
      const link = document.createElement("a");
      link.href = href;
      link.target = "_blank";
      link.rel = "noopener noreferrer";
      link.textContent = new URL(href).origin;
      item.append(link, " " + label);
      list.append(item);
    }
  }

  function renderSession() {
    const signedIn = tokens !== null;
    $("sign-in").hidden = signedIn;
    $("sign-out").hidden = !signedIn;
    $("call-echo").disabled = !signedIn;
    $("open-ws").disabled = !signedIn;
    if (!signedIn) {
      show("claims", "Not signed in.");
      return;
    }
    const jwt = decodeJwt(tokens.access_token);
    const expires = new Date(jwt.payload.exp * 1000).toISOString();
    show("claims", Object.assign({ "expires at": expires }, jwt.payload));
    say("Signed in as " + (jwt.payload.sub || "unknown") + ".");
  }

  async function signIn() {
    const verifier = random();
    const challenge = b64url(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier)));
    const state = random();
    sessionStorage.setItem(flowKey, JSON.stringify({ verifier: verifier, state: state }));
    const scopes = new Set(["openid", "profile", "email"].concat(config.scope.split(/\s+/).filter(Boolean)));
    const query = new URLSearchParams({
      response_type: "code",
      client_id: config.clientId,
      redirect_uri: redirectUri,
      scope: Array.from(scopes).join(" "),
      state: state,
      nonce: random(),
      code_challenge: challenge,
      code_challenge_method: "S256",
    });
    location.assign(discovery.authorization_endpoint + "?" + query.toString());
  }

  async function finishSignIn(params) {
    const stored = JSON.parse(sessionStorage.getItem(flowKey) || "null");
    sessionStorage.removeItem(flowKey);
    history.replaceState(null, "", redirectUri);
    if (params.get("error")) {
      throw new Error("sign-in failed: " + params.get("error") + " " + (params.get("error_description") || ""));
    }
    if (!stored || stored.state !== params.get("state")) {
      throw new Error("sign-in answer does not match a sign-in started in this tab");
    }
    const result = await fetchJson(discovery.token_endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        code: params.get("code"),
        redirect_uri: redirectUri,
        client_id: config.clientId,
        code_verifier: stored.verifier,
      }),
    });
    if (result.status !== 200 || !result.body.access_token) {
      throw new Error("token endpoint answered " + result.status + ": " + JSON.stringify(result.body));
    }
    tokens = result.body;
  }

  function signOut() {
    const idToken = tokens && tokens.id_token;
    tokens = null;
    renderSession();
    if (!discovery.end_session_endpoint) {
      say("Signed out of this page.");
      return;
    }
    const query = new URLSearchParams({ client_id: config.clientId, post_logout_redirect_uri: redirectUri });
    if (idToken) { query.set("id_token_hint", idToken); }
    location.assign(discovery.end_session_endpoint + "?" + query.toString());
  }

  async function callEcho() {
    show("echo", "Calling");
    try {
      const result = await fetchJson(config.servicesOrigin + "/sandbox-echo/echo", {
        headers: { Authorization: "Bearer " + tokens.access_token },
      });
      show("echo", { status: result.status, body: result.body });
    } catch (err) {
      show("echo", describeError(err, config.servicesOrigin));
    }
  }

  function log(line) {
    const out = $("ws");
    out.textContent += line + "\n";
  }

  async function openWebSocket() {
    $("ws").textContent = "";
    try {
      const minted = await fetchJson(config.servicesOrigin + "/sandbox-echo/auth/ticket", {
        method: "POST",
        headers: { Authorization: "Bearer " + tokens.access_token },
      });
      if (minted.status !== 200 || !minted.body.ticket) {
        log("ticket: " + minted.status + " " + JSON.stringify(minted.body));
        return;
      }
      log("ticket minted, expires in " + minted.body.expires_in + " s");
      const socket = new WebSocket("wss://" + new URL(config.servicesOrigin).host + "/sandbox-echo/graphql?ticket=" +
        encodeURIComponent(minted.body.ticket), "graphql-transport-ws");
      socket.onopen = () => { log("open"); socket.send(JSON.stringify({ type: "connection_init" })); };
      socket.onmessage = (event) => {
        const message = JSON.parse(event.data);
        if (message.type === "connection_ack") {
          log("connection_ack");
          socket.send(JSON.stringify({
            id: "1", type: "subscribe",
            payload: { query: "subscription { me { userId companyId roles } }", variables: { count: 3 } },
          }));
          return;
        }
        log(message.type + " " + (message.payload ? JSON.stringify(message.payload.data || message.payload) : ""));
      };
      socket.onclose = (event) => log("closed " + event.code + " " + event.reason);
      socket.onerror = () => log("error: the upgrade was refused or the host is not trusted yet");
    } catch (err) {
      log(describeError(err, config.servicesOrigin));
    }
  }

  async function start() {
    try {
      const response = await fetch("config.json", { cache: "no-store" });
      if (!response.ok) { throw new Error((await response.json()).error); }
      config = await response.json();
      renderHosts();
      discovery = (await fetchJson(config.issuer + "/.well-known/openid-configuration")).body;
      if (!discovery.authorization_endpoint) { throw new Error("the identity provider's discovery has no authorization endpoint"); }
    } catch (err) {
      say(config ? describeError(err, config.issuer) : String(err.message || err), true);
      return;
    }
    $("sign-in").onclick = () => signIn().catch((err) => say(String(err.message || err), true));
    $("sign-out").onclick = signOut;
    $("call-echo").onclick = callEcho;
    $("open-ws").onclick = openWebSocket;
    const params = new URLSearchParams(location.search);
    try {
      if (params.has("code") || params.has("error")) { await finishSignIn(params); }
    } catch (err) {
      say(describeError(err, config.issuer), true);
      $("sign-in").disabled = false;
      return;
    }
    $("sign-in").disabled = false;
    if (tokens) { renderSession(); } else { say("Not signed in. Sign in with the test user from the README."); renderSession(); }
  }

  start();
})();
