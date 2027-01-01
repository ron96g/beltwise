// Acceptance tests for M45 identity (ADR-0220 §1, ADR-0197 T1): the console's OIDC sign-in (authorization code +
// PKCE), server-side session, redirect/logout, and the proxy's bearer forwarding. The control plane's own token
// verification and SubjectAccessReview scoping are proven by the Go acceptance test for the same criteria.
// Registry: acceptance/criteria.yaml (AC-M45-1, AC-M45-2, AC-M45-11).
import assert from "node:assert/strict";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import test from "node:test";

import { loginDestination } from "../../src/lib/auth/config.ts";
import { authConfig, authorizeUrl, decodePrincipal, discover, exchangeCode, pkceChallenge, pkceVerifier, randomState, tokenNonce } from "../../src/lib/auth/oidc.ts";
import {
  SESSION_COOKIE,
  clearSessionCookieHeader,
  cookieValue,
  createSession,
  deleteSession,
  getSession,
  putPending,
  sessionCookieHeader,
  takePending,
} from "../../src/lib/auth/session.ts";

function jwt(payload: Record<string, unknown>): string {
  const head = Buffer.from(JSON.stringify({ alg: "RS256", typ: "JWT" })).toString("base64url");
  const body = Buffer.from(JSON.stringify(payload)).toString("base64url");
  return `${head}.${body}.sig`;
}

async function readBody(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const c of req) chunks.push(c as Buffer);
  return Buffer.concat(chunks).toString("utf8");
}

