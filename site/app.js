"use strict";

const theme = document.querySelector("#theme");
theme.value = document.documentElement.dataset.preference;
theme.parentElement.hidden = false;
theme.addEventListener("change", () => {
  applyTheme(theme.value);
  try { localStorage.setItem("tamumux-theme", theme.value); }
  catch { /* Storage can be disabled. Keep the selection for this visit. */ }
});
themeQuery.addEventListener("change", () => {
  if (theme.value === "system") applyTheme("system");
});

// Chicago midnight is 05:00 UTC in daylight time or 06:00 UTC in standard time.
// Check the target date itself so the countdown spans 23- and 25-hour days.
const chicago = new Intl.DateTimeFormat("en-US", {
  timeZone: "America/Chicago", year: "numeric", month: "numeric", day: "numeric",
  hourCycle: "h23", hour: "numeric"
});
function nextReset(now) {
  const parts = Object.fromEntries(chicago.formatToParts(now).map(p => [p.type, Number(p.value)]));
  const early = Date.UTC(parts.year, parts.month - 1, parts.day + 1, 5);
  const midnight = chicago.formatToParts(early).find(p => p.type === "hour");
  return Number(midnight.value) === 0 ? early : early + 3600000;
}

const countdown = document.querySelector("#countdown");
let resetAt = 0;
function tick() {
  const now = Date.now();
  if (now >= resetAt) resetAt = nextReset(now);
  const seconds = Math.ceil((resetAt - now) / 1000);
  countdown.textContent = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60]
    .map(value => String(value).padStart(2, "0")).join(":");
}
tick();
countdown.parentElement.hidden = false;
setInterval(tick, 1000);

const simulate = document.querySelector("#simulate");
const route = document.querySelector("#route");
const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");

function setRouteActive(active) {
  simulate.classList.toggle("routing", active);
  if (reducedMotion.matches) {
    route.textContent = active ? "Hide request path" : "Show request path";
  } else {
    route.textContent = active ? "Pause simulation" : "Resume simulation";
  }
}

function resetRoute() {
  setRouteActive(!reducedMotion.matches);
}

resetRoute();
simulate.hidden = false;
simulate.addEventListener("click", () => setRouteActive(!simulate.classList.contains("routing")));
reducedMotion.addEventListener("change", resetRoute);

const clients = [
  ["OpenCode", "tamumux opencode install", document.querySelector("#client-tip").textContent],
  ["Claude Code", "tamumux connect claude-code", "Set ANTHROPIC_AUTH_TOKEN to the local key and launch Claude Code from that shell. Clear conflicting auth settings first."],
  ["Codex CLI", "tamumux connect codex", "Set TAMUMUX_LOCAL_API_KEY in your shell. Select the tamumux provider and a model from tamumux models list."],
  ["Zed", "tamumux connect zed", "Set TAMUMUX_API_KEY before launching Zed or paste the local key into the tamumux provider in Zed’s AI settings."],
  ["Aider", "tamumux connect aider", "Set OPENAI_API_KEY to your local key and launch Aider with the model name openai/MODEL_ID. Find IDs with tamumux models list."],
  ["Continue", "tamumux connect continue", "Set TAMUMUX_LOCAL_API_KEY to your local key in Continue’s private .env file for the IDE."],
  ["curl", 'curl -sS http://127.0.0.1:4000/v1/models -H "Authorization: Bearer $(tamumux keys local-copy)"', "Run this in Bash or zsh to list available models using the local key."]
];

function tabs(id, label, items, initial, onChange) {
  const bar = document.getElementById(id);
  bar.setAttribute("role", "tablist");
  bar.setAttribute("aria-label", label);
  const buttons = items.map(({ name, panel }, index) => {
    const button = document.createElement("button");
    button.type = "button";
    button.id = id + "-" + index;
    button.textContent = name;
    button.setAttribute("role", "tab");
    button.setAttribute("aria-controls", panel.id);
    panel.setAttribute("role", "tabpanel");
    panel.tabIndex = 0;
    button.addEventListener("click", () => select(index));
    button.addEventListener("keydown", event => {
      const destinations = {
        ArrowLeft: (index + items.length - 1) % items.length,
        ArrowRight: (index + 1) % items.length,
        Home: 0,
        End: items.length - 1
      };
      if (!Object.hasOwn(destinations, event.key)) return;
      event.preventDefault();
      const next = destinations[event.key];
      select(next);
      buttons[next].focus();
    });
    bar.append(button);
    return button;
  });

  function select(index, initialSelection = false) {
    buttons.forEach((button, i) => {
      button.tabIndex = i === index ? 0 : -1;
      button.setAttribute("aria-selected", String(i === index));
      items[i].panel.hidden = items[i].panel !== items[index].panel;
    });
    items[index].panel.setAttribute("aria-labelledby", buttons[index].id);
    onChange(index, initialSelection);
    if (!initialSelection && matchMedia("(prefers-reduced-motion: no-preference)").matches) {
      items[index].panel.animate([{ opacity: .6 }, { opacity: 1 }], { duration: 160 });
    }
  }
  select(initial, true);
  bar.hidden = false;
}

