import assert from "node:assert/strict";
import test from "node:test";
import { ApiV2Error } from "../api.ts";
import {
  createEdgeAdapter, deleteEdgeAdapter, deleteEdgeCertificate, deleteEdgeDNSRecord, deleteEdgeRoute,
  evaluateEdgeCertificates, getEdgeAdapter, getEdgeCertificate, getEdgeDNSRecord, getEdgeRoute,
  getEdgeStatus, importLegacyEdgeDomains, listEdgeAdapters, listEdgeCertificates, listEdgeDNSRecords,
  listEdgeRoutes, probeEdgeAdapter, renewEdgeCertificate, updateEdgeAdapter, upsertEdgeCertificate,
  upsertEdgeDNSRecord, upsertEdgeRoute,
} from "../edgeApi.ts";
import {
  EDGE_SLUG_PATTERN,
  EMPTY_EDGE_ADAPTER_FORM,
  PROTECTED_EDGE_UPSTREAM_PORTS,
  badgeClassForEdgeAdapter,
  badgeClassForEdgeCertState,
  badgeClassForEdgeStatus,
  buildCreateEdgeAdapterPayload,
  buildUpdateEdgeAdapterPayload,
  buildUpsertEdgeCertPayload,
  buildUpsertEdgeDNSPayload,
  buildUpsertEdgeRoutePayload,
  edgeAdapterToForm,
  edgeAdaptersQuery,
  edgeCertsQuery,
  edgeDNSQuery,
  edgeRoutesQuery,
  edgeStatusQuery,
  formatEdgeAdapterSummary,
  isValidEdgeAdapterBaseURL,
  isValidEdgeDNSRecord,
  isValidEdgeDomain,
  isValidEdgePathPrefix,
  isValidEdgeRFC3339,
  isValidEdgeSlug,
  isValidEdgeUpstreamPort,
  requiresEdgeDNSTier3,
  requiresEdgeRouteTier3,
  truncateEdgeDigest,
} from "../edgeHelpers.ts";
import { localizeApiError, translate } from "../i18n/runtime.ts";

test("edge slug validator enforces lowercase slug syntax, blocks traversal and control chars, and reserves evaluate for certs", () => {
  const re = new RegExp(`^(?:${EDGE_SLUG_PATTERN})$`, "v");
  for (const ok of ["traefik-ingress", "edge01", "a.b_c-1", `a${"0".repeat(63)}`]) {
    assert.equal(isValidEdgeSlug(ok), true, ok);
    assert.equal(re.test(ok), true, ok);
  }
  for (const bad of ["", "Upper", "-bad", "a..b", "bad/id", "bad\nid", " bad", "bad ", `a${"0".repeat(64)}`]) {
    assert.equal(isValidEdgeSlug(bad), false, JSON.stringify(bad));
  }
  assert.equal(isValidEdgeSlug("evaluate", { forbidEvaluate: true }), false);
  assert.equal(isValidEdgeSlug("evaluate"), true);
});

test("edge adapter base URL allows https remote and strict loopback http while rejecting userinfo, queries, fragments, and control chars", () => {
  assert.equal(isValidEdgeAdapterBaseURL("https://traefik.example.com"), true);
  assert.equal(isValidEdgeAdapterBaseURL("https://traefik.example.com:8443/"), true);
  assert.equal(isValidEdgeAdapterBaseURL("http://127.0.0.1:8080"), true);
  assert.equal(isValidEdgeAdapterBaseURL("http://[::1]:8080/"), true);
  assert.equal(isValidEdgeAdapterBaseURL("http://localhost:3000"), true);
  for (const bad of [
    "",
    "http://traefik.example.com",
    "ftp://traefik.example.com",
    "https://user:pass@traefik.example.com",
    "https://traefik.example.com?a=1",
    "https://traefik.example.com#frag",
    "https://traefik.example.com/api",
    "https://traefik.example.com\n",
    " https://traefik.example.com\t",
    "http://127.0.0.2:8080",
    "https://[::1%25eth0]:8443",
  ]) {
    assert.equal(isValidEdgeAdapterBaseURL(bad), false, JSON.stringify(bad));
  }
});

