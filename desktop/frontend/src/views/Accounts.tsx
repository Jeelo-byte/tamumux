import { useEffect, useMemo, useState } from "react";
import type { Bridge } from "../lib/bridge";
import { toError } from "../lib/bridge";
import { formatDateTime, formatMicroUSD, formatReset, matchesQuery, relativeTime } from "../lib/format";
import type {
  Account,
  BucketStatus,
  Credential,
  KeyPoolStatus,
  Owner,
  PoolGroupSummary,
  RoutingPolicy,
  ServiceStatus,
} from "../lib/types";
import type { Destination, ViewId } from "../App";
import { Badge, ConfirmDialog, Empty, Icon, IconActionButton } from "../ui";

function MiniMeter({
  label,
  bucket,
  defaultLimitMicro,
}: {
  label: string;
  bucket?: BucketStatus | null;
  defaultLimitMicro: number;
}) {
  const limit = bucket?.bucket.daily_limit_microusd ?? defaultLimitMicro;
  const observed = bucket?.local_spend_window_microusd ?? 0;
  const remaining = bucket?.projected_remaining_microusd;
  const used =
    bucket?.remaining_fraction != null
      ? 1 - bucket.remaining_fraction
      : limit > 0
        ? (remaining == null ? observed : limit - remaining) / limit
        : 0;
  const pctWidth = Math.min(100, Math.max(0, used * 100));
  const tone = bucket?.hard_stopped || (limit > 0 && observed >= limit) ? "stop" : bucket?.warning_triggered ? "warn" : "";
  return (
    <div className="mini-meter">
      <div className="mini-meter-label">
        <strong>{formatMicroUSD(observed)}</strong>
        <span>/ {formatMicroUSD(limit)}</span>
      </div>
      <div
        className={`mini-meter-bar ${tone}`}
        role="meter"
        aria-label={`${label} usage`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(pctWidth)}
      >
        <span style={{ width: `${pctWidth}%` }} />
      </div>
    </div>
  );
}

function PoolStripItem({
  name,
  observed,
  limit,
  warning,
  stopped,
  healthy,
  total,
}: {
  name: string;
  observed: number;
  limit: number;
  warning: boolean;
  stopped: boolean;
  healthy: number;
  total: number;
}) {
  const used = limit > 0 ? Math.min(1, Math.max(0, observed / limit)) : 0;
  const tone = stopped || (limit > 0 && observed >= limit) ? "stop" : warning ? "warn" : "";
  return (
    <div className="group-pool-item">
      <div className="row small">
        <strong>{name}</strong>
        <span className="spacer" />
        <span>
          {formatMicroUSD(observed)} / {formatMicroUSD(limit)}
        </span>
      </div>
      <div className={`mini-meter-bar ${tone}`}>
        <span style={{ width: `${Math.round(used * 100)}%` }} />
      </div>
      <div className="muted" style={{ fontSize: 11.5 }}>
        {healthy}/{total} healthy keys
      </div>
    </div>
  );
}

function StatusCell({ item, now, poolingEnabled }: { item: KeyPoolStatus; now: number; poolingEnabled: boolean }) {
  const eff = item.effective_status;
  const cooldownUntil = item.credential.cooldown_until;
  const futureCooldown = cooldownUntil && Date.parse(cooldownUntil) > now;
  const countdown = futureCooldown ? formatReset(cooldownUntil, now) : "";

  if (eff === "rate_limited") {
    return (
      <div className="stack" style={{ gap: 2 }}>
        <Badge tone="warn">Rate limited</Badge>
        {countdown ? <span className="muted small">Retry in {countdown}</span> : null}
        {item.status_detail && !countdown ? <span className="muted small">{item.status_detail}</span> : null}
      </div>
    );
  }
  if (eff === "cooldown") {
    return (
      <div className="stack" style={{ gap: 2 }}>
        <Badge tone="warn">Cooldown</Badge>
        {countdown ? <span className="muted small">Resumes in {countdown}</span> : null}
        {item.status_detail && !countdown ? <span className="muted small">{item.status_detail}</span> : null}
      </div>
    );
  }
  if (eff === "limit_reached") {
    return (
      <div className="stack" style={{ gap: 2 }}>
        <Badge tone="danger">Limit reached</Badge>
        {item.status_detail ? <span className="muted small">{item.status_detail}</span> : null}
      </div>
    );
  }
  if (eff === "invalid") {
    return (
      <div className="stack" style={{ gap: 2 }}>
        <Badge tone="danger">Invalid</Badge>
        {item.status_detail ? <span className="muted small">{item.status_detail}</span> : null}
      </div>
    );
  }
  if (eff === "paused") {
    return <Badge tone="default">Paused</Badge>;
  }
  return (
    <div className="row" style={{ gap: 4 }}>
      <Badge tone="ok">{!poolingEnabled && item.is_active ? "Active" : "Ready"}</Badge>
    </div>
  );
}

