import test from "node:test";
import assert from "node:assert/strict";
import { setupServer } from "msw/node";
import { http, HttpResponse } from "msw";
import { createPinia, setActivePinia } from "pinia";
import { createRouter, createMemoryHistory } from "vue-router";
import { nextTick } from "vue";
import { login, logout, type LoginResult } from "../src/api/auth";
import { apiRequest } from "../src/api/http";
import { useSessionStore } from "../src/stores/session";
import { usePermissionStore } from "../src/stores/permission";
import { installRouterGuards } from "../src/router/guards";

const entries = new Map<string, string>();
Object.defineProperty(globalThis, "sessionStorage", { configurable: true, value: {
  getItem: (key: string) => entries.get(key) ?? null,
  setItem: (key: string, value: string) => entries.set(key, value),
  removeItem: (key: string) => entries.delete(key),
} });
const synthetic: LoginResult = { token: "synthetic-auth-test-only", snapshot: {
  account_id: 41, operator_id: 7, portal_type: "INTERNAL", roles: [{ code: "MODEL_OPS" }], perms: ["M1:V"],
} };

const sessionKey = "model-pricing-session-v1";

// Simulate a same-tab refresh with fresh stores and the existing sessionStorage.
function reloadSession() {
  setActivePinia(createPinia());
  const session = useSessionStore();
  session.restoreSession();
  return session;
}

test("all portals restore the session and server permissions on refresh and clear them after logout 204", async () => {
  const server = setupServer(
    http.post("http://localhost/api/:portal/auth/login", async ({ request, params }) => {
      assert.equal(request.headers.get("Authorization"), null);
      assert.equal(request.headers.get("X-Mock-Identity"), null);
      assert.deepEqual(await request.json(), { login_id: "test-user", password: "synthetic-password" });
      return HttpResponse.json({ code: 0, data: { ...synthetic, snapshot: { ...synthetic.snapshot, portal_type: String(params.portal).toUpperCase() } } });
    }),
    http.post("http://localhost/api/:portal/auth/logout", ({ request }) => {
      assert.equal(request.headers.get("Authorization"), `Bearer ${synthetic.token}`);
      return new HttpResponse(null, { status: 204 });
    }),
  );
  server.listen({ onUnhandledRequest: "error" });
  try {
    for (const portal of ["internal", "supplier", "customer"] as const) {
      const session = reloadSession();
      assert.equal(session.isAuthenticated, false);
      assert.equal(session.startDevSession("MODEL_OPS"), false);
      session.startSession(await login(portal, "test-user", "synthetic-password"), portal, "test-user");
      assert.equal(session.portal, portal);
      assert.equal(session.isDevSession, false);
      assert.equal(usePermissionStore().canAction("M1:V"), true);
      assert.equal(usePermissionStore().canAction("M1:E"), false);
      const stored = entries.get(sessionKey);
      assert.ok(stored);
      const saved = JSON.parse(stored);
      assert.equal(saved.token, synthetic.token);
      assert.equal(saved.portal, portal);
      assert.equal(saved.user.id, String(synthetic.snapshot.account_id));
      assert.equal(saved.user.name, "test-user");
      assert.deepEqual(saved.user.roleCodes, ["MODEL_OPS"]);
      assert.deepEqual(saved.permissionCodes, synthetic.snapshot.perms);
      assert.equal(stored.includes("synthetic-password"), false);

      const restored = reloadSession();
      assert.equal(restored.isAuthenticated, true);
      assert.equal(restored.isDevSession, false);
      assert.equal(restored.portal, portal);
      assert.equal(restored.token, synthetic.token);
      assert.deepEqual(restored.user, saved.user);
      assert.equal(usePermissionStore().canAction("M1:V"), true);
      assert.equal(usePermissionStore().canAction("M1:E"), false);

      await logout(portal);
      restored.clear();
      assert.equal(restored.token, null);
      assert.equal(restored.isAuthenticated, false);
      assert.equal(entries.has(sessionKey), false);
      assert.equal(usePermissionStore().canAction("M1:V"), false);
      assert.equal(reloadSession().isAuthenticated, false);
      assert.equal(usePermissionStore().canAction("M1:V"), false);
    }
  } finally { server.close(); useSessionStore().clear(); }
});

test("login rejection preserves current session, protected 401 redirects, and portals remain isolated", async () => {
  const pinia = createPinia(); setActivePinia(pinia);
  const session = useSessionStore(); session.startSession(synthetic, "internal", "test-user");
  const component = { template: "<div />" };
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: "/internal/models", component, meta: { requiresAuth: true, portal: "internal" } },
    { path: "/internal/approvals", component, meta: { requiresAuth: true, portal: "internal", requiresApproval: true } },
    { path: "/supplier/home", component, meta: { requiresAuth: true, portal: "supplier" } },
    { path: "/internal/login", component, meta: { portal: "internal" } },
    { path: "/supplier/login", component, meta: { portal: "supplier" } },
    { path: "/403", component },
  ] });
  installRouterGuards(router, pinia);
  const server = setupServer(http.all("http://localhost/api/*", () => HttpResponse.json({ code: 10002, message: "unauthorized" }, { status: 401 })));
  server.listen({ onUnhandledRequest: "error" });
  try {
    await assert.rejects(login("internal", "test-user", "wrong"));
    assert.equal(session.token, synthetic.token);
    await router.push("/supplier/login"); assert.equal(router.currentRoute.value.path, "/supplier/login");
    await router.push("/supplier/home"); assert.equal(router.currentRoute.value.path, "/403");
    await router.push("/internal/approvals"); assert.equal(router.currentRoute.value.path, "/403");
    session.startSession({ ...synthetic, snapshot: { ...synthetic.snapshot, can_approve_supplier: true } }, "internal", "approver");
    await router.push("/internal/approvals"); assert.equal(router.currentRoute.value.path, "/internal/approvals");
    session.startSession(synthetic, "internal", "test-user");
    await router.push("/internal/models");
    await assert.rejects(apiRequest({ url: "/internal/models" }));
    await nextTick(); await new Promise(resolve => setTimeout(resolve, 0));
    assert.equal(session.token, null);
    assert.equal(entries.has(sessionKey), false);
    assert.equal(usePermissionStore().canAction("M1:V"), false);
    assert.equal(router.currentRoute.value.path, "/internal/login");
    assert.equal(router.currentRoute.value.query.redirect, "/internal/models");
    assert.throws(() => session.startSession({ ...synthetic, snapshot: { ...synthetic.snapshot, account_id: 9007199254740992 } }, "internal", "test-user"));
    assert.throws(() => session.startSession(synthetic, "supplier", "test-user"));
    assert.equal(session.isAuthenticated, false);
  } finally { server.close(); session.clear(); }
});