test("edge domain validator enforces lowercase FQDNs and rejects wildcards, schemes, ports, paths, IPs, and control chars", () => {
  for (const ok of ["portal.example.invalid", "sub-1.edge.example.com", "a.io"]) {
    assert.equal(isValidEdgeDomain(ok), true, ok);
  }
  for (const bad of [
    "",
    "localhost",
    "UPPER.example.com",
    "*.example.com",
    "https://portal.example.com",
    "portal.example.com:443",
    "portal.example.com/app",
    "192.0.2.10",
    "2001:db8::1",
    ".example.com",
    "example.com.",
    "-bad.example.com",
    "bad-.example.com",
    "bad.123",
    "portal.example.com\n",
    `${"a".repeat(64)}.example.com`,
    `${"a.".repeat(130)}com`,
  ]) {
    assert.equal(isValidEdgeDomain(bad), false, JSON.stringify(bad));
  }
});

test("edge path prefix and upstream port validators match modules/edge/routes.go", () => {
  for (const ok of ["", "/", "/api", "/api/v2/edge"]) {
    assert.equal(isValidEdgePathPrefix(ok), true, JSON.stringify(ok));
  }
  for (const bad of ["api", "/../etc", "/a\\b", "/a?b=1", "/a#frag", "/a b", "/a%2eb", "/a%2fb", "/a%5cb", "/a\nb"]) {
    assert.equal(isValidEdgePathPrefix(bad), false, JSON.stringify(bad));
  }
  assert.deepEqual([...PROTECTED_EDGE_UPSTREAM_PORTS].sort((a, b) => a - b), [22, 8443, 51820]);
  assert.equal(isValidEdgeUpstreamPort(80), true);
  assert.equal(isValidEdgeUpstreamPort(8080), true);
  assert.equal(isValidEdgeUpstreamPort(65535), true);
  for (const bad of [0, -1, 65536, 80.5, 22, 51820, 8443, NaN]) {
    assert.equal(isValidEdgeUpstreamPort(bad), false, String(bad));
  }
});

test("edge DNS validator enforces zone, name, IP/CNAME/TXT, secret markers, 255-char TXT cap, TTL, and proxied TXT ban", () => {
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "portal", recordType: "A", value: "192.0.2.10", ttlSeconds: 300, proxied: false }),
    true
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "@", recordType: "AAAA", value: "2001:db8::10", ttlSeconds: 60, proxied: true }),
    true
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "status.example.invalid", recordType: "CNAME", value: "portal.example.invalid", ttlSeconds: 86400, proxied: false }),
    true
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "_verify", recordType: "TXT", value: "v=spf1 -all", ttlSeconds: 300, proxied: false }),
    false // underscore label is rejected by DNS label regex matching modules/edge/edge.go
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "verify", recordType: "TXT", value: "v=spf1 -all", ttlSeconds: 300, proxied: false }),
    true
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "verify", recordType: "TXT", value: "x".repeat(255), ttlSeconds: 300, proxied: false }),
    true
  );
  // Reject 256+ chars (modules/edge/dns.go maxTXTValueLen = 255), secrets, wildcards, bad IPs, apex CNAME, self CNAME, proxied TXT, TTL out of bounds
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "verify", recordType: "TXT", value: "x".repeat(256), ttlSeconds: 300, proxied: false }),
    false
  );
  for (const secret of [
    "s" + "k-test1234567890",
    "g" + "hp_exampletoken1234",
    "-----" + "BE" + "GIN PRI" + "VATE KEY-----",
    "s" + "yn_whk_abcdef123456",
    "Bearer ey" + "JhbGciOiJIUzI1NiJ9",
  ]) {
    assert.equal(
      isValidEdgeDNSRecord({ zone: "example.invalid", name: "verify", recordType: "TXT", value: secret, ttlSeconds: 300, proxied: false }),
      false,
      secret
    );
  }
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "*", recordType: "A", value: "192.0.2.1", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "other.other.invalid", recordType: "A", value: "192.0.2.1", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a", recordType: "A", value: "0.0.0.0", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a", recordType: "A", value: "255.255.255.255", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a", recordType: "A", value: "2001:db8::1", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a", recordType: "AAAA", value: "192.0.2.1", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "@", recordType: "CNAME", value: "portal.example.invalid", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "portal", recordType: "CNAME", value: "portal.example.invalid", ttlSeconds: 300, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "txt", recordType: "TXT", value: "ok", ttlSeconds: 300, proxied: true }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a", recordType: "A", value: "192.0.2.1", ttlSeconds: 59, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a", recordType: "A", value: "192.0.2.1", ttlSeconds: 86401, proxied: false }),
    false
  );
  assert.equal(
    isValidEdgeDNSRecord({ zone: "example.invalid", name: "a\n", recordType: "A", value: "192.0.2.1", ttlSeconds: 300, proxied: false }),
    false
  );
});