export function AccountsView({
  bridge,
  status,
  policy,
  quickAdd,
  onCopyKey,
  onNavigate: _onNavigate,
  groups: propGroups,
  owners,
  buckets,
  accounts,
  credentials,
  query,
  onToast,
  onRefresh,
}: {
  bridge: Bridge;
  quickAdd?: boolean;
  onCopyKey: () => void;
  onNavigate?: (id: ViewId, target?: Destination) => void;
  status: ServiceStatus | null;
  policy: RoutingPolicy | null;
  groups?: PoolGroupSummary[];
  owners: Owner[];
  buckets: BucketStatus[];
  accounts: Account[];
  credentials: Credential[];
  query: string;
  onToast: (level: string, message: string) => void;
  onRefresh: () => Promise<void>;
}) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  const allGroups: PoolGroupSummary[] = useMemo(() => {
    const src = propGroups?.length ? propGroups : status?.groups?.length ? status.groups : [];
    if (src.length) {
      return [...src].sort((a, b) => {
        const aDef = a.owner.id === "default" || a.owner.id === status?.active_owner_id || a.owner.name.toLowerCase() === "default";
        const bDef = b.owner.id === "default" || b.owner.id === status?.active_owner_id || b.owner.name.toLowerCase() === "default";
        if (aDef !== bDef) return aDef ? -1 : 1;
        return a.owner.name.localeCompare(b.owner.name);
      });
    }
    // Graceful fallback if daemon hasn't populated groups yet.
    return owners.map((owner) => {
      const ownerAcctIds = new Set(accounts.filter((a) => a.owner_id === owner.id).map((a) => a.id));
      const ownerCreds = credentials.filter((c) => ownerAcctIds.has(c.account_id)).sort((a, b) => a.priority - b.priority);
      const comm = buckets.find((b) => b.bucket.owner_id === owner.id && b.bucket.bucket_key === "commercial_cloud") ?? null;
      const host = buckets.find((b) => b.bucket.owner_id === owner.id && b.bucket.bucket_key === "tamus_hosted") ?? null;
      const activeId = owner.active_credential_id || ownerCreds[0]?.id;
      const keys: KeyPoolStatus[] = ownerCreds.map((c) => ({
        credential: c,
        account_id: c.account_id,
        owner_id: owner.id,
        is_active: c.id === activeId,
        effective_status: !c.enabled || c.state === "disabled" ? "paused" : c.state === "invalid" ? "invalid" : c.state === "cooldown" ? "cooldown" : "active",
        status_detail: c.last_error_code,
        commercial: comm,
        hosted: host,
      }));
      const emptyPool = (key: "commercial_cloud" | "tamus_hosted", name: string, bs: BucketStatus | null, defLimit: number) => ({
        bucket_key: key,
        name,
        daily_limit_microusd: bs?.bucket.daily_limit_microusd ?? defLimit,
        observed_spend_microusd: bs?.local_spend_window_microusd ?? 0,
        active_reserved_microusd: bs?.active_reserved_microusd ?? 0,
        projected_remaining_microusd: bs?.projected_remaining_microusd ?? null,
        remaining_fraction: bs?.remaining_fraction ?? null,
        reset_at: bs?.reset_at,
        seconds_until_reset: bs?.seconds_until_reset ?? 0,
        has_unknown_costs: bs?.has_unknown_costs ?? false,
        keys_total: keys.length,
        keys_healthy: keys.filter((k) => k.effective_status === "active").length,
        keys_rate_limited: keys.filter((k) => k.effective_status === "rate_limited" || k.effective_status === "cooldown").length,
        keys_limit_reached: keys.filter((k) => k.effective_status === "limit_reached").length,
        warning_triggered: bs?.warning_triggered ?? false,
        hard_stopped: bs?.hard_stopped ?? false,
      });
      return {
        owner,
        local_key_masked: undefined,
        has_local_key: true,
        pooling_enabled: Boolean(policy?.experimental_multi_account_pool),
        active_credential_id: activeId,
        keys,
        commercial: emptyPool("commercial_cloud", "Commercial Cloud", comm, 20_000_000),
        hosted: emptyPool("tamus_hosted", "TAMUS Hosted", host, 100_000_000),
        requests_today: 0,
        total_tokens_today: 0,
        known_cost_today_microusd: 0,
      };
    });
  }, [propGroups, status, owners, accounts, credentials, buckets, policy]);

  const defaultGroupId = allGroups[0]?.owner.id ?? status?.active_owner_id ?? "default";
  const isDefaultGroup = (o: Owner) => o.id === "default" || o.id === status?.active_owner_id || o.name.toLowerCase() === "default";

  const filteredGroups = useMemo(() => {
    if (!query.trim()) return allGroups;
    return allGroups
      .map((g) => {
        const groupMatch = matchesQuery(query, g.owner.name, g.owner.id, g.local_key_masked);
        const matchingKeys = g.keys.filter((k) =>
          matchesQuery(query, k.credential.alias, k.credential.id, k.effective_status, k.status_detail),
        );
        if (groupMatch) return g;
        if (matchingKeys.length) return { ...g, keys: matchingKeys };
        return null;
      })
      .filter((g): g is PoolGroupSummary => g !== null);
  }, [allGroups, query]);

  const poolingEnabled = Boolean(policy?.experimental_multi_account_pool);
  const [busy, setBusy] = useState(false);

  // Modals / dialogs state
  const [quickOpen, setQuickOpen] = useState(!!quickAdd);
  const [quickGroupId, setQuickGroupId] = useState(defaultGroupId);
  const [quickAlias, setQuickAlias] = useState(credentials.length ? `key-${credentials.length + 1}` : "tamu-primary");
  const [quickSecret, setQuickSecret] = useState("");
  const [quickTestAfter, setQuickTestAfter] = useState(true);

  const [groupDialog, setGroupDialog] = useState<{ mode: "create" | "rename"; owner?: Owner; name: string } | null>(null);
  const [limitsDialog, setLimitsDialog] = useState<{
    group: PoolGroupSummary;
    commercial: string;
    hosted: string;
    warnPct: string;
    hardCap: boolean;
  } | null>(null);
  const [deleteGroup, setDeleteGroup] = useState<Owner | null>(null);
  const [copyGroupKey, setCopyGroupKey] = useState<PoolGroupSummary | null>(null);
  const [rotateGroupKey, setRotateGroupKey] = useState<PoolGroupSummary | null>(null);

  const [secretFor, setSecretFor] = useState<{ cred: Credential } | null>(null);
  const [secret, setSecret] = useState("");
  const [alias, setAlias] = useState("");

  const [removeCred, setRemoveCred] = useState<Credential | null>(null);
  const [confirmPoolEnable, setConfirmPoolEnable] = useState(false);

  const run = async (fn: () => Promise<void>, ok?: string) => {
    setBusy(true);
    try {
      await fn();
      if (ok) onToast("success", ok);
      await onRefresh();
    } catch (e) {
      onToast("error", toError(e).message);
    } finally {
      setBusy(false);
    }
  };

  const openQuickAdd = (groupId?: string) => {
    setQuickGroupId(groupId || defaultGroupId);
    setQuickAlias(credentials.length === 0 ? "tamu-primary" : `key-${credentials.length + 1}`);
    setQuickSecret("");
    setQuickTestAfter(true);
    setQuickOpen(true);
  };

  const saveQuickKey = () => {
    const trimmedSecret = quickSecret.trim();
    if (!trimmedSecret) {
      onToast("error", "Enter an API key to save in the OS vault.");
      return;
    }
    const targetGroupId = quickGroupId || defaultGroupId;
    const trimmedAlias = quickAlias.trim() || "tamu-primary";
    void run(async () => {
      const res = await bridge.AddGroupKey(targetGroupId, {
        alias: trimmedAlias,
        secret: trimmedSecret,
        test_after: quickTestAfter,
      });
      setQuickSecret("");
      setQuickOpen(false);
      if (quickTestAfter && res.test) {
        if (res.test.ok) {
          onToast("success", `Key ${res.credential.alias} saved & verified (${res.test.models_count} models, ${res.test.latency_ms} ms)`);
        } else {
          onToast("warning", `Key ${res.credential.alias} saved, but test failed: ${res.test.error || `HTTP ${res.test.http_status}`}`);
        }
      } else {
        onToast("success", `Key ${res.credential.alias} saved in OS vault`);
      }
    });
  };

  const saveGroup = () => {
    if (!groupDialog) return;
    const name = groupDialog.name.trim();
    if (!name) {
      onToast("error", "Enter a group name.");
      return;
    }
    const payload: Owner =
      groupDialog.mode === "rename" && groupDialog.owner
        ? { ...groupDialog.owner, name }
        : { id: "", name, kind: "individual" };
    void run(async () => {
      await bridge.SaveGroup(payload);
      setGroupDialog(null);
    }, groupDialog.mode === "rename" ? "Group renamed" : `Group "${name}" created`);
  };

  const openLimitsDialog = (group: PoolGroupSummary) => {
    const firstKey = group.keys[0];
    const commMicro = firstKey?.commercial?.bucket.daily_limit_microusd ?? group.commercial.daily_limit_microusd;
    const hostMicro = firstKey?.hosted?.bucket.daily_limit_microusd ?? group.hosted.daily_limit_microusd;
    const warnPct = firstKey?.commercial?.bucket.warn_threshold_pct ?? 80;
    const hardCap = firstKey?.commercial?.bucket.hard_cap_enabled ?? group.commercial.hard_stopped;
    setLimitsDialog({
      group,
      commercial: (commMicro / 1_000_000).toFixed(2),
      hosted: (hostMicro / 1_000_000).toFixed(2),
      warnPct: String(warnPct),
      hardCap: Boolean(hardCap),
    });
  };

  const saveLimits = () => {
    if (!limitsDialog) return;
    const commVal = Number(limitsDialog.commercial.trim());
    const hostVal = Number(limitsDialog.hosted.trim());
    const warnVal = Number(limitsDialog.warnPct.trim());
    if (!limitsDialog.commercial.trim() || !Number.isFinite(commVal) || commVal < 0) {
      onToast("error", "Enter a valid Commercial daily limit ($).");
      return;
    }
    if (!limitsDialog.hosted.trim() || !Number.isFinite(hostVal) || hostVal < 0) {
      onToast("error", "Enter a valid TAMUS Hosted daily limit ($).");
      return;
    }
    if (!limitsDialog.warnPct.trim() || !Number.isFinite(warnVal) || warnVal < 0 || warnVal > 100) {
      onToast("error", "Alert threshold (%) must be between 0 and 100.");
      return;
    }
    const targetGroupId = limitsDialog.group.owner.id;
    const hardCap = limitsDialog.hardCap;
    void run(async () => {
      await bridge.UpdateGroupLimits(targetGroupId, {
        commercial_daily_limit_microusd: Math.round(commVal * 1_000_000),
        hosted_daily_limit_microusd: Math.round(hostVal * 1_000_000),
        warn_threshold_pct: Math.round(warnVal),
        hard_cap_enabled: hardCap,
      });
      setLimitsDialog(null);
    }, "Group limits updated");
  };

  const setMultiAccountPool = (enabled: boolean) => {
    if (!policy) return;
    void run(async () => {
      await bridge.UpdateRoutingPolicy({ ...policy, experimental_multi_account_pool: enabled });
      onToast(
        enabled ? "warning" : "success",
        enabled ? "Experimental Multi-Account Pooling enabled" : "Experimental Multi-Account Pooling disabled",
      );
    });
  };

  const saveSecret = () => {
    if (!secretFor) return;
    const c = secretFor.cred;
    void run(async () => {
      await bridge.UpsertCredential({
        id: c.id,
        account_id: c.account_id,
        alias: alias.trim() || c.alias,
        secret: secret.trim() || undefined,
        priority: c.priority,
        enabled: c.enabled,
      });
      setSecret("");
      setAlias("");
      setSecretFor(null);
    }, "Key updated");
  };

  const reorder = (group: PoolGroupSummary, cred: Credential, dir: -1 | 1) => {
    const idx = group.keys.findIndex((k) => k.credential.id === cred.id);
    const swapItem = group.keys[idx + dir];
    if (!swapItem) return;
    const swap = swapItem.credential;
    const pA = cred.priority === swap.priority ? idx + 1 : cred.priority;
    const pB = cred.priority === swap.priority ? idx + dir + 1 : swap.priority;
    void run(async () => {
      await bridge.UpsertCredential({ id: cred.id, account_id: cred.account_id, alias: cred.alias, priority: pB, enabled: cred.enabled });
      await bridge.UpsertCredential({ id: swap.id, account_id: swap.account_id, alias: swap.alias, priority: pA, enabled: swap.enabled });
    }, "Key order updated");
  };

  const testAllKeys = () => {
    const enabledKeys = credentials.filter((c) => c.enabled && c.has_secret);
    if (enabledKeys.length === 0) {
      onToast("info", "No enabled keys with secrets to test.");
      return;
    }
    void run(async () => {
      let passed = 0;
      let failed = 0;
      for (const c of enabledKeys) {
        const res = await bridge.TestCredential(c.id);
        if (res.ok) passed++;
        else failed++;
      }
      onToast(failed === 0 ? "success" : "warning", `Tested ${enabledKeys.length} key(s): ${passed} passed, ${failed} failed`);
    });
  };

  return (
    <div className="stack">
      {poolingEnabled ? (
        <div className="banner warn" role="status" data-testid="experimental-pool-banner">
          <div className="stack" style={{ gap: 6 }}>
            <div>
              <strong>Experimental Multi-Account Pooling is enabled.</strong> TamuMux automatically routes and fails over across enabled TAMU keys
              within each group when a key hits rate limiting, API errors, or a daily budget limit.
            </div>
            <div>
              Pooling API keys across multiple Texas A&amp;M accounts is an experimental feature and may violate Texas A&amp;M University AI
              acceptable-use policies. You are solely responsible for complying with institutional policies.
            </div>
          </div>
          <button type="button" disabled={busy} onClick={() => setMultiAccountPool(false)}>
            Disable pooling
          </button>
        </div>
      ) : (
        <div className="banner info" role="note">
          <div className="stack" style={{ gap: 4 }}>
            <div>
              <strong>Single active key mode.</strong> Each group uses its selected active TAMU key and its own isolated local API key. Each TAMU key
              tracks <strong>Commercial Cloud</strong> ($20/day) and <strong>TAMUS Hosted</strong> ($100/day) separately.
            </div>
          </div>
          {policy ? (
            <button type="button" disabled={busy} onClick={() => setConfirmPoolEnable(true)}>
              Enable Experimental Pooling…
            </button>
          ) : null}
        </div>
      )}

      <div className="row">
        <button type="button" className="primary" onClick={() => openQuickAdd()}>
          <Icon name="plus" size={15} />
          Add API Key
        </button>
        <button type="button" onClick={() => setGroupDialog({ mode: "create", name: "" })}>
          <Icon name="layers" size={15} />
          New Group
        </button>
        <button type="button" disabled={busy || credentials.length === 0} onClick={testAllKeys}>
          Test all keys
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={() =>
            run(async () => {
              const mods = await bridge.ListModels(true);
              onToast("success", `Refreshed ${mods.length} model(s)`);
            })
          }
        >
          Refresh models
        </button>
      </div>

      {filteredGroups.length === 0 ? <Empty>No groups or keys match this search.</Empty> : null}

      {filteredGroups.map((group) => {
        const isDef = isDefaultGroup(group.owner);
        const maskedKey = group.local_key_masked || (group.has_local_key ? "tmx_local_••••••••" : "not generated");
        return (
          <section key={group.owner.id} className="card stack group-card keys" data-testid={`group-${group.owner.id}`}>
            <div className="row">
              <Icon name="layers" size={18} />
              <h3>{group.owner.name}</h3>
              <Badge>{group.keys.length} {group.keys.length === 1 ? "key" : "keys"}</Badge>
              <Badge tone={poolingEnabled ? "warn" : "info"}>
                {poolingEnabled ? "Auto-pooling" : "Single active key"}
              </Badge>
              {group.owner.institutional_approval_ref ? (
                <Badge tone="info">{group.owner.institutional_approval_ref}</Badge>
              ) : null}
              <span className="spacer" />
              <button type="button" className="primary" onClick={() => openQuickAdd(group.owner.id)}>
                <Icon name="plus" size={14} />
                Add Key
              </button>
              <div className="actions-row">
                <IconActionButton
                  icon="sliders"
                  label="Edit group limits"
                  onClick={() => openLimitsDialog(group)}
                />
                <IconActionButton
                  icon="edit"
                  label={`Rename ${group.owner.name}`}
                  onClick={() => setGroupDialog({ mode: "rename", owner: group.owner, name: group.owner.name })}
                />
                {!isDef ? (
                  <IconActionButton
                    icon="trash"
                    label={`Delete ${group.owner.name}`}
                    danger
                    tooltipAlign="end"
                    onClick={() => setDeleteGroup(group.owner)}
                  />
                ) : null}
              </div>
            </div>

            <div className="group-local-key">
              <Icon name="key" size={15} />
              <span className="muted">Local API key:</span>
              <code>{maskedKey}</code>
              <span className="spacer" />
              <button
                type="button"
                onClick={() => {
                  if (isDef && !propGroups?.length && !status?.groups?.length) {
                    onCopyKey();
                  } else {
                    setCopyGroupKey(group);
                  }
                }}
              >
                <Icon name="copy" size={14} />
                Copy Local Key
              </button>
              <IconActionButton
                icon="rotate"
                label={`Rotate local key for ${group.owner.name}`}
                tooltipAlign="end"
                onClick={() => setRotateGroupKey(group)}
              />
            </div>

            <div className="group-pool-strip">
              <PoolStripItem
                name="Commercial Cloud"
                observed={group.commercial.observed_spend_microusd}
                limit={group.commercial.daily_limit_microusd}
                warning={group.commercial.warning_triggered}
                stopped={group.commercial.hard_stopped}
                healthy={group.commercial.keys_healthy}
                total={group.commercial.keys_total}
              />
              <PoolStripItem
                name="TAMUS Hosted"
                observed={group.hosted.observed_spend_microusd}
                limit={group.hosted.daily_limit_microusd}
                warning={group.hosted.warning_triggered}
                stopped={group.hosted.hard_stopped}
                healthy={group.hosted.keys_healthy}
                total={group.hosted.keys_total}
              />
            </div>

            {group.keys.length === 0 ? (
              <Empty>No TAMU API keys in {group.owner.name} yet. Click Add Key to add one.</Empty>
            ) : (
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th>Alias</th>
                      <th>Status</th>
                      <th>Commercial ($20)</th>
                      <th>TAMUS Hosted ($100)</th>
                      <th>Last used / tested</th>
                      <th>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {group.keys.map((item, idx) => {
                      const c = item.credential;
                      const isActiveKey = item.is_active && !poolingEnabled;
                      return (
                        <tr key={c.id} data-testid={`key-row-${c.id}`}>
                          <td>
                            <div className="row" style={{ gap: 6 }}>
                              <strong>{c.alias}</strong>
                              {isActiveKey ? <Badge tone="ok">Active</Badge> : null}
                            </div>
                            <div className="muted" style={{ fontSize: 11.5 }}>
                              {c.id}
                            </div>
                          </td>
                          <td>
                            <StatusCell item={item} now={now} poolingEnabled={poolingEnabled} />
                          </td>
                          <td>
                            <MiniMeter label={`${c.alias} Commercial`} bucket={item.commercial} defaultLimitMicro={20_000_000} />
                          </td>
                          <td>
                            <MiniMeter label={`${c.alias} TAMUS Hosted`} bucket={item.hosted} defaultLimitMicro={100_000_000} />
                          </td>
                          <td>
                            <div className="small">{c.last_used_at ? relativeTime(c.last_used_at) : "never used"}</div>
                            <div className="muted" style={{ fontSize: 11.5 }}>
                              {c.last_tested_at ? `tested ${formatDateTime(c.last_tested_at)}` : "never tested"}
                            </div>
                          </td>
                          <td>
                            <div className="actions-row">
                              {!poolingEnabled ? (
                                <IconActionButton
                                  icon={item.is_active ? "check" : "star"}
                                  label={item.is_active ? `Active key (${c.alias})` : `Set active key`}
                                  active={item.is_active}
                                  disabled={busy || item.is_active}
                                  onClick={() =>
                                    run(
                                      () => bridge.SetGroupActiveKey(group.owner.id, c.id),
                                      `Active key set to ${c.alias}`,
                                    )
                                  }
                                />
                              ) : null}
                              <IconActionButton
                                icon="bolt"
                                label="Test key"
                                disabled={busy}
                                onClick={() =>
                                  run(async () => {
                                    const r = await bridge.TestCredential(c.id);
                                    onToast(
                                      r.ok ? "success" : "error",
                                      r.ok ? `Key ${c.alias} ok (${r.latency_ms} ms)` : r.error || "Test failed",
                                    );
                                  })
                                }
                              />
                              <IconActionButton
                                icon="key"
                                label="Replace secret"
                                disabled={busy}
                                onClick={() => {
                                  setSecretFor({ cred: c });
                                  setAlias(c.alias);
                                  setSecret("");
                                }}
                              />
                              <IconActionButton
                                icon={c.enabled ? "pause" : "play"}
                                label={c.enabled ? "Pause key" : "Enable key"}
                                disabled={busy}
                                onClick={() =>
                                  run(
                                    () =>
                                      bridge
                                        .UpsertCredential({
                                          id: c.id,
                                          account_id: c.account_id,
                                          alias: c.alias,
                                          priority: c.priority,
                                          enabled: !c.enabled,
                                        })
                                        .then(() => undefined),
                                    c.enabled ? "Key paused" : "Key enabled",
                                  )
                                }
                              />
                              <IconActionButton
                                icon="chevronUp"
                                label="Move up"
                                disabled={busy || idx === 0}
                                onClick={() => reorder(group, c, -1)}
                              />
                              <IconActionButton
                                icon="chevronDown"
                                label="Move down"
                                disabled={busy || idx === group.keys.length - 1}
                                onClick={() => reorder(group, c, 1)}
                              />
                              <IconActionButton
                                icon="trash"
                                label="Remove key locally"
                                danger
                                tooltipAlign="end"
                                disabled={busy}
                                onClick={() => setRemoveCred(c)}
                              />
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        );
      })}

      <section className="card" data-testid="local-gateway-key">
        <h3>Default Local Gateway Key</h3>
        <p className="muted">
          Endpoint <strong>{status?.inference_url || "http://127.0.0.1:4000/v1"}</strong> · Vault {status?.vault_backend || "OS vault"}. Use your
          group&apos;s local key (never your upstream TAMU key) when connecting IDEs.
        </p>
        <div className="row">
          <button type="button" onClick={onCopyKey}>
            Copy Local Key
          </button>
          <button
            type="button"
            onClick={() => {
              const def = allGroups[0];
              if (def) setRotateGroupKey(def);
            }}
          >
            Rotate Local Key
          </button>
        </div>
      </section>

      {quickOpen ? (
        <ConfirmDialog
          title="Add API Key"
          confirmLabel="Save API Key"
          onCancel={() => {
            setQuickSecret("");
            setQuickOpen(false);
          }}
          onConfirm={saveQuickKey}
        >
          <p className="muted">
            One TAMU API key gives access to both <strong>Commercial Cloud</strong> ($20/day) and <strong>TAMUS Hosted</strong> ($100/day)
            allowances. TamuMux stores keys strictly in your OS credential vault and never displays them again after saving.
          </p>
          <label>
            Group
            <select value={quickGroupId} onChange={(e) => setQuickGroupId(e.target.value)}>
              {allGroups.map((g) => (
                <option key={g.owner.id} value={g.owner.id}>
                  {g.owner.name}
                </option>
              ))}
            </select>
          </label>
          <label>
            Key alias
            <input value={quickAlias} onChange={(e) => setQuickAlias(e.target.value)} autoComplete="off" />
          </label>
          <label>
            API key
            <input
              type="password"
              value={quickSecret}
              onChange={(e) => setQuickSecret(e.target.value)}
              autoComplete="new-password"
              placeholder="Paste API key (stored in OS vault only)"
            />
          </label>
          <label className="inline">
            <input type="checkbox" checked={quickTestAfter} onChange={(e) => setQuickTestAfter(e.target.checked)} />
            Test key &amp; refresh models after saving
          </label>
        </ConfirmDialog>
      ) : null}

      {groupDialog ? (
        <ConfirmDialog
          title={groupDialog.mode === "create" ? "New Group / Pool" : `Rename ${groupDialog.owner?.name}`}
          confirmLabel={groupDialog.mode === "create" ? "Create group" : "Save name"}
          onCancel={() => setGroupDialog(null)}
          onConfirm={saveGroup}
        >
          <p className="muted">
            Each group has its own isolated local API key, active TAMU key, and dual Commercial Cloud ($20/day) / TAMUS Hosted ($100/day) tracking.
          </p>
          <label>
            Group name
            <input
              value={groupDialog.name}
              onChange={(e) => setGroupDialog({ ...groupDialog, name: e.target.value })}
              placeholder="e.g. Work Pool"
              autoComplete="off"
            />
          </label>
        </ConfirmDialog>
      ) : null}

      {limitsDialog ? (
        <ConfirmDialog
          title={`Edit limits: ${limitsDialog.group.owner.name}`}
          confirmLabel="Save limits"
          onCancel={() => setLimitsDialog(null)}
          onConfirm={saveLimits}
        >
          <p className="muted">
            Updates daily budget limits, alert threshold, and opt-in hard cap behavior for all keys in{" "}
            <strong>{limitsDialog.group.owner.name}</strong>.
          </p>
          <label>
            Commercial daily limit ($)
            <input
              type="number"
              min="0"
              step="0.01"
              value={limitsDialog.commercial}
              onChange={(e) => setLimitsDialog({ ...limitsDialog, commercial: e.target.value })}
            />
          </label>
          <label>
            TAMUS Hosted daily limit ($)
            <input
              type="number"
              min="0"
              step="0.01"
              value={limitsDialog.hosted}
              onChange={(e) => setLimitsDialog({ ...limitsDialog, hosted: e.target.value })}
            />
          </label>
          <label>
            Alert threshold (%)
            <input
              type="number"
              min="0"
              max="100"
              step="1"
              value={limitsDialog.warnPct}
              onChange={(e) => setLimitsDialog({ ...limitsDialog, warnPct: e.target.value })}
            />
          </label>
          <label className="inline">
            <input
              type="checkbox"
              checked={limitsDialog.hardCap}
              onChange={(e) => setLimitsDialog({ ...limitsDialog, hardCap: e.target.checked })}
            />
            Opt-in hard cap (stop routing when limit reached)
          </label>
        </ConfirmDialog>
      ) : null}

      {deleteGroup ? (
        <ConfirmDialog
          title={`Delete group ${deleteGroup.name}?`}
          confirmLabel="Delete group"
          danger
          onCancel={() => setDeleteGroup(null)}
          onConfirm={() => {
            const target = deleteGroup;
            setDeleteGroup(null);
            void run(() => bridge.DeleteGroup(target.id), `Group "${target.name}" deleted`);
          }}
        >
          <p>
            This deletes the group <strong>{deleteGroup.name}</strong> and removes its keys from TamuMux and the local OS vault. It does{" "}
            <strong>not</strong> revoke keys at TAMU.
          </p>
        </ConfirmDialog>
      ) : null}

      {copyGroupKey ? (
        <ConfirmDialog
          title={`Copy local key for ${copyGroupKey.owner.name}?`}
          confirmLabel="Copy key to clipboard"
          onCancel={() => setCopyGroupKey(null)}
          onConfirm={() => {
            const target = copyGroupKey;
            setCopyGroupKey(null);
            void bridge
              .GetGroupLocalKey(target.owner.id, true)
              .then((res) => onToast("success", `Local key copied for ${target.owner.name} (${res.masked}).`))
              .catch((e) => onToast("error", toError(e).message));
          }}
        >
          <p>
            Copying this group&apos;s local key is a deliberate action. Requests using it route only to keys in{" "}
            <strong>{copyGroupKey.owner.name}</strong>. The full key goes to the OS clipboard and is never shown here.
          </p>
        </ConfirmDialog>
      ) : null}

      {rotateGroupKey ? (
        <ConfirmDialog
          title={`Rotate local key for ${rotateGroupKey.owner.name}?`}
          confirmLabel="Rotate key"
          danger
          onCancel={() => setRotateGroupKey(null)}
          onConfirm={() => {
            const target = rotateGroupKey;
            setRotateGroupKey(null);
            void run(async () => {
              const res = await bridge.RotateGroupLocalKey(target.owner.id, true);
              if (res.copied) {
                onToast("warning", `Local key rotated and copied (${res.masked}). Update connected IDE clients.`);
              } else {
                onToast("warning", `Local key rotated (${res.masked}), but clipboard copy failed. Use Copy Local Key to copy it.`);
              }
            });
          }}
        >
          <p>
            Rotating invalidates the current local bearer key for <strong>{rotateGroupKey.owner.name}</strong>. Connected clients using this group
            will need the new key.
          </p>
        </ConfirmDialog>
      ) : null}

      {secretFor ? (
        <ConfirmDialog
          title={`Replace key ${secretFor.cred.alias}`}
          confirmLabel="Replace secret"
          onCancel={() => {
            setSecret("");
            setSecretFor(null);
          }}
          onConfirm={saveSecret}
        >
          <p className="muted">Saved upstream secrets are never shown again. Enter a new secret only when replacing a key.</p>
          <label>
            Alias
            <input value={alias} onChange={(e) => setAlias(e.target.value)} autoComplete="off" />
          </label>
          <label>
            Secret
            <input
              type="password"
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
              autoComplete="new-password"
              placeholder="Leave blank to keep the saved secret"
            />
          </label>
        </ConfirmDialog>
      ) : null}

      {confirmPoolEnable ? (
        <ConfirmDialog
          title="Enable Experimental Multi-Account Pooling?"
          confirmLabel="I understand, enable pooling"
          danger
          onCancel={() => setConfirmPoolEnable(false)}
          onConfirm={() => {
            setConfirmPoolEnable(false);
            setMultiAccountPool(true);
          }}
        >
          <p>
            <strong>Policy warning:</strong> Pooling API keys across multiple Texas A&amp;M accounts is an experimental feature and may violate Texas
            A&amp;M University AI acceptable-use policies. TAMU Chat API allowances are intended for individual use; you are solely responsible for
            complying with institutional policies.
          </p>
          <p className="muted">
            When enabled, TamuMux automatically routes and fails over across enabled TAMU keys within each group when a key hits rate limiting, API
            errors, or a daily budget limit.
          </p>
        </ConfirmDialog>
      ) : null}

      {removeCred ? (
        <ConfirmDialog
          title={`Remove ${removeCred.alias} locally?`}
          confirmLabel="Remove locally"
          danger
          onCancel={() => setRemoveCred(null)}
          onConfirm={() => {
            const target = removeCred;
            setRemoveCred(null);
            void run(() => bridge.DeleteCredential(target.id), `${target.alias} removed from TamuMux`);
          }}
        >
          <p>
            This removes <strong>{removeCred.alias}</strong> from TamuMux and the local OS vault only. It does <strong>not</strong> revoke the key
            at TAMU or any upstream provider. Revoke compromised keys in the provider console separately.
          </p>
        </ConfirmDialog>
      ) : null}
    </div>
  );
}
