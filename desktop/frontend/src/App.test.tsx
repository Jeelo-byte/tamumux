import { act, render, screen, waitFor, within } from "@testing-library/react";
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
  await screen.findByText("Commercial Cloud");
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

  it("shows the offline banner and starts the service in one click", async () => {
    const user = userEvent.setup();
    const bridge = createMockBridge();
    bridge.setRunning(false);
    mount(bridge);
    expect(await screen.findByRole("alert")).toHaveTextContent(/offline/i);
    await user.click(screen.getAllByRole("button", { name: "Start Service" })[0]);
    await waitFor(() => expect(bridge.state.running).toBe(true));
    await screen.findByText("Commercial Cloud");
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

  it("never reveals saved upstream secrets on Accounts & Keys", async () => {
    const user = userEvent.setup();
    mount();
    await ready();
    await user.keyboard("2");
    expect(await screen.findByText("TAMU Commercial")).toBeInTheDocument();
    expect(screen.getByText(/never pools another person/i)).toBeInTheDocument();
    expect(screen.getAllByText("active").length).toBeGreaterThan(0);
    expect(screen.getByText("cooldown")).toBeInTheDocument();
    expect(screen.getByText("invalid")).toBeInTheDocument();
    expect(screen.getAllByText(/saved in OS vault/).length).toBeGreaterThan(0);
    expect(document.body.textContent).not.toContain("fixture-secret");
    expect(screen.queryByDisplayValue(/fixture-secret/)).not.toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "Replace" })[0]);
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
    await user.click(screen.getAllByRole("button", { name: "Remove" })[1]);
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
    expect(await screen.findByRole("heading", { name: "By model" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By credential alias" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By account" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By bucket" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "By client" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "30d" }));
    await user.click(screen.getByRole("button", { name: "Export sanitized CSV" }));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "ExportUsage" && c.args[1] === "csv")).toBe(true));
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

  it("has no serious axe violations on the overview shell", async () => {
    const { container } = mount();
    await ready();
    const results = await axe.run(container, { rules: { "color-contrast": { enabled: false } } });
    const serious = results.violations.filter((v) => v.impact === "serious" || v.impact === "critical");
    expect(serious, serious.map((v) => `${v.id}: ${v.help}`).join("\n")).toEqual([]);
  });

  it("supports Quick Add API Key preset flow without exposing secrets in DOM", async () => {
    const user = userEvent.setup();
    const { bridge } = mount();
    await ready();
    await user.keyboard("2");
    await screen.findByRole("heading", { name: "Accounts & Keys" });

    await user.click(screen.getByRole("button", { name: "Add API Key" }));
    const dialog = await screen.findByRole("dialog", { name: "Quick Add API Key" });
    await user.selectOptions(within(dialog).getByLabelText("Account or new preset"), "__new_tamu_commercial__");
    await user.clear(within(dialog).getByLabelText("Key alias"));
    await user.type(within(dialog).getByLabelText("Key alias"), "quick-key");
    const secret = "sk-canary-quick-add-987654";
    await user.type(within(dialog).getByLabelText("API key"), secret);
    await user.click(within(dialog).getByRole("button", { name: "Save API Key" }));

    await waitFor(() => expect(bridge.calls.some((c) => c.method === "UpsertAccount")).toBe(true));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "UpsertCredential")).toBe(true));
    await waitFor(() => expect(bridge.calls.some((c) => c.method === "TestCredential")).toBe(true));
    expect(await screen.findByText("quick-key")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(secret);
    expect(screen.getByTestId("local-gateway-key")).toBeInTheDocument();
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
    const serious = results.violations.filter((v) => v.impact === "serious" || v.impact === "critical");
    expect(serious, serious.map((v) => `${v.id}: ${v.help}`).join("\n")).toEqual([]);
  });
});