/** A local fake OIDC provider: discovery + token endpoint with PKCE S256 verification. */
async function fakeProvider() {
  const calls: { path: string; body: string }[] = [];
  const server = createServer((req: IncomingMessage, res: ServerResponse) => {
    void readBody(req).then((body) => {
      calls.push({ path: req.url ?? "", body });
      const addr = server.address() as AddressInfo;
      const base = `http://127.0.0.1:${addr.port}`;
      if (req.url === "/.well-known/openid-configuration") {
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify({ issuer: base, authorization_endpoint: `${base}/authorize`, token_endpoint: `${base}/token`, jwks_uri: `${base}/jwks` }));
        return;
      }
      if (req.url === "/token") {
        const form = new URLSearchParams(body);
        const verifier = form.get("code_verifier") ?? "";
        const codeFacts = JSON.parse(Buffer.from(form.get("code") ?? "", "base64url").toString("utf8")) as { challenge?: string; nonce?: string };
        if (pkceChallenge(verifier) !== (codeFacts.challenge ?? "")) {
          res.writeHead(400);
          res.end("pkce failed");
          return;
        }
        res.writeHead(200, { "content-type": "application/json" });
        res.end(
          JSON.stringify({
            id_token: jwt({
              iss: base, sub: "alice", email: "alice@example.com", name: "Alice", groups: ["dev"], aud: "console",
              exp: 9999999999, nonce: codeFacts.nonce,
            }),
            access_token: "tok",
            expires_in: 3600,
          }),
        );
        return;
      }
      res.writeHead(404);
      res.end();
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as AddressInfo;
  return { url: `http://127.0.0.1:${port}`, calls, close: () => server.close() };
}

// AC-M45-1: the login page keeps the M42 scene/timeline and signs in through OIDC (code + PKCE); a server-side
// session is kept, unauthenticated console routes redirect to /login, and logout clears the session.
test("AC-M45-1: OIDC authorization code + PKCE signs in, keeps a server-side session and logout clears it", async () => {
  // Configuration: OIDC when issuer + client id are set, explicit loopback otherwise.
  assert.equal(authConfig({}).mode, "loopback");
  assert.equal(authConfig({ FACTORY_AUTH_MODE: "loopback", OIDC_ISSUER: "https://idp", OIDC_CLIENT_ID: "console" }).mode, "loopback");
  const cfg = authConfig({ OIDC_ISSUER: "https://idp.example/", OIDC_CLIENT_ID: "console", OIDC_CLIENT_SECRET: "s3cret" });
  assert.equal(cfg.mode, "oidc");
  assert.equal(cfg.issuer, "https://idp.example");
  assert.equal(cfg.clientSecret, "s3cret");

  // PKCE S256 matches the RFC 7636 test vector.
  const rfcVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk";
  assert.equal(pkceChallenge(rfcVerifier), "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM");
  assert.ok(pkceVerifier().length >= 43);
  assert.ok(randomState().length >= 20);

  // The authorize URL carries the code flow with PKCE S256.
  const url = new URL(authorizeUrl(cfg, "https://idp.example/authorize", "http://console.test/api/auth/callback", "st-1", "chal-1", "n-1"));
  assert.equal(url.searchParams.get("response_type"), "code");
  assert.equal(url.searchParams.get("code_challenge_method"), "S256");
  assert.equal(url.searchParams.get("code_challenge"), "chal-1");
  assert.equal(url.searchParams.get("state"), "st-1");
  assert.equal(url.searchParams.get("client_id"), "console");
  assert.equal(url.searchParams.get("redirect_uri"), "http://console.test/api/auth/callback");
  assert.equal(url.searchParams.get("nonce"), "n-1");

  // Exchange the authorization code with the PKCE verifier against the provider.
  const provider = await fakeProvider();
  const env = { OIDC_ISSUER: provider.url, OIDC_CLIENT_ID: "console" };
  const config = authConfig(env);
  try {
    const { tokenEndpoint } = await discover(provider.url);
    const verifier = pkceVerifier();
    const code = Buffer.from(JSON.stringify({ challenge: pkceChallenge(verifier), nonce: "n-xyz" })).toString("base64url");
    const tokens = await exchangeCode(config, tokenEndpoint, code, verifier, "http://console.test/api/auth/callback");
    assert.equal(tokenNonce(tokens.idToken), "n-xyz");
    const principal = decodePrincipal(tokens.idToken);
    assert.equal(principal.subject, "alice");
    assert.equal(principal.email, "alice@example.com");
    assert.deepEqual(principal.groups, ["dev"]);

    // A wrong verifier is refused by the provider.
    await assert.rejects(() => exchangeCode(config, tokenEndpoint, code, "wrong-verifier-value", "http://console.test/api/auth/callback"));

    // Server-side session lifecycle: create, resolve, expire/delete.
    const session = createSession(tokens.idToken, 3600);
    assert.equal(getSession(session.id)?.principal.subject, "alice");
    assert.ok(getSession(session.id)?.idToken);
    deleteSession(session.id);
    assert.equal(getSession(session.id), undefined);
    assert.equal(getSession("nope"), undefined);
    assert.equal(getSession(session.id, Date.now() + 10_000_000), undefined);

    // Pending login is one-time (state cannot be replayed).
    putPending({ state: "st-x", verifier: "v", nonce: "n", redirectUri: "http://console.test/cb", next: "/" });
    assert.equal(takePending("st-x")?.verifier, "v");
    assert.equal(takePending("st-x"), undefined);
    // Cookies are HttpOnly and parsed back.
    const cookie = sessionCookieHeader(session.id, true, 3600);
    assert.match(cookie, /HttpOnly/);
    assert.match(cookie, /Secure/);
    assert.equal(cookieValue(`${SESSION_COOKIE}=${session.id}; other=1`, SESSION_COOKIE), session.id);
    assert.equal(clearSessionCookieHeader(), `${SESSION_COOKIE}=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0`);
  } finally {
    provider.close();
  }

  // The sign-in form's submit target: OIDC starts the provider flow; loopback keeps the M42 stub submit.
  assert.equal(loginDestination("oidc"), "/api/auth/login");
  assert.equal(loginDestination("loopback"), "/");
  // The /login route hands the configured mode to the experience (server component reads authConfig).
  assert.equal(authConfig({ OIDC_ISSUER: "https://idp", OIDC_CLIENT_ID: "c" }).mode, "oidc");
});

// AC-M45-1 / AC-M45-11: the auth route handlers complete the browser flow: /api/auth/login redirects to the provider with PKCE,
// /api/auth/callback exchanges the code and sets the HttpOnly session cookie, /api/auth/me shows the user and logout
// clears the session.
test("AC-M45-1: the console auth routes sign in via OIDC with CSRF-bound state and nonce, report the user and log out", async () => {
  const provider = await fakeProvider();
  const prev = { ...process.env };
  process.env.FACTORY_AUTH_MODE = "oidc";
  process.env.OIDC_ISSUER = provider.url;
  process.env.OIDC_CLIENT_ID = "console";
  try {
    const loginRoute = await import("../../src/app/api/auth/login/route.ts");
    const callbackRoute = await import("../../src/app/api/auth/callback/route.ts");
    const meRoute = await import("../../src/app/api/auth/me/route.ts");
    const logoutRoute = await import("../../src/app/api/auth/logout/route.ts");
    const { safeNext } = loginRoute;

    const login = await loginRoute.GET(new Request("http://console.test/api/auth/login"));
    assert.equal(login.status, 307);
    const authorize = new URL(login.headers.get("location") ?? "");
    assert.equal(authorize.pathname, "/authorize");
    assert.equal(authorize.searchParams.get("code_challenge_method"), "S256");
    assert.equal(authorize.searchParams.get("client_id"), "console");
    const state = authorize.searchParams.get("state") ?? "";
    const challenge = authorize.searchParams.get("code_challenge") ?? "";
    const nonce = authorize.searchParams.get("nonce") ?? "";
    assert.ok(state && challenge && nonce);
    // The pending state is bound to this browser via an HttpOnly cookie.
    const pendingCookie = login.headers.get("set-cookie") ?? "";
    assert.match(pendingCookie, /sf_oidc_pending=/);
    assert.match(pendingCookie, /HttpOnly/);
    assert.ok(pendingCookie.includes(`sf_oidc_pending=${state}`));

    const codeFor = (n: string) => Buffer.from(JSON.stringify({ challenge, nonce: n })).toString("base64url");

    // CSRF attack: a callback with the attacker's valid code/state but WITHOUT the victim's pending cookie is refused.
    const csrf = await callbackRoute.GET(new Request(`http://console.test/api/auth/callback?code=${encodeURIComponent(codeFor(nonce))}&state=${encodeURIComponent(state)}`));
    assert.equal(new URL(csrf.headers.get("location") ?? "").pathname, "/login");
    assert.equal(new URL(csrf.headers.get("location") ?? "").searchParams.get("error"), "state");
    // The CSRF attempt already consumed or refused the state; start a fresh login for the real sign-in.
    const login2 = await loginRoute.GET(new Request("http://console.test/api/auth/login"));
    const authorize2 = new URL(login2.headers.get("location") ?? "");
    const state2 = authorize2.searchParams.get("state") ?? "";
    const challenge2 = authorize2.searchParams.get("code_challenge") ?? "";
    const nonce2 = authorize2.searchParams.get("nonce") ?? "";
    const code2 = (n: string) => Buffer.from(JSON.stringify({ challenge: challenge2, nonce: n })).toString("base64url");

    // A token with the wrong nonce is refused (replay/mix-up protection).
    const wrongNonce = await callbackRoute.GET(
      new Request(`http://console.test/api/auth/callback?code=${encodeURIComponent(code2("attacker-nonce"))}&state=${encodeURIComponent(state2)}`, {
        headers: { cookie: `sf_oidc_pending=${state2}` },
      }),
    );
    assert.equal(new URL(wrongNonce.headers.get("location") ?? "").pathname, "/login");
    assert.equal(new URL(wrongNonce.headers.get("location") ?? "").searchParams.get("error"), "nonce");

    // The real sign-in: matching pending cookie + state + nonce succeeds; Secure behind a TLS proxy.
    const login3 = await loginRoute.GET(new Request("http://console.test/api/auth/login?next=/%5Cevil.com"));
    const authorize3 = new URL(login3.headers.get("location") ?? "");
    const state3 = authorize3.searchParams.get("state") ?? "";
    const challenge3 = authorize3.searchParams.get("code_challenge") ?? "";
    const nonce3 = authorize3.searchParams.get("nonce") ?? "";
    const code3 = Buffer.from(JSON.stringify({ challenge: challenge3, nonce: nonce3 })).toString("base64url");
    const callback = await callbackRoute.GET(
      new Request(`http://console.test/api/auth/callback?code=${encodeURIComponent(code3)}&state=${encodeURIComponent(state3)}`, {
        headers: { cookie: `sf_oidc_pending=${state3}`, "x-forwarded-proto": "https" },
      }),
    );
    assert.equal(callback.status, 307);
    assert.equal(new URL(callback.headers.get("location") ?? "").pathname, "/");
    const setCookie = callback.headers.get("set-cookie") ?? "";
    assert.match(setCookie, /sf_session=/);
    assert.match(setCookie, /HttpOnly/);
    assert.match(setCookie, /Secure/);
    const sessionId = /sf_session=([^;]+)/.exec(setCookie)?.[1] ?? "";
    assert.ok(getSession(sessionId));
    assert.equal(getSession(sessionId)?.principal.email, "alice@example.com");

    // A callback with a forged state / wrong cookie is refused, never a session.
    const forged = await callbackRoute.GET(new Request("http://console.test/api/auth/callback?code=x&state=forged", { headers: { cookie: `sf_oidc_pending=${state3}` } }));
    assert.equal(new URL(forged.headers.get("location") ?? "").pathname, "/login");

    // AC-M45-12: /api/auth/me exposes the control plane's mapped internal roles beside the raw IdP groups (ADR-0223).
    const control = createServer((req: IncomingMessage, res: ServerResponse) => {
      void readBody(req).then(() => {
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify({ issuer: "https://idp", subject: "alice", groups: ["sso-tech-leads"], roles: ["tech-lead"] }));
      });
    });
    await new Promise<void>((resolve) => control.listen(0, "127.0.0.1", resolve));
    const controlPort = (control.address() as AddressInfo).port;
    const prevUI = process.env.FACTORY_UI_API;
    process.env.FACTORY_UI_API = `http://127.0.0.1:${controlPort}`;
    try {
      const me = await meRoute.GET(new Request("http://console.test/api/auth/me", { headers: { cookie: `sf_session=${sessionId}` } }));
      assert.equal(me.status, 200);
      const meBody = (await me.json()) as { mode: string; user: { email?: string; groups?: string[]; roles?: string[] } };
      assert.equal(meBody.mode, "oidc");
      assert.equal(meBody.user.email, "alice@example.com");
      assert.deepEqual(meBody.user.groups, ["sso-tech-leads"]);
      assert.deepEqual(meBody.user.roles, ["tech-lead"]);
    } finally {
      process.env.FACTORY_UI_API = prevUI;
      control.close();
    }
    const anonMe = await meRoute.GET(new Request("http://console.test/api/auth/me"));
    assert.equal(anonMe.status, 401);

    const out = await logoutRoute.POST(new Request("http://console.test/api/auth/logout", { method: "POST", headers: { cookie: `sf_session=${sessionId}` } }));
    assert.equal(out.status, 303);
    assert.match(out.headers.get("set-cookie") ?? "", /Max-Age=0/);
    assert.equal(getSession(sessionId), undefined);
    const afterLogout = await meRoute.GET(new Request("http://console.test/api/auth/me", { headers: { cookie: `sf_session=${sessionId}` } }));
    assert.equal(afterLogout.status, 401);

    // Open redirect protection: protocol-relative, backslash and control-character next values fall back to "/".
    assert.equal(safeNext("/items/x?tab=plan"), "/items/x?tab=plan");
    assert.equal(safeNext("//evil.com"), "/");
    assert.equal(safeNext("/\\evil.com"), "/");
    assert.equal(safeNext("/\tevil"), "/");
    assert.equal(safeNext("https://evil.com"), "/");
  } finally {
    process.env.FACTORY_AUTH_MODE = prev.FACTORY_AUTH_MODE;
    process.env.OIDC_ISSUER = prev.OIDC_ISSUER;
    process.env.OIDC_CLIENT_ID = prev.OIDC_CLIENT_ID;
    provider.close();
  }
});

// AC-M45-1/2: unauthenticated console routes redirect to /login, API routes answer 401, and the proxy forwards the
// session's bearer token (never an anonymous upstream call).
test("AC-M45-1: unauthenticated console routes redirect to /login; API routes are 401", async () => {
  const prev = { ...process.env };
  process.env.FACTORY_AUTH_MODE = "oidc";
  process.env.OIDC_ISSUER = "https://idp.example";
  process.env.OIDC_CLIENT_ID = "console";
  try {
    const { middleware } = await import("../../src/middleware.ts");
    const { NextRequest } = await import("next/server");
    const page = middleware(new NextRequest("http://console.test/items/x"));
    assert.equal(page.status, 307);
    assert.equal(new URL(page.headers.get("location") ?? "").pathname, "/login");
    const api = middleware(new NextRequest("http://console.test/api/ui/api/v1/workitems"));
    assert.equal(api.status, 401);
    const login = middleware(new NextRequest("http://console.test/login"));
    assert.equal(login.status, 200);
    assert.ok(login.headers.get("x-middleware-next"));
    // With a session cookie the page passes through.
    const authedReq = new NextRequest("http://console.test/", { headers: { cookie: `${SESSION_COOKIE}=abc` } });
    const authed = middleware(authedReq);
    assert.ok(authed.headers.get("x-middleware-next"));
  } finally {
    process.env.FACTORY_AUTH_MODE = prev.FACTORY_AUTH_MODE;
    process.env.OIDC_ISSUER = prev.OIDC_ISSUER;
    process.env.OIDC_CLIENT_ID = prev.OIDC_CLIENT_ID;
  }
  // Loopback mode redirects nothing.
  process.env.FACTORY_AUTH_MODE = "loopback";
  try {
    const { middleware } = await import("../../src/middleware.ts");
    const { NextRequest } = await import("next/server");
    const res = middleware(new NextRequest("http://console.test/"));
    assert.ok(res.headers.get("x-middleware-next"));
  } finally {
    process.env.FACTORY_AUTH_MODE = prev.FACTORY_AUTH_MODE;
  }
});

// AC-M45-2: the console proxy forwards only the known write routes (including the ownership write) with the session's
// bearer token, and refuses an anonymous call in OIDC mode.
test("AC-M45-2: the proxy forwards ownership writes with the caller's bearer token and refuses anonymous calls", async () => {
  const captured: { method: string; url: string; authorization?: string }[] = [];
  const upstream = createServer((req: IncomingMessage, res: ServerResponse) => {
    void readBody(req).then(() => {
      captured.push({ method: req.method ?? "", url: req.url ?? "", authorization: req.headers.authorization });
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ ok: true }));
    });
  });
  await new Promise<void>((resolve) => upstream.listen(0, "127.0.0.1", resolve));
  const { port } = upstream.address() as AddressInfo;
  const prevUI = process.env.FACTORY_UI_API;
  const prevMode = process.env.FACTORY_AUTH_MODE;
  process.env.FACTORY_UI_API = `http://127.0.0.1:${port}`;
  process.env.FACTORY_AUTH_MODE = "oidc";
  try {
    const { isCollabPostPath } = await import("../../src/app/api/ui/[...path]/route.ts");
    assert.ok(isCollabPostPath(["api", "v1", "workitems", "i", "owner"]));
    assert.equal(isCollabPostPath(["api", "v1", "workitems", "i", "threads"]), false);
    assert.equal(isCollabPostPath(["api", "v1", "feedbackthreads", "t", "entries"]), false);
    assert.equal(isCollabPostPath(["api", "v1", "feedbackthreads", "t", "decisions"]), false);
    assert.equal(isCollabPostPath(["api", "v1", "workitems", "i", "restart", "x"]), false);
    assert.equal(isCollabPostPath(["api", "v1", "feedbackthreads", "t", "other"]), false);

    const proxy = await import("../../src/app/api/ui/[...path]/route.ts");
    const token = jwt({ iss: "https://idp", sub: "alice", email: "alice@example.com", name: "Alice", exp: 9999999999 });
    const session = createSession(token, 3600);
    // Anonymous call in OIDC mode: 401, the upstream is never reached.
    const anon = await proxy.POST(new Request("http://console.test/api/ui/api/v1/workitems/i/owner", { method: "POST", body: "{}" }), {
      params: Promise.resolve({ path: ["api", "v1", "workitems", "i", "owner"] }),
    });
    assert.equal(anon.status, 401);
    assert.equal(captured.length, 0);
    // A signed-in call carries the bearer token.
    const ok = await proxy.POST(
      new Request("http://console.test/api/ui/api/v1/workitems/i/owner", {
        method: "POST",
        headers: { "content-type": "application/json", cookie: `${SESSION_COOKIE}=${session.id}` },
        body: JSON.stringify({ action: "claim" }),
      }),
      { params: Promise.resolve({ path: ["api", "v1", "workitems", "i", "owner"] }) },
    );
    assert.equal(ok.status, 200);
    assert.equal(captured.length, 1);
    assert.equal(captured[0]!.authorization, `Bearer ${token}`);
    assert.equal(captured[0]!.url, "/api/v1/workitems/i/owner");
    // A write route outside the allow-list stays 404.
    const nope = await proxy.POST(
      new Request("http://console.test/api/ui/api/v1/workitems/i/other", {
        method: "POST",
        headers: { cookie: `${SESSION_COOKIE}=${session.id}` },
        body: "{}",
      }),
      { params: Promise.resolve({ path: ["api", "v1", "workitems", "i", "other"] }) },
    );
    assert.equal(nope.status, 404);
  } finally {
    process.env.FACTORY_UI_API = prevUI;
    process.env.FACTORY_AUTH_MODE = prevMode;
    upstream.close();
  }
});
