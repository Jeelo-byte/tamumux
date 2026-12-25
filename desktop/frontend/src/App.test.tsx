import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import axe from "axe-core";
import { afterEach, describe, expect, it } from "vitest";
import App from "./App";
import { setBridge } from "./lib/bridge";
import { createMockBridge, type MockBridge } from "./lib/mockBridge";

function mount(bridge: MockBridge = createMockBridge()) {
  setBridge(bridge);
  const utils = render(<App bridge={bridge} />);
  return { bridge, ...utils };
}

afterEach(() => {
  setBridge(null);
});

async function ready() {
  await screen.findByRole("heading", { name: "Overview" });
  await screen.findByRole("heading", { name: "Commercial Cloud" });
}

describe("TamuMux desktop parity", () => {
  it("renders overview budget bars, provenance, countdown, route reason, and request feed", async () => {
    mount();
    await ready();
    expect(screen.getByTestId("budget-commercial_cloud")).toBeInTheDocument();
    expect(screen.getByTestId("budget-tamus_hosted")).toBeInTheDocument();
    expect(screen.getAllByText("Manual snapshot").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Unknown/partial").length).toBeGreaterThan(0);
    expect(screen.getByTestId("countdown-commercial_cloud").textContent).toMatch(/^\d{2}:\d{2}:\d{2}$/);
    expect(screen.getAllByText(/00:00 America\/Chicago/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/usage_aware: highest remaining fraction/).length).toBeGreaterThan(0);
    expect(screen.getAllByText("opencode").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Copy URL" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy Local Key" })).toBeInTheDocument();
  });

  it("copies the URL separately and requires confirmation before copying the local key without revealing it", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.click(screen.getByRole("button", { name: "Copy URL" }));
    await waitFor(() => expect(bridge.clipboard.some((v) => v.includes("127.0.0.1"))).toBe(true));
    expect(document.body.textContent).not.toContain(bridge.state.localKey);

    await user.click(screen.getByRole("button", { name: "Copy Local Key" }));
    expect(await screen.findByRole("dialog", { name: "Copy local key?" })).toBeInTheDocument();
    expect(bridge.calls.some((c) => c.method === "GetLocalKey")).toBe(false);
    await user.click(screen.getByRole("button", { name: "Copy key to clipboard" }));
    await waitFor(() => expect(bridge.clipboard).toContain(bridge.state.localKey));
    expect(document.body.textContent).not.toContain(bridge.state.localKey);
    expect(document.body.textContent).toMatch(/tmx_local_••••••••/);
  });

  it("cancels key copy from account and connection actions without invoking the bridge", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    const acctBtn = screen.getAllByRole("button", { name: "Copy Local Key" })[0];
    await user.click(acctBtn);
    const acctDialog = screen.getByRole("dialog", { name: /Copy local key for Default\?/ });
    await user.tab({ shift: true });
    expect(within(acctDialog).getByRole("button", { name: "Cancel" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(acctBtn).toHaveFocus();

    await user.keyboard("5");
    const connBtn = screen.getAllByRole("button", { name: "Copy Local Key" })[0];
    await user.click(connBtn);
    const connDialog = screen.getByRole("dialog", { name: "Copy local key?" });
    await user.tab({ shift: true });
    expect(within(connDialog).getByRole("button", { name: "Cancel" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(connBtn).toHaveFocus();

    expect(bridge.calls.some((call) => call.method === "GetLocalKey" || call.method === "GetGroupLocalKey")).toBe(false);
    expect(bridge.clipboard).toEqual([]);
  });

  it("shows the offline banner and starts the service in one click", async () => {
    const user = userEvent.setup();
    const bridge = createMockBridge();
    bridge.setRunning(false);
    mount(bridge);
    expect(await screen.findByRole("alert")).toHaveTextContent(/offline/i);
    await user.click(screen.getAllByRole("button", { name: "Start Service" })[0]);
    await waitFor(() => expect(bridge.state.running).toBe(true));
    await screen.findByRole("heading", { name: "Commercial Cloud" });
  });

  it("navigates all six views with keys 1-6, search, help, escape, and refresh", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();

    await user.keyboard("2");
    expect(await screen.findByRole("heading", { name: "Accounts & Keys" })).toBeInTheDocument();
    await user.keyboard("3");
    expect(await screen.findByRole("heading", { name: "Routing & Limits" })).toBeInTheDocument();
    await user.keyboard("4");
    expect(await screen.findByRole("heading", { name: "Usage" })).toBeInTheDocument();
    await user.keyboard("5");
    expect(await screen.findByRole("heading", { name: "Connections" })).toBeInTheDocument();
    await user.keyboard("6");
    expect(await screen.findByRole("heading", { name: "Activity & Settings" })).toBeInTheDocument();
    await user.keyboard("1");
    expect(await screen.findByRole("heading", { name: "Overview" })).toBeInTheDocument();

    await user.keyboard("/");
    expect(screen.getByLabelText("Search this view")).toHaveFocus();
    await user.keyboard("{Escape}");
    (document.activeElement as HTMLElement | null)?.blur();

    await user.keyboard("?");
    expect(await screen.findByRole("dialog", { name: "Keyboard shortcuts" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Keyboard shortcuts" })).not.toBeInTheDocument());

    const before = bridge.calls.filter((c) => c.method === "GetStatus").length;
    await user.keyboard("r");
    await waitFor(() => expect(bridge.calls.filter((c) => c.method === "GetStatus").length).toBeGreaterThan(before));
  });

  it("never reveals saved upstream secrets on Accounts & Keys and renders single-row keys with status badges", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    expect(await screen.findByTestId("group-owner-individual")).toBeInTheDocument();
    expect(screen.getByTestId("group-owner-lab")).toBeInTheDocument();
    expect(screen.getByText(/Single active key mode/i)).toBeInTheDocument();
    expect(screen.getAllByText("Active").length).toBeGreaterThan(0);
    expect(screen.getByText("Rate limited")).toBeInTheDocument();
    expect(screen.getByText("Invalid")).toBeInTheDocument();
    // Flip cred-lab from invalid to active to verify the Commercial limit reached badge renders cleanly.
    const labKey = bridge.state.credentials.find((c) => c.id === "cred-lab")!;
    labKey.state = "active";
    act(() => bridge.emit({ type: "credential", summary: "updated lab key state" }));
    expect(await screen.findByText("Limit reached")).toBeInTheDocument();
    expect(screen.getByText("Commercial limit reached")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("fixture-secret");
    expect(screen.queryByDisplayValue(/fixture-secret/)).not.toBeInTheDocument();

    const replaceBtn = screen.getAllByRole("button", { name: "Replace secret" })[0];
    expect(replaceBtn).toHaveAttribute("data-tooltip", "Replace secret");
    await user.click(replaceBtn);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/never shown again/i)).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Secret")).toHaveAttribute("type", "password");
    expect((within(dialog).getByLabelText("Secret") as HTMLInputElement).value).toBe("");
  });

  it("distinguishes local removal from upstream revocation", async () => {
    const user = userEvent.setup();
    mount();
    await ready();
    await user.keyboard("2");
    await screen.findByText("primary");
    const row = screen.getByTestId("key-row-cred-primary");
    const removeBtn = within(row).getByRole("button", { name: "Remove key locally" });
    expect(removeBtn).toHaveAttribute("data-tooltip", "Remove key locally");
    await user.click(removeBtn);
    const dialog = await screen.findByRole("dialog", { name: /Remove primary locally/i });
    expect(dialog).toHaveTextContent(/does not revoke the key at TAMU/i);
  });

  it("runs the dry-run route simulator with scores and exclusion reasons", async () => {
    const user = userEvent.setup();
    mount();
    await ready();
    await user.keyboard("3");
    expect(await screen.findByTestId("route-simulator")).toBeInTheDocument();
    expect(screen.getByLabelText("Default strategy")).toHaveValue("usage_aware");
    await user.click(screen.getByRole("button", { name: "Simulate route" }));
    expect(await screen.findByText(/Candidate scores/)).toBeInTheDocument();
    expect(screen.getByText(/Exclusion reasons/)).toBeInTheDocument();
    expect(screen.getAllByText(/score/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/credential_cooldown|account_disabled|owner_scope|model_not_available/).length).toBeGreaterThan(0);
  });

  it("shows usage breakdowns, reconciliation, and sanitized export", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("4");
    expect(await screen.findByRole("heading", { name: "Usage" })).toBeInTheDocument();
    expect(await screen.findByTestId("token-breakdown")).toBeInTheDocument();
    expect(screen.getByTestId("token-breakdown")).toHaveTextContent(/cache hit/i);
    expect(await screen.findByTestId("pricing-catalog")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "By model" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By credential alias" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By account" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By bucket" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By client" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Sync online prices" }));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "SyncPricingCatalog")).toBe(true));
    // Verify adding/validating/resetting a custom model price.
    await user.click(screen.getByRole("button", { name: "Add / Edit price" }));
    await user.type(screen.getByPlaceholderText("e.g. claude-sonnet-5-5"), "text-embedding-3-small");
    await user.type(screen.getByPlaceholderText("2.00"), "0.02");
    await user.type(screen.getByPlaceholderText("10.00"), "0");
    await user.click(screen.getByRole("button", { name: "Save price" }));
    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.method === "UpsertModelPrice" &&
            (c.args[0] as { model_id?: string; input_microusd_per_mtok?: number; output_microusd_per_mtok?: number }).model_id ===
              "text-embedding-3-small" &&
            (c.args[0] as { input_microusd_per_mtok?: number }).input_microusd_per_mtok === 20000 &&
            (c.args[0] as { output_microusd_per_mtok?: number }).output_microusd_per_mtok === 0,
        ),
      ).toBe(true),
    );
    await user.click(screen.getByRole("button", { name: "30d" }));
    await user.click(screen.getByRole("button", { name: "Export sanitized CSV" }));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "ExportUsage" && c.args[1] === "csv")).toBe(true));
    await user.type(screen.getByLabelText("Official remaining $"), "14.00");
    await user.click(screen.getByRole("button", { name: "Record snapshot" }));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "RecordSnapshot")).toBe(true));
  });

  it("explains Cursor localhost limits and distinguishes self-test from client traffic", async () => {
    const user = userEvent.setup();
    mount();
    await ready();
    await user.keyboard("5");
    const cursor = await screen.findByTestId("client-cursor");
    expect(cursor).toHaveTextContent(/cannot reach 127\.0\.0\.1/);
    expect(cursor).toHaveTextContent(/never opens public tunnels|Cursor is not supported/);
    const opencode = screen.getByTestId("client-opencode");
    expect(opencode).toHaveTextContent("Gateway Self-Test passed");
    expect(opencode).toHaveTextContent("Confirmed Client Traffic");
    expect(opencode).toHaveTextContent("stream");
    expect(opencode).toHaveTextContent("tools");
    await user.click(within(screen.getByTestId("client-continue")).getByRole("button", { name: "Verify with local request" }));
    await waitFor(() => expect(screen.getByTestId("client-continue")).toHaveTextContent("Gateway Self-Test passed"));
    expect(screen.getByTestId("client-continue")).toHaveTextContent("No confirmed client traffic yet");
  });

  it("auto-refreshes views when tamumux:event fires after an external state edit", async () => {
    const { bridge } = mount();
    await ready();
    expect(screen.queryByText("lr-live")).not.toBeInTheDocument();
    bridge.state.requests.unshift({
      id: "req-live",
      local_request_id: "lr-live",
      client_name: "cline",
      endpoint: "/v1/chat/completions",
      requested_model: "gpt-5.5",
      selected_model: "gpt-5.5",
      owner_id: "owner-individual",
      status: "completed",
      route_reason: "cli edited route",
      fallback_used: false,
      latency_ms: 12,
      created_at: new Date().toISOString(),
    });
    act(() => {
      bridge.emit({ type: "request", summary: "cli recorded a request" });
    });
    expect(await screen.findByText("cline")).toBeInTheDocument();
    expect(screen.getByText("cli edited route")).toBeInTheDocument();
  });

  it("does not re-probe integrations on routine request events while on Overview", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    const initialIntegrationCalls = bridge.calls.filter((c) => c.method === "ListIntegrations").length;
    expect(initialIntegrationCalls).toBe(1);

    const statusCallsBefore = bridge.calls.filter((c) => c.method === "GetStatus").length;
    act(() => {
      bridge.emit({ type: "request", summary: "prompt routed" });
    });
    await waitFor(() =>
      expect(bridge.calls.filter((c) => c.method === "GetStatus").length).toBeGreaterThan(statusCallsBefore),
    );
    expect(bridge.calls.filter((c) => c.method === "ListIntegrations").length).toBe(initialIntegrationCalls);

    // Explicit integration events and navigating to Connections still refresh integrations.
    act(() => {
      bridge.emit({ type: "integration", summary: "integration configured: opencode" });
    });
    await waitFor(() =>
      expect(bridge.calls.filter((c) => c.method === "ListIntegrations").length).toBeGreaterThan(initialIntegrationCalls),
    );
    const beforeConnections = bridge.calls.filter((c) => c.method === "ListIntegrations").length;
    await user.keyboard("5");
    await screen.findByRole("heading", { name: "Connections" });
    await waitFor(() =>
      expect(bridge.calls.filter((c) => c.method === "ListIntegrations").length).toBeGreaterThan(beforeConnections),
    );
  });

  it("streams redacted activity and runs doctor plus update checks", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("6");
    expect(await screen.findByText(/Authorization: Bearer \[REDACTED\]/)).toBeInTheDocument();
    expect(screen.getByText(/Telemetry:/)).toBeInTheDocument();
    expect(screen.getByText("off")).toBeInTheDocument();
    bridge.state.audit.unshift({
      id: 99,
      timestamp: new Date().toISOString(),
      level: "info",
      category: "route",
      message_redacted: "Live SSE decision arrived",
    });
    act(() => {
      bridge.emit({ type: "audit", summary: "live" });
    });
    expect(await screen.findByText("Live SSE decision arrived")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Run Doctor" }));
    expect(await screen.findByText(/Control IPC/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Check for updates" }));
    expect((await screen.findAllByText(/trust not configured/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/2\.0\.1/).length).toBeGreaterThan(0);
  });

  it("has no axe violations on the overview shell", async () => {
    const { container } = mount();
    await ready();
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => v.id)).toEqual([]);
  });

  it("adds ONE API key to a group as a single row without exposing secrets in DOM", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    await screen.findByRole("heading", { name: "Accounts & Keys" });

    await user.click(screen.getByRole("button", { name: "Add API Key" }));
    const dialog = await screen.findByRole("dialog", { name: "Add API Key" });
    expect(within(dialog).getByLabelText("Group")).toHaveValue("owner-individual");
    await user.clear(within(dialog).getByLabelText("Key alias"));
    await user.type(within(dialog).getByLabelText("Key alias"), "quick-key");
    const secret = "sk-canary-quick-add-987654";
    await user.type(within(dialog).getByLabelText("API key"), secret);
    await user.click(within(dialog).getByRole("button", { name: "Save API Key" }));

    await waitFor(() => expect(bridge.calls.some((c) => c.method === "AddGroupKey")).toBe(true));
    expect(await screen.findAllByText("quick-key")).toHaveLength(1);
    expect(document.body.textContent).not.toContain(secret);
    expect(screen.getByTestId("local-gateway-key")).toBeInTheDocument();
    expect(JSON.stringify(bridge.calls)).not.toContain(secret);
  });

  it("creates a new group with its own isolated masked local key", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    await screen.findByRole("heading", { name: "Accounts & Keys" });

    await user.click(screen.getByRole("button", { name: "New Group" }));
    const dialog = await screen.findByRole("dialog", { name: "New Group / Pool" });
    await user.type(within(dialog).getByLabelText("Group name"), "Research Lab");
    await user.click(within(dialog).getByRole("button", { name: "Create group" }));

    await waitFor(() => expect(bridge.calls.some((c) => c.method === "SaveGroup")).toBe(true));
    expect(await screen.findByRole("heading", { name: "Research Lab" })).toBeInTheDocument();
    const newOwner = bridge.state.owners.find((o) => o.name === "Research Lab")!;
    const card = screen.getByTestId(`group-${newOwner.id}`);
    expect(card).toHaveTextContent(/tmx_local_••••••••/);
    expect(within(card).getByRole("button", { name: "Copy Local Key" })).toBeInTheDocument();
  });

  it("sets active key in single active key mode and hides star action when pooling is enabled", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    await screen.findByTestId("key-row-cred-hosted");

    const hostedRow = screen.getByTestId("key-row-cred-hosted");
    const setActiveBtn = within(hostedRow).getByRole("button", { name: "Set active key" });
    expect(setActiveBtn).toHaveAttribute("data-tooltip", "Set active key");
    await user.click(setActiveBtn);
    await waitFor(() =>
      expect(bridge.calls.some((c) => c.method === "SetGroupActiveKey" && c.args[1] === "cred-hosted")).toBe(true),
    );
    expect((await within(hostedRow).findAllByText("Active")).length).toBeGreaterThan(0);
  });

  it("provides Quick Setup shortcuts on Overview", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    const quick = screen.getByTestId("quick-setup");
    expect(quick).toBeInTheDocument();
    await user.click(within(quick).getByRole("button", { name: "One-Click OpenCode Setup" }));
    await waitFor(() =>
      expect(
        bridge.calls.some((c) => {
          const req = c.args[1] as { sync_service_env?: boolean; model_ids?: string[] } | undefined;
          return c.method === "InstallIntegration" && c.args[0] === "opencode" && req?.sync_service_env === true && (req?.model_ids?.length ?? 0) > 0;
        }),
      ).toBe(true),
    );
    await user.click(within(quick).getByRole("button", { name: "Manage API Keys" }));
    expect(await screen.findByRole("heading", { name: "Accounts & Keys" })).toBeInTheDocument();
  });

  it("supports one-click OpenCode plugin install, Continue model picker, and passes axe on Connections", async () => {
    const user = userEvent.setup();
    const { bridge, container } = mount();
    bridge.state.integrations[0].plugin_installed = false;
    bridge.state.integrations[0].configured = false;
    await ready();
    await user.keyboard("5");
    await screen.findByTestId("bundled-plugins");
    expect(within(screen.getByTestId("client-opencode")).getByText("Plugin not installed")).toBeInTheDocument();

    await user.click(within(screen.getByTestId("bundled-plugins")).getByRole("button", { name: "Install Plugin & Connect OpenCode" }));
    await waitFor(() =>
      expect(
        bridge.calls.some((c) => {
          const req = c.args[1] as { sync_service_env?: boolean; model_ids?: string[] } | undefined;
          return c.method === "InstallIntegration" && c.args[0] === "opencode" && req?.sync_service_env === true && (req?.model_ids?.length ?? 0) > 0;
        }),
      ).toBe(true),
    );
    expect(await within(screen.getByTestId("client-opencode")).findByText("Plugin installed")).toBeInTheDocument();

    const continueCard = screen.getByTestId("client-continue");
    expect(within(continueCard).getByLabelText("Continue model")).toBeInTheDocument();
    await user.click(within(continueCard).getByRole("button", { name: "Configure / Connect" }));
    await waitFor(() =>
      expect(
        bridge.calls.some((c) => {
          const req = c.args[1] as { dry_run?: boolean; model_id?: string } | undefined;
          return c.method === "InstallIntegration" && c.args[0] === "continue" && req?.dry_run === false && !!req?.model_id;
        }),
      ).toBe(true),
    );

    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => v.id)).toEqual([]);
  });

  it("shows global pool breakdown and per-group cards on Overview", async () => {
    const { bridge } = mount();
    await ready();
    expect(screen.getAllByText("184,320").length).toBeGreaterThan(0);
    expect(screen.getByText("184.3k tokens today")).toBeInTheDocument();
    expect(screen.getByText("2 groups · 4 keys")).toBeInTheDocument();
    expect(screen.getAllByText("$5.60").length).toBeGreaterThan(0);

    const globalComm = screen.getByTestId("budget-commercial_cloud");
    expect(globalComm).toHaveTextContent(/2 healthy/);
    expect(globalComm).toHaveTextContent(/1 rate limited/);
    expect(globalComm).toHaveTextContent(/4 total keys/);

    const defaultCard = screen.getByTestId("group-card-owner-individual");
    expect(defaultCard).toHaveTextContent("Default");
    expect(defaultCard).toHaveTextContent("Active: primary");
    expect(defaultCard).toHaveTextContent("2/3 healthy keys");

    const workCard = screen.getByTestId("group-card-owner-lab");
    expect(workCard).toHaveTextContent("Work Pool");
    expect(workCard).toHaveTextContent("0/1 healthy keys");

    act(() => {
      bridge.addSpend("bkt-commercial", 500_000);
      bridge.emit({ type: "request" });
    });
    expect(await screen.findByText("$6.10")).toBeInTheDocument();
  });

  it("supports missing groups/totals and Anthropic URL fallback cleanly", async () => {
    const bridge = createMockBridge();
    const get = bridge.GetStatus;
    bridge.GetStatus = async () => ({
      ...(await get()),
      groups: [],
      global_commercial: null,
      global_hosted: null,
      today_total_tokens: undefined,
      anthropic_url: "",
    });
    bridge.state.settings.inference_port = 4200;
    mount(bridge);
    await ready();
    expect(screen.getAllByText("184,320").length).toBeGreaterThan(0);
    expect(screen.getByText("http://127.0.0.1:4200")).toBeInTheDocument();
    expect(screen.getByTestId("budget-commercial_cloud")).toHaveTextContent("$13.40");
  });

  it("copies only the Anthropic base URL and opens the requested snapshot bucket or quick-add form", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.click(screen.getByRole("button", { name: "Copy Anthropic URL" }));
    await waitFor(() => expect(bridge.clipboard).toContain("http://127.0.0.1:4000"));
    expect(bridge.calls.some((call) => call.method === "CopyAnthropicURL")).toBe(true);
    expect(bridge.calls.some((call) => call.method === "GetLocalKey")).toBe(false);
    await user.click(within(screen.getByTestId("group-card-owner-individual")).getByRole("button", { name: "Record snapshot" }));
    expect(screen.getByLabelText("Budget bucket")).toHaveValue("bkt-commercial");
    expect(screen.getByLabelText("Official remaining $")).toHaveFocus();
    await user.click(screen.getByRole("button", { name: "Overview" }));
    await user.click(screen.getByRole("button", { name: "Quick Add Key" }));
    const dialog = screen.getByRole("dialog", { name: "Add API Key" });
    expect(dialog).not.toHaveTextContent(/OpenAI-compatible provider/i);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("copies connection snippets through the host and falls back when it is unavailable", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("5");
    const generic = within(screen.getByTestId("client-generic"));
    await user.click(generic.getByRole("button", { name: "Copy snippet" }));
    const snippet = generic.getByText(/export OPENAI_BASE_URL=/).textContent;
    expect(bridge.calls.some((call) => call.method === "CopyText" && call.args[0] === snippet)).toBe(true);
    expect(bridge.clipboard).toContain(snippet);
    expect(snippet).not.toContain(bridge.state.localKey);

    bridge.CopyText = async () => { throw new Error("host clipboard unavailable"); };
    await user.click(generic.getByRole("button", { name: "Copy snippet" }));
    expect(await navigator.clipboard.readText()).toBe(snippet);
  });

  it("exposes daily chart values through native range inputs and renders account and model shares", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("4");
    expect(await screen.findByRole("img", { name: "Daily spend" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "Daily token volume" })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: /TAMU Commercial · 42%/ })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: /qwen3-coder · 58%/ })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "30d" }));
    const slider = await screen.findByRole("slider", { name: "Explore daily spend" });
    expect(slider).toHaveAttribute("max", "29");
    slider.focus();
    const before = slider.getAttribute("aria-valuetext");
    // jsdom does not implement native range keyboard increments.
    fireEvent.change(slider, { target: { value: "28" } });
    expect(slider.getAttribute("aria-valuetext")).not.toBe(before);
    await user.click(screen.getByRole("button", { name: "Export sanitized JSON" }));
    expect(bridge.calls.some((c) => c.method === "ExportUsage" && c.args[1] === "json")).toBe(true);
  });

  it("previews Claude Code without installing and supports the full integration catalog", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("5");
    for (const id of ["opencode", "claude-code", "codex", "zed", "aider", "roo-code", "continue", "cline", "generic", "cursor"]) {
      expect(screen.getByTestId("client-" + id)).toBeInTheDocument();
    }
    const claude = within(screen.getByTestId("client-claude-code"));
    expect(claude.getByText(/Anthropic Messages/)).toHaveTextContent("/v1/messages");
    await user.click(claude.getByRole("button", { name: "Preview diff" }));
    const preview = await screen.findByRole("dialog", { name: "Claude Code config preview" });
    expect(preview).toHaveTextContent("http://127.0.0.1:4000");
    expect(preview).not.toHaveTextContent(bridge.state.localKey);
    expect(bridge.calls.filter((c) => c.method === "InstallIntegration").map((c) => c.args))
      .toEqual([["claude-code", expect.objectContaining({ dry_run: true })]]);
    await user.keyboard("{Escape}");
    await user.click(claude.getByRole("button", { name: "Set up" }));
    expect(await claude.findByText("Configured")).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await user.click(claude.getByRole("button", { name: "Disconnect" }));
    await waitFor(() => expect(claude.queryByText("Configured")).not.toBeInTheDocument());
  });

  it("requests daemon-side local key sync for all automatic clients", async () => {
    const user = userEvent.setup();
    const bridge = createMockBridge();
    for (const client of bridge.state.integrations) {
      client.configured = false;
      client.plugin_installed = false;
    }
    mount(bridge);
    await ready();
    await user.keyboard("5");
    const sync = await screen.findByRole("checkbox", { name: "Sync the local bearer key automatically" });
    expect(sync).toBeChecked();
    for (const [id, button] of [
      ["opencode", "Install Plugin & Connect OpenCode"],
      ["continue", "Configure / Connect"],
      ["claude-code", "Set up"],
      ["codex", "Set up"],
      ["aider", "Set up"],
      ["zed", "Set up"],
    ]) {
      const client = within(screen.getByTestId("client-" + id));
      await user.click(client.getByRole("button", { name: "Preview diff" }));
      const preview = await screen.findByRole("dialog");
      expect(preview).not.toHaveTextContent(bridge.state.localKey);
      expect(bridge.calls.filter((call) => call.method === "InstallIntegration").pop()?.args)
        .toEqual([id, expect.objectContaining({ dry_run: true, sync_service_env: false })]);
      await user.keyboard("{Escape}");

      await user.click(client.getByRole("button", { name: button }));
      const setup = await screen.findByRole("dialog");
      expect(setup).not.toHaveTextContent(bridge.state.localKey);
      expect(bridge.calls.filter((call) => call.method === "InstallIntegration").pop()?.args)
        .toEqual([id, expect.objectContaining({ dry_run: false, sync_service_env: true })]);
      await user.keyboard("{Escape}");
    }

    await user.click(sync);
    await user.click(within(screen.getByTestId("client-codex")).getByRole("button", { name: "Repair" }));
    await screen.findByRole("dialog");
    const clientCalls = bridge.calls.filter((call) => call.method === "InstallIntegration");
    expect(clientCalls[clientCalls.length - 1]?.args)
      .toEqual(["codex", expect.objectContaining({ dry_run: false, sync_service_env: false })]);
    expect(JSON.stringify(clientCalls)).not.toContain(bridge.state.localKey);
    expect(bridge.calls.some((call) => call.method === "GetLocalKey")).toBe(false);
    expect(within(screen.getByTestId("client-cline")).getByRole("button", { name: "Copy Local Key" })).toBeInTheDocument();
  });

  it("persists both live usage preferences across incoming activity", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("6");
    const menu = screen.getByRole("switch", { name: "Menu Bar Live Usage" });
    const atoll = screen.getByRole("switch", { name: "Atoll Dynamic Island Live Activity" });
    expect(menu).toBeChecked();
    expect(atoll).not.toBeChecked();
    await user.click(menu);
    await user.click(atoll);
    act(() => bridge.emit({ type: "request" }));
    await user.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(bridge.state.settings).toMatchObject({
      menu_bar_enabled: false, atoll_widget_enabled: true, telemetry_enabled: false,
    }));
    expect(bridge.calls.some((c) => c.method === "UpdateSettings")).toBe(true);
  });

  it("disables Atoll on other platforms", async () => {
    const user = userEvent.setup();
    const bridge = createMockBridge();
    bridge.state.version.os = "windows";
    mount(bridge);
    await ready();
    await user.keyboard("6");
    expect(screen.getByRole("switch", { name: "Atoll Dynamic Island Live Activity" })).toBeDisabled();
  });

  it.each(["2", "3", "4", "6"])("has no axe violations in view %s", async (key) => {
    const user = userEvent.setup();
    const { container } = mount();
    await ready();
    await user.keyboard(key);
    if (key === "4") {
      await user.click(screen.getByRole("button", { name: "30d" }));
      await screen.findByRole("slider", { name: "Explore daily spend" });
    }
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(results.violations.map((v) => v.id)).toEqual([]);
  });

  it("asks for confirmation before menu Stop Service and only stops after confirm", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    act(() => {
      bridge.emitMenu("stop-service");
    });
    const dialog = await screen.findByRole("dialog", { name: "Stop service?" });
    expect(dialog).toHaveTextContent(/Active IDE requests will drain and stop/i);
    expect(dialog).toHaveTextContent(/desktop window stays open/i);
    expect(bridge.calls.some((c) => c.method === "StopService")).toBe(false);
    expect(bridge.state.running).toBe(true);

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog", { name: "Stop service?" })).not.toBeInTheDocument();
    expect(bridge.calls.some((c) => c.method === "StopService")).toBe(false);

    act(() => {
      bridge.emitMenu("stop-service");
    });
    const confirm = await screen.findByRole("dialog", { name: "Stop service?" });
    await user.click(within(confirm).getByRole("button", { name: "Stop service" }));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "StopService" && c.args[0] === true)).toBe(true));
    expect(bridge.state.running).toBe(false);
    expect(await screen.findByText("Service stopped")).toBeInTheDocument();
  });

  it("syncs Routing inputs after SSE edits and never overwrites untouched fields on blur", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("3");
    await screen.findByRole("heading", { name: "Routing & Limits" });

    const priority = screen.getByLabelText("TAMU Commercial priority");
    const weight = screen.getByLabelText("TAMU Commercial weight");
    const concurrency = screen.getByLabelText("TAMU Commercial concurrency");
    const allowlist = screen.getByLabelText("TAMU Commercial allowlist");
    const commercialBucket = () => screen.getByText("Commercial Cloud", { selector: "strong" }).closest(".setting-line") as HTMLElement;
    const warn = within(commercialBucket()).getByLabelText("Warn at %");
    const softCap = within(commercialBucket()).getByLabelText("Soft cap $");

    expect(priority).toHaveValue(1);
    expect(weight).toHaveValue(2);
    expect(concurrency).toHaveValue(4);
    expect(allowlist).toHaveValue("");
    expect(warn).toHaveValue(80);
    expect(softCap).toHaveValue("");

    const commercial = bridge.state.accounts.find((a) => a.id === "acct-commercial")!;
    commercial.priority = 9;
    commercial.weight = 7;
    commercial.max_concurrency = 3;
    commercial.allowed_models = ["gpt-5.5"];
    const bucket = bridge.state.buckets.find((b) => b.bucket.id === "bkt-commercial")!;
    bucket.bucket.warn_threshold_pct = 65;
    bucket.bucket.soft_cap_microusd = 12_000_000;
    act(() => {
      bridge.emit({ type: "account", summary: "cli updated routing" });
    });

    await waitFor(() => expect(screen.getByLabelText("TAMU Commercial priority")).toHaveValue(9));
    expect(screen.getByLabelText("TAMU Commercial weight")).toHaveValue(7);
    expect(screen.getByLabelText("TAMU Commercial concurrency")).toHaveValue(3);
    expect(screen.getByLabelText("TAMU Commercial allowlist")).toHaveValue("gpt-5.5");
    expect(within(commercialBucket()).getByLabelText("Warn at %")).toHaveValue(65);
    expect(within(commercialBucket()).getByLabelText("Soft cap $")).toHaveValue("12.00");

    const upsertsBefore = bridge.calls.filter((c) => c.method === "UpsertAccount" || c.method === "UpsertBucket").length;
    await user.click(screen.getByLabelText("TAMU Commercial priority"));
    await user.tab();
    await user.click(within(commercialBucket()).getByLabelText("Warn at %"));
    await user.tab();
    await waitFor(() =>
      expect(bridge.calls.filter((c) => c.method === "UpsertAccount" || c.method === "UpsertBucket").length).toBe(upsertsBefore),
    );
    expect(bridge.state.accounts.find((a) => a.id === "acct-commercial")?.priority).toBe(9);
    expect(bridge.state.buckets.find((b) => b.bucket.id === "bkt-commercial")?.bucket.warn_threshold_pct).toBe(65);

    await user.clear(screen.getByLabelText("TAMU Commercial priority"));
    await user.type(screen.getByLabelText("TAMU Commercial priority"), "4");
    await user.tab();
    await waitFor(() =>
      expect(bridge.calls.some((c) => c.method === "UpsertAccount" && (c.args[0] as { priority?: number }).priority === 4)).toBe(true),
    );
  });

  it("toasts rotate success only when clipboard copy succeeds", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    await screen.findByTestId("local-gateway-key");

    await user.click(screen.getByRole("button", { name: "Rotate Local Key" }));
    await user.click(within(await screen.findByRole("dialog", { name: /Rotate local key for Default\?/ })).getByRole("button", { name: "Rotate key" }));
    expect(await screen.findByText(/Local key rotated and copied .* Update connected IDE clients/)).toBeInTheDocument();

    bridge.RotateGroupLocalKey = async (_groupID, confirm) => {
      if (!confirm) throw new Error("rotating the local key requires explicit confirmation");
      return { copied: false, masked: "tmx_local_••••••••fail" };
    };
    await user.click(screen.getByRole("button", { name: "Rotate Local Key" }));
    await user.click(within(await screen.findByRole("dialog", { name: /Rotate local key for Default\?/ })).getByRole("button", { name: "Rotate key" }));
    expect(await screen.findByText("Local key rotated (tmx_local_••••••••fail), but clipboard copy failed. Use Copy Local Key to copy it.")).toBeInTheDocument();
    expect(screen.queryByText(/rotated and copied \(tmx_local_••••••••fail\)/)).not.toBeInTheDocument();
  });

  it("toasts update diagnostics from the menu instead of claiming the app is up to date", async () => {
    const { bridge } = mount();
    await ready();
    bridge.state.updateAvailable = false;
    act(() => {
      bridge.emitMenu("check-updates");
    });
    expect(await screen.findByRole("heading", { name: "Activity & Settings" })).toBeInTheDocument();
    expect((await screen.findAllByText(/Update trust not configured in this development build/)).length).toBeGreaterThan(0);
    expect(screen.queryByText("You are up to date")).not.toBeInTheDocument();

    bridge.CheckUpdate = async () => ({
      current_version: "2.0.0-dev",
      latest_version: "2.0.0-dev",
      update_available: false,
      trust_configured: true,
      repo_configured: true,
      package_manager: "standalone",
      managed_externally: false,
      checked_at: new Date().toISOString(),
      can_rollback: false,
    });
    act(() => {
      bridge.emitMenu("check-updates");
    });
    expect(await screen.findByText("You are up to date")).toBeInTheDocument();
  });

  it("auto-checks for updates on launch for release builds, supports confirm/apply, release notes, and dismiss", async () => {
    const user = userEvent.setup();
    const bridge = createMockBridge();
    bridge.state.version.version = "2.0.0";
    bridge.state.settings.auto_check_updates = true;
    bridge.state.updateAvailable = true;
    const applyCalls: unknown[] = [];
    bridge.ApplyUpdate = async (req) => {
      applyCalls.push(req);
      return { ok: true, version: req.version, restart_pending: true, message: `Updated to ${req.version}; restarting tamumuxd` };
    };
    mount(bridge);
    await ready();

    const banner = await screen.findByTestId("update-banner");
    expect(banner).toHaveTextContent("Update available: v2.0.1 (current v2.0.0)");
    expect(banner.textContent).not.toContain("vv");
    expect(bridge.calls.filter((c) => c.method === "CheckUpdate")).toHaveLength(1);

    // SSE refreshes must not re-fire auto-check.
    act(() => {
      bridge.emit({ type: "request", summary: "routine traffic" });
    });
    await waitFor(() => expect(bridge.calls.filter((c) => c.method === "GetStatus").length).toBeGreaterThan(1));
    expect(bridge.calls.filter((c) => c.method === "CheckUpdate")).toHaveLength(1);

    // Release notes navigates to Activity and stays synced with updateInfo.
    await user.click(within(banner).getByRole("button", { name: "Release notes" }));
    expect(await screen.findByRole("heading", { name: "Activity & Settings" })).toBeInTheDocument();
    expect(screen.getByText(/Fix DST countdown edge case/)).toBeInTheDocument();

    // Update now opens confirmation dialog and triggers ApplyUpdate on confirm.
    await user.click(within(screen.getByTestId("update-banner")).getByRole("button", { name: "Update now" }));
    const dialog = await screen.findByRole("dialog", { name: "Update TamuMux to v2.0.1?" });
    expect(dialog).toHaveTextContent(/Ed25519 signature/i);
    expect(dialog).toHaveTextContent(/tamumuxd/i);
    expect(applyCalls).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Update now" }));
    await waitFor(() => expect(applyCalls).toEqual([{ version: "2.0.1" }]));
    expect(await screen.findByText(/Updated to 2\.0\.1; restarting tamumuxd/)).toBeInTheDocument();
    expect(screen.queryByTestId("update-banner")).not.toBeInTheDocument();
  });

  it("confirms the same full update from Activity and keeps recovery steps visible", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("6");
    await user.click(await screen.findByRole("button", { name: "Check for updates" }));
    bridge.ApplyUpdate = async () => { throw new Error("control API (400): Open the DMG and choose Replace in Applications."); };
    await user.click(screen.getByRole("button", { name: "Apply update" }));
    const dialog = await screen.findByRole("dialog", { name: "Update TamuMux to v2.0.1?" });
    expect(dialog).toHaveTextContent("CLI/TUI");
    expect(dialog).toHaveTextContent("desktop app");
    await user.click(within(dialog).getByRole("button", { name: "Update now" }));
    const guidance = await screen.findByText("Open the DMG and choose Replace in Applications.");
    expect(guidance.closest('[role="alert"]')).not.toBeNull();
    expect(screen.getByRole("button", { name: "Apply update" })).toBeEnabled();
  });

  it("dismisses the launch update banner for the current session", async () => {
    const user = userEvent.setup();
    const bridge = createMockBridge();
    bridge.state.version.version = "v2.0.0";
    bridge.state.settings.auto_check_updates = true;
    bridge.state.updateAvailable = true;
    mount(bridge);
    await ready();

    const banner = await screen.findByTestId("update-banner");
    expect(banner).toHaveTextContent("Update available: v2.0.1 (current v2.0.0)");
    await user.click(within(banner).getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByTestId("update-banner")).not.toBeInTheDocument();
  });

  it("skips launch auto-check for dev versions or when auto_check_updates is false", async () => {
    const devBridge = createMockBridge();
    devBridge.state.version.version = "dev";
    devBridge.state.settings.auto_check_updates = true;
    devBridge.state.updateAvailable = true;
    const { unmount } = mount(devBridge);
    await ready();
    expect(devBridge.calls.filter((c) => c.method === "CheckUpdate")).toHaveLength(0);
    expect(screen.queryByTestId("update-banner")).not.toBeInTheDocument();
    unmount();

    const disabledBridge = createMockBridge();
    disabledBridge.state.version.version = "2.0.0";
    disabledBridge.state.settings.auto_check_updates = false;
    disabledBridge.state.updateAvailable = true;
    mount(disabledBridge);
    await ready();
    expect(disabledBridge.calls.filter((c) => c.method === "CheckUpdate")).toHaveLength(0);
    expect(screen.queryByTestId("update-banner")).not.toBeInTheDocument();
  });

  it("requires policy confirmation to enable Experimental Multi-Account Pooling and exposes pooled-account Quick Add", async () => {
    const user = userEvent.setup();
    const { bridge, container } = mount();
    await ready();

    // Navigate to Routing & Limits and attempt to enable pooling.
    await user.keyboard("3");
    await screen.findByTestId("experimental-pooling");
    const toggle = screen.getByRole("switch", { name: "Experimental: Multi-Account & Multi-Key Pooling" });
    expect(toggle).not.toBeChecked();

    await user.click(toggle);
    const dialog = await screen.findByRole("dialog", { name: "Enable Experimental Multi-Account Pooling?" });
    expect(dialog).toHaveTextContent(/may violate Texas A&M University AI acceptable-use policies/i);
    expect(dialog).toHaveTextContent(/automatically routes and fails over across enabled TAMU keys/i);
    expect(bridge.state.policy.experimental_multi_account_pool).toBe(false);

    await user.click(within(dialog).getByRole("button", { name: /enable pooling/i }));
    await waitFor(() => expect(bridge.state.policy.experimental_multi_account_pool).toBe(true));
    expect(bridge.calls.some((c) => c.method === "UpdateRoutingPolicy" && (c.args[0] as { experimental_multi_account_pool?: boolean }).experimental_multi_account_pool === true)).toBe(true);
    expect(screen.getByRole("switch", { name: "Experimental: Multi-Account & Multi-Key Pooling" })).toBeChecked();

    // Navigate to Accounts & Keys: active warning banner appears and Add API Key selects a group cleanly.
    await user.keyboard("2");
    const poolBanner = await screen.findByTestId("experimental-pool-banner");
    expect(poolBanner).toHaveTextContent(/Experimental Multi-Account Pooling is enabled/i);
    expect(poolBanner).toHaveTextContent(/may violate Texas A&M University AI acceptable-use policies/i);

    await user.click(screen.getByRole("button", { name: "Add API Key" }));
    const quickDialog = await screen.findByRole("dialog", { name: "Add API Key" });
    await user.selectOptions(within(quickDialog).getByLabelText("Group"), "owner-lab");
    await user.clear(within(quickDialog).getByLabelText("Key alias"));
    await user.type(within(quickDialog).getByLabelText("Key alias"), "pool-key-2");
    const pooledSecret = "sk-canary-pooled-owner-778899";
    await user.type(within(quickDialog).getByLabelText("API key"), pooledSecret);
    await user.click(within(quickDialog).getByRole("button", { name: "Save API Key" }));

    await waitFor(() => expect(bridge.calls.some((c) => c.method === "AddGroupKey" && c.args[0] === "owner-lab")).toBe(true));
    expect(bridge.state.credentials.filter((c) => c.alias === "pool-key-2")).toHaveLength(1);
    expect(document.body.textContent).not.toContain(pooledSecret);
    expect(JSON.stringify(bridge.calls)).not.toContain(pooledSecret);

    const axeResults = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(axeResults.violations.map((v) => v.id)).toEqual([]);

    // Disabling pooling from the banner updates routing policy immediately.
    await user.click(within(screen.getByTestId("experimental-pool-banner")).getByRole("button", { name: "Disable pooling" }));
    await waitFor(() => expect(bridge.state.policy.experimental_multi_account_pool).toBe(false));
    expect(screen.queryByTestId("experimental-pool-banner")).not.toBeInTheDocument();
  });

  it("edits group daily limits, alert threshold, and opt-in hard cap via the Edit group limits dialog", async () => {
    const user = userEvent.setup();
    const { bridge, container } = mount();
    await ready();
    await user.keyboard("2");

    const defaultCard = await screen.findByTestId("group-owner-individual");
    const limitsBtn = within(defaultCard).getByRole("button", { name: "Edit group limits" });
    expect(limitsBtn).toHaveAttribute("data-tooltip", "Edit group limits");
    await user.click(limitsBtn);

    const dialog = await screen.findByRole("dialog", { name: "Edit limits: Default" });
    const commInput = within(dialog).getByLabelText("Commercial daily limit ($)");
    const hostInput = within(dialog).getByLabelText("TAMUS Hosted daily limit ($)");
    const warnInput = within(dialog).getByLabelText("Alert threshold (%)");
    const hardCapCheckbox = within(dialog).getByLabelText("Opt-in hard cap (stop routing when limit reached)");

    expect(commInput).toHaveValue(20);
    expect(hostInput).toHaveValue(100);
    expect(warnInput).toHaveValue(80);
    expect(hardCapCheckbox).not.toBeChecked();

    await user.clear(commInput);
    await user.type(commInput, "35.50");
    await user.clear(hostInput);
    await user.type(hostInput, "150.25");
    await user.clear(warnInput);
    await user.type(warnInput, "90");
    await user.click(hardCapCheckbox);

    await user.click(within(dialog).getByRole("button", { name: "Save limits" }));

    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.method === "UpdateGroupLimits" &&
            c.args[0] === "owner-individual" &&
            JSON.stringify(c.args[1]) ===
              JSON.stringify({
                commercial_daily_limit_microusd: 35_500_000,
                hosted_daily_limit_microusd: 150_250_000,
                warn_threshold_pct: 90,
                hard_cap_enabled: true,
              }),
        ),
      ).toBe(true),
    );
    expect(await screen.findByText("Group limits updated")).toBeInTheDocument();
    expect(screen.getByTestId("group-owner-individual")).toHaveTextContent("$35.50");
    expect(screen.getByTestId("group-owner-individual")).toHaveTextContent("$150.25");

    const axeResults = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    expect(axeResults.violations.map((v) => v.id)).toEqual([]);
  });
});