const instructions = document.querySelector("#client-instructions");
tabs("clients", "Client", clients.map(([name]) => ({ name, panel: instructions })), 0, index => {
  instructions.querySelector(".copy span").textContent = "Copy";
  document.querySelector("#setup-command").textContent = clients[index][1];
  document.querySelector("#client-tip").textContent = clients[index][2];
});

const platforms = Array.from(document.querySelectorAll(".platform"), panel => {
  const heading = panel.querySelector("h3");
  const name = heading.textContent;
  const [os, arch] = name.split(" ");
  heading.hidden = true;
  return { name, os, arch, panel };
});

function detectPlatform() {
  const os = navigator.userAgentData?.platform || navigator.platform || navigator.userAgent;
  if (/Android|iPhone|iPad|iPod|Mobile/i.test(navigator.userAgent)) return -1;
  return platforms.findIndex(({ panel }) => ({
    windows: /Win/i, macos: /Mac/i, linux: /Linux/i
  })[panel.id].test(os));
}

const recommended = document.querySelector("#recommended");
const detected = detectPlatform();
let selected = -1;
function recommend(index) {
  selected = index;
  const { os, arch, panel } = platforms[index];
  recommended.href = panel.querySelector(".primary").href;
  recommended.querySelector("span").textContent = "Download for " + os;
  document.querySelector("#arch").textContent = arch;
}

tabs("platforms", "Operating system", platforms, Math.max(detected, 0), (index, initial) => {
  if (!initial || detected !== -1) recommend(index);
});

// Keep every link on the same release, including checksums and alternate packages.
async function refreshRelease() {
  const repo = "Jeelo-byte/tamumux";
  const response = await fetch("https://api.github.com/repos/" + repo + "/releases/latest", {
    credentials: "omit", referrerPolicy: "no-referrer"
  });
  if (!response.ok) return;
  const { tag_name: tag, assets, draft, prerelease } = await response.json();
  if (draft || prerelease || !/^v\d+\.\d+\.\d+$/.test(tag) || !Array.isArray(assets)) return;
  const version = tag.slice(1);
  const current = document.querySelector("[data-version]").textContent.slice(1);
  const baseline = current.split(".").map(Number);
  const next = version.split(".").map(Number);
  const firstChange = next.findIndex((n, i) => n !== baseline[i]);
  if (firstChange < 0 || next[firstChange] <= baseline[firstChange]) return;

  const links = Array.from(document.querySelectorAll('#downloads a[href*="/releases/download/"]'));
  const names = links.map(link => link.href.split("/").pop().replace(current, version));
  const available = new Set(assets.map(asset => asset.name));
  if (!names.every(name => available.has(name))) return;
  links.forEach((link, i) => {
    link.href = "https://github.com/" + repo + "/releases/download/" + tag + "/" + names[i];
  });
  document.querySelectorAll("#downloads code[data-versioned]").forEach(code => {
    code.textContent = code.textContent.replaceAll(current, version);
  });
  document.querySelectorAll("[data-version]").forEach(label => { label.textContent = tag; });
  if (selected !== -1) recommend(selected);
}
refreshRelease().catch(() => { /* Offline and private repositories use the bundled release. */ });

const status = document.querySelector("#copy-status");
let resetStatus;
document.querySelectorAll(".copy").forEach(button => {
  button.hidden = false;
  const code = button.parentElement.querySelector("code");
  const label = button.querySelector("span");
  let reset;
  button.addEventListener("click", async () => {
    clearTimeout(reset);
    try {
      await navigator.clipboard.writeText(code.textContent);
      label.textContent = "Copied";
      status.textContent = "Copied to clipboard";
    } catch {
      const range = document.createRange();
      range.selectNodeContents(code);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      status.textContent = "Text selected. Use your device’s Copy command.";
    }
    clearTimeout(resetStatus);
    resetStatus = setTimeout(() => { status.textContent = ""; }, 3200);
    reset = setTimeout(() => { label.textContent = "Copy"; }, 1800);
  });
});