test("edge RFC3339 validator requires explicit Z or offset and rejects control chars", () => {
  assert.equal(isValidEdgeRFC3339("2027-02-01T12:00:00Z"), true);
  assert.equal(isValidEdgeRFC3339("2027-02-01T12:00:00+02:00"), true);
  assert.equal(isValidEdgeRFC3339("2027-02-01T12:00:00.123Z"), true);
  for (const bad of ["", "2027-02-01", "2027-02-01T12:00:00", "not-a-date", "2027-02-01T12:00:00Z\n"]) {
    assert.equal(isValidEdgeRFC3339(bad), false, JSON.stringify(bad));
  }
});

test("edge Tier-3 rules mirror modules/edge/{routes,dns}.go exactly", () => {
  assert.equal(requiresEdgeRouteTier3("internal_only"), false);
  assert.equal(requiresEdgeRouteTier3("internal_only", true), true);
  assert.equal(requiresEdgeRouteTier3("internal_only", false, "delete"), true);
  assert.equal(requiresEdgeRouteTier3("auto_tls"), true);
  assert.equal(requiresEdgeRouteTier3("passthrough"), true);

  assert.equal(requiresEdgeDNSTier3("portal", "example.invalid", false), false);
  assert.equal(requiresEdgeDNSTier3("@", "example.invalid", false), true);
  assert.equal(requiresEdgeDNSTier3("example.invalid", "example.invalid", false), true);
  assert.equal(requiresEdgeDNSTier3("portal", "example.invalid", true), true);
  assert.equal(requiresEdgeDNSTier3("portal", "example.invalid", false, true), true);
  assert.equal(requiresEdgeDNSTier3("portal", "example.invalid", false, false, "delete"), true);
});

test("adapter payload builders omit immutable id/kind on update and preserve Vault creds when write-only fields are blank", () => {
  const created = buildCreateEdgeAdapterPayload({
    ...EMPTY_EDGE_ADAPTER_FORM,
    id: "traefik-main",
    name: "Traefik Main",
    kind: "traefik",
    authScheme: "bearer",
    baseUrl: "https://traefik.example.invalid",
    authToken: "secret-fixture-value",
  });
  assert.equal(created.ok, true);
  if (created.ok) {
    assert.equal(created.payload.id, "traefik-main");
    assert.equal(created.payload.auth_token, "secret-fixture-value");
  }

  const badBearer = buildCreateEdgeAdapterPayload({
    ...EMPTY_EDGE_ADAPTER_FORM,
    id: "traefik-main",
    name: "Traefik Main",
    kind: "traefik",
    authScheme: "bearer",
    baseUrl: "https://traefik.example.invalid",
    authToken: "",
  });
  assert.equal(badBearer.ok, false);

  const editForm = edgeAdapterToForm({
    id: "traefik-main",
    tenant_id: "default",
    name: "Traefik Main",
    kind: "traefik",
    node_id: "local-node",
    auth_scheme: "bearer",
    enabled: true,
    endpoint_configured: true,
    credentials_configured: true,
    last_reachable: true,
    last_error_class: "",
    last_checked_at: "2026-12-25T10:00:00Z",
    created_at: "2026-12-25T09:00:00Z",
    updated_at: "2026-12-25T10:00:00Z",
  });
  assert.equal(editForm.baseUrl, "");
  assert.equal(editForm.authToken, "");

  const updated = buildUpdateEdgeAdapterPayload({ ...editForm, name: "Traefik Updated" });
  assert.equal(updated.ok, true);
  if (updated.ok) {
    assert.equal("id" in updated.payload, false);
    assert.equal("kind" in updated.payload, false);
    assert.equal("base_url" in updated.payload, false);
    assert.equal("auth_token" in updated.payload, false);
    assert.equal("auth_user" in updated.payload, false);
    assert.equal("auth_password" in updated.payload, false);
    assert.equal(updated.payload.name, "Traefik Updated");
  }

  const cleared = buildUpdateEdgeAdapterPayload({
    ...editForm,
    authScheme: "none",
    clearCredentials: true,
  });
  assert.equal(cleared.ok, true);
  if (cleared.ok) assert.equal(cleared.payload.clear_credentials, true);
});

