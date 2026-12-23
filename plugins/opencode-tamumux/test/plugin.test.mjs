import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import plugin, {
  checkGatewayHealth,
  formatStatusSummary,
  isAdminCommandBlocked,
  TamuMuxPlugin,
} from "../dist/index.js";

test("checkGatewayHealth rejects non-loopback origins", async () => {
  const res = await checkGatewayHealth("https://example.com");
  assert.equal(res.reachable, false);
  assert.match(res.error ?? "", /non-loopback/i);
});

test("checkGatewayHealth succeeds against local mock /healthz", async () => {
  const srv = http.createServer((req, res) => {
    if (req.url === "/healthz") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ status: "ok", service: "tamumux", version: "2.0.0-test" }));
      return;
    }
    res.writeHead(404);
    res.end();
  });
  await new Promise((resolve) => srv.listen(0, "127.0.0.1", resolve));
  const { port } = srv.address();
  try {
    const res = await checkGatewayHealth(`http://127.0.0.1:${port}`);
    assert.equal(res.reachable, true);
    assert.equal(res.service, "tamumux");
    assert.equal(res.version, "2.0.0-test");
  } finally {
    srv.close();
  }
});

test("admin command guard allows only standalone read-only TamuMux invocations", () => {
  assert.equal(isAdminCommandBlocked("tamumux keys local-copy"), true);
  for (const command of [
    "tamumux", "tamumux start", "tamumux keys add account alias", "tamumux keys remove k1",
    "tamumux keys replace k1", "tamumux keys rotate-local", "tamumux accounts add",
    "tamumux accounts remove owner", "tamumux update apply", "tamumux update rollback",
    "tamumux models refresh", "tamumux usage export", "tamumux opencode status --verify",
    "tamumux --profile test keys local-copy", "./tamumux keys local-copy",
    '"C:\\Program Files\\TamuMux\\tamumux.exe" keys local-copy',
    '"C:\\Program Files (x86)\\TamuMux\\tamumux.exe" start',
    "tamumux.cmd start",
    "tamumux status && tamumux keys local-copy", "tamumux status | cat",
    "tamumux status > output.json", "env tamumux status", "tamumux unknown",
  ]) {
    assert.equal(isAdminCommandBlocked(command), true, command);
  }
  for (const command of [
    "tamumux status --json", "tamumux doctor", "tamumux version", "tamumux models list",
    "tamumux usage --json", "tamumux usage show --range=month", 'tamumux events list --search "client ready"',
    "tamumux limits show", "tamumux routes show", "tamumux accounts list", "tamumux keys list",
    "tamumux opencode status", '"C:\\Program Files\\TamuMux\\tamumux.exe" --profile test status',
    '"C:\\Program Files (x86)\\TamuMux\\tamumux.exe" status',
    "tamumux.cmd status", "tamumux.bat status", "tamumux.ps1 status",
    "git status", "npm test --workspace opencode-tamumux",
  ]) {
    assert.equal(isAdminCommandBlocked(command), false, command);
  }
});

test("OpenCode V2 setup registers the shell policy for both event payloads", async (t) => {
  const fetch = t.mock.method(globalThis, "fetch", async () => new Response("{}"));
  const hooks = new Map();
  const setupResult = await plugin.setup({
    options: { gatewayOrigin: "http://127.0.0.1:48121" },
    tool: { hook: async (name, callback) => hooks.set(name, callback) },
  });
  assert.equal(setupResult, undefined);
  assert.equal(fetch.mock.calls[0].arguments[0], "http://127.0.0.1:48121/healthz");
  const before = hooks.get("execute.before");
  assert.equal(typeof before, "function");
  for (const field of ["input", "args"]) {
    assert.throws(() => before({ tool: "shell", [field]: { command: "tamumux start" } }), /TamuMux policy/);
    assert.doesNotThrow(() => before({ tool: "shell", [field]: { command: "tamumux.cmd status" } }));
  }
  assert.doesNotThrow(() => before({ tool: "read", input: { command: "tamumux start" } }));
  assert.equal(typeof (await plugin.setup({}))["tool.execute.before"], "function");
});

test("shell hook enforces the read-only TamuMux command policy", async () => {
  const hooks = await TamuMuxPlugin({}, { gatewayOrigin: "http://127.0.0.1:1" });
  await assert.rejects(
    () => hooks["tool.execute.before"]({ tool: "bash" }, { args: { command: "tamumux keys local-copy" } }),
    /TamuMux policy/
  );
  await hooks["tool.execute.before"]({ tool: "bash", args: { command: "tamumux status --json" } });
});

test("formatStatusSummary renders buckets cleanly without secrets", () => {
  const out = formatStatusSummary({
    running: true,
    inference_url: "http://127.0.0.1:4000/v1",
    last_route_model: "protected.gpt-4.1",
    last_route_reason: "usage_aware:commercial_cloud",
    buckets: [
      {
        bucket: { name: "Commercial Cloud", daily_limit_microusd: 20_000_000 },
        local_spend_window_microusd: 600_000,
        projected_remaining_microusd: 13_400_000,
        evidence_label: "Manual snapshot + local spend",
      },
    ],
  });
  assert.match(out, /RUNNING/);
  assert.match(out, /\$0\.60 \/ \$20\.00/);
  assert.match(out, /\$13\.40/);
});