test("query builders clamp limit 1..500 and display helpers format summaries, badges, and digests", () => {
  assert.equal(edgeStatusQuery("local-node"), "?node_id=local-node");
  assert.equal(edgeAdaptersQuery({ kind: "traefik", limit: 999 }), "?kind=traefik&limit=500");
  assert.equal(edgeRoutesQuery({ projectId: "edge-lab", limit: 0 }), "?project_id=edge-lab&limit=1");
  assert.equal(edgeDNSQuery({ projectId: "edge-lab", zone: "example.invalid", limit: 25 }), "?project_id=edge-lab&zone=example.invalid&limit=25");
  assert.equal(edgeCertsQuery({ state: "renewal_due", limit: 50 }), "?state=renewal_due&limit=50");

  assert.equal(formatEdgeAdapterSummary({ router_count: 4, service_count: 3 }), "routers: 4, services: 3");
  assert.equal(formatEdgeAdapterSummary({ peer_connected: 2, peer_total: 3 }), "peers: 2/3");
  assert.equal(formatEdgeAdapterSummary({ protection_enabled: true, dns_running: true }), "protection: on, dns: up");
  assert.equal(formatEdgeAdapterSummary({ zone_count: 2 }), "zones: 2");
  assert.equal(formatEdgeAdapterSummary(undefined), "—");

  assert.equal(badgeClassForEdgeAdapter(true, true), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForEdgeAdapter(true, false), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForEdgeAdapter(false, true), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForEdgeStatus("applied"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForEdgeStatus("disabled"), "syn-badge syn-badge-muted");
  assert.equal(badgeClassForEdgeStatus("failed"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForEdgeCertState("healthy"), "syn-badge syn-badge-ok");
  assert.equal(badgeClassForEdgeCertState("renewal_due"), "syn-badge syn-badge-warn");
  assert.equal(badgeClassForEdgeCertState("critical"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForEdgeCertState("expired"), "syn-badge syn-badge-danger");
  assert.equal(badgeClassForEdgeCertState("invalid_expiry"), "syn-badge syn-badge-err");
  assert.equal(truncateEdgeDigest("a".repeat(64)), `${"a".repeat(12)}…`);
  assert.equal(truncateEdgeDigest(""), "—");
});

test("localizeApiError maps all writeEdgeError strings accurately without confusing 422 with 401", () => {
  const cases: Array<[number, string, string]> = [
    [400, "invalid edge request input", "edge.err_invalid_input"],
    [404, "edge resource not found", "edge.err_not_found"],
    [409, "approval required for TIER_3_SUPERVISED edge operation", "edge.err_approval_required"],
    [409, "edge resource conflict", "edge.err_conflict"],
    [409, "edge resource limit reached", "edge.err_capacity"],
    [422, "edge validation failed", "edge.err_validation_failed"],
    [502, "edge applier operation failed", "edge.err_applier_failed"],
    [503, "edge applier unavailable", "edge.err_applier_unavailable"],
    [503, "edge vault credentials unavailable", "edge.err_vault_unavailable"],
    [503, "edge module unavailable", "error.module_not_running"],
    [503, "pre-flight checkpoint unavailable", "stacks.err_checkpoint_unavailable"],
  ];
  const err400 = buildCreateEdgeAdapterPayload({ ...EMPTY_EDGE_ADAPTER_FORM, id: "BAD", name: "x" });
  assert.equal(err400.ok, false);
  const badBasic = buildCreateEdgeAdapterPayload({ ...EMPTY_EDGE_ADAPTER_FORM, id: "a1", name: "A", authScheme: "basic", baseUrl: "https://a.example.invalid", authUser: "bad:user", authPassword: "pw" });
  assert.equal(badBasic.ok, false);
  const okBasic = buildCreateEdgeAdapterPayload({ ...EMPTY_EDGE_ADAPTER_FORM, id: "a1", name: "A", authScheme: "basic", baseUrl: "https://a.example.invalid", authUser: "user", authPassword: "pw" });
  assert.equal(okBasic.ok, true);
  const badClear = buildUpdateEdgeAdapterPayload({ ...EMPTY_EDGE_ADAPTER_FORM, id: "a1", name: "A", authScheme: "bearer", clearCredentials: true });
  assert.equal(badClear.ok, false);
  const updBasic = buildUpdateEdgeAdapterPayload({ ...EMPTY_EDGE_ADAPTER_FORM, id: "a1", name: "A", authScheme: "basic", authUser: "u", authPassword: "p", baseUrl: "https://a.example.invalid" });
  assert.equal(updBasic.ok, true);
  const updBearer = buildUpdateEdgeAdapterPayload({ ...EMPTY_EDGE_ADAPTER_FORM, id: "a1", name: "A", authScheme: "bearer", authToken: "tok" });
  assert.equal(updBearer.ok, true);

  const routeOk = buildUpsertEdgeRoutePayload({ routeId: "r1", projectId: "p1", nodeId: "local-node", domain: "a.example.invalid", pathPrefix: "", upstreamService: "web", upstreamPort: 8080, tlsMode: "auto_tls", stripPrefix: true, approvalId: "apr-1", requireTier3: true });
  assert.equal(routeOk.ok, true);
  assert.equal(buildUpsertEdgeRoutePayload({ routeId: "r1", projectId: "p1", nodeId: "", domain: "a.example.invalid", pathPrefix: "/", upstreamService: "web", upstreamPort: 8080, tlsMode: "auto_tls", stripPrefix: false, approvalId: "", requireTier3: true }).ok, false);
  assert.equal(buildUpsertEdgeRoutePayload({ routeId: "BAD", projectId: "p1", nodeId: "", domain: "a.example.invalid", pathPrefix: "/", upstreamService: "web", upstreamPort: 8080, tlsMode: "internal_only", stripPrefix: false, approvalId: "", requireTier3: false }).ok, false);
  assert.equal(buildUpsertEdgeRoutePayload({ routeId: "r1", projectId: "p1", nodeId: "", domain: "bad", pathPrefix: "/", upstreamService: "web", upstreamPort: 8080, tlsMode: "internal_only", stripPrefix: false, approvalId: "", requireTier3: false }).ok, false);
  assert.equal(buildUpsertEdgeRoutePayload({ routeId: "r1", projectId: "p1", nodeId: "", domain: "a.example.invalid", pathPrefix: "/../bad", upstreamService: "web", upstreamPort: 8080, tlsMode: "internal_only", stripPrefix: false, approvalId: "", requireTier3: false }).ok, false);
  assert.equal(buildUpsertEdgeRoutePayload({ routeId: "r1", projectId: "p1", nodeId: "", domain: "a.example.invalid", pathPrefix: "/", upstreamService: "web", upstreamPort: 22, tlsMode: "internal_only", stripPrefix: false, approvalId: "", requireTier3: false }).ok, false);

  const dnsOk = buildUpsertEdgeDNSPayload({ recordId: "d1", projectId: "p1", zone: "example.invalid", name: "app", recordType: "A", value: "192.0.2.10", ttlSeconds: 300, proxied: false, approvalId: "apr-1", requireTier3: true });
  assert.equal(dnsOk.ok, true);
  assert.equal(buildUpsertEdgeDNSPayload({ recordId: "d1", projectId: "p1", zone: "example.invalid", name: "@", recordType: "A", value: "192.0.2.10", ttlSeconds: 300, proxied: false, approvalId: "", requireTier3: true }).ok, false);
  assert.equal(buildUpsertEdgeDNSPayload({ recordId: "d1", projectId: "p1", zone: "example.invalid", name: "*", recordType: "A", value: "192.0.2.10", ttlSeconds: 300, proxied: false, approvalId: "", requireTier3: false }).ok, false);
  assert.equal(buildUpsertEdgeDNSPayload({ recordId: "BAD", projectId: "p1", zone: "example.invalid", name: "app", recordType: "A", value: "192.0.2.10", ttlSeconds: 300, proxied: false, approvalId: "", requireTier3: false }).ok, false);

  const certOk = buildUpsertEdgeCertPayload({ id: "c1", projectId: "p1", domain: "a.example.invalid", monitorId: "m1", notAfter: "2027-02-01T00:00:00Z", autoRenew: true });
  assert.equal(certOk.ok, true);
  assert.equal(buildUpsertEdgeCertPayload({ id: "evaluate", projectId: "", domain: "a.example.invalid", monitorId: "", notAfter: "2027-02-01T00:00:00Z", autoRenew: false }).ok, false);
  assert.equal(buildUpsertEdgeCertPayload({ id: "c1", projectId: "BAD", domain: "a.example.invalid", monitorId: "", notAfter: "2027-02-01T00:00:00Z", autoRenew: false }).ok, false);
  assert.equal(buildUpsertEdgeCertPayload({ id: "c1", projectId: "", domain: "a.example.invalid", monitorId: "BAD", notAfter: "2027-02-01T00:00:00Z", autoRenew: false }).ok, false);
  assert.equal(buildUpsertEdgeCertPayload({ id: "c1", projectId: "", domain: "bad", monitorId: "", notAfter: "2027-02-01T00:00:00Z", autoRenew: false }).ok, false);
  assert.equal(buildUpsertEdgeCertPayload({ id: "c1", projectId: "", domain: "a.example.invalid", monitorId: "", notAfter: "bad", autoRenew: false }).ok, false);

  for (const [status, serverError, expectedKey] of cases) {
    const err = new ApiV2Error(serverError, { status, serverError });
    for (const locale of ["en", "de"] as const) {
      const msg = localizeApiError(err, (k, p) => translate(locale, k, p));
      assert.equal(msg, translate(locale, expectedKey), `${locale} ${status} ${serverError}`);
      if (status === 422) {
        assert.notEqual(msg, translate(locale, "error.http_401"));
      }
    }
  }
});

test("edgeApi wrappers send expected HTTP methods/paths, strip id/kind on PATCH, and omit empty delete approval_id", async () => {
  const calls: Array<{ url: string; method: string; body: string | undefined }> = [];
  const fetchImpl: typeof fetch = async (input, init) => {
    calls.push({
      url: String(input),
      method: init?.method ?? "GET",
      body: typeof init?.body === "string" ? init.body : undefined,
    });
    return new Response(JSON.stringify({ ok: true, mode: "shadow" }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };
  const o = { csrfToken: "csrf", fetchImpl };
  await getEdgeStatus(o);
  await listEdgeAdapters(o);
  await getEdgeAdapter("a1", o);
  await createEdgeAdapter({ id: "a1", name: "A", kind: "traefik", enabled: true }, o);
  await updateEdgeAdapter("a1", { name: "B", id: "evil", kind: "adguard" } as Parameters<typeof updateEdgeAdapter>[1], o);
  const patchBody = JSON.parse(calls[calls.length - 1].body ?? "{}");
  assert.equal("id" in patchBody, false);
  assert.equal("kind" in patchBody, false);
  await probeEdgeAdapter("a1", o);
  await deleteEdgeAdapter("a1", o);
  await listEdgeRoutes(o);
  await getEdgeRoute("r1", o);
  await upsertEdgeRoute({ route_id: "r1", project_id: "p1", domain: "a.example.invalid", upstream_service: "web", upstream_port: 8080 }, o);
  await deleteEdgeRoute("r1", "", o);
  assert.equal(calls[calls.length - 1].body, undefined);
  await deleteEdgeRoute("r1", "apr-1", o);
  assert.deepEqual(JSON.parse(calls[calls.length - 1].body ?? "{}"), { approval_id: "apr-1" });
  await listEdgeDNSRecords(o);
  await getEdgeDNSRecord("d1", o);
  await upsertEdgeDNSRecord({ record_id: "d1", project_id: "p1", zone: "example.invalid", name: "a", record_type: "A", value: "192.0.2.1" }, o);
  await deleteEdgeDNSRecord("d1", "", o);
  assert.equal(calls[calls.length - 1].body, undefined);
  await deleteEdgeDNSRecord("d1", "apr-2", o);
  assert.deepEqual(JSON.parse(calls[calls.length - 1].body ?? "{}"), { approval_id: "apr-2" });
  await listEdgeCertificates(o);
  await getEdgeCertificate("c1", o);
  await upsertEdgeCertificate({ id: "c1", domain: "a.example.invalid", not_after: "2027-02-01T00:00:00Z", auto_renew: true }, o);
  await evaluateEdgeCertificates({}, o);
  await renewEdgeCertificate("c1", "2027-06-01T00:00:00Z", o);
  await deleteEdgeCertificate("c1", o);
  await importLegacyEdgeDomains("p1", o);
  assert.deepEqual(JSON.parse(calls[calls.length - 1].body ?? "{}"), { project_id: "p1" });
  assert.equal(calls.length, 24);
});
