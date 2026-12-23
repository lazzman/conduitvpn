/* Conduit VPN Gateway frontend — vanilla, no framework, one accent. */
"use strict";

const $ = (id) => document.getElementById(id);

/* ---- state pill ---- */
function setPill(state) {
  const pill = $("status-pill");
  pill.className = "pill";
  let cls = "pill-idle";
  if (state === "connected") cls = "pill-connected";
  else if (state === "connecting" || state === "fetching") cls = "pill-connecting";
  else if (state === "drifting" || state === "degraded" || state === "offline") cls = "pill-drifting";
  pill.classList.add(cls);
  const knownStates = ["idle", "fetching", "connecting", "connected", "drifting", "degraded", "offline"];
  const label = knownStates.includes(state) ? window.ConduitI18n.t(`status.${state}`) : String(state || "idle").toUpperCase();
  $("status-text").textContent = label;
  pill.setAttribute("aria-label", window.ConduitI18n.t("status.pillAria", { state: label }));
}

/* ---- uptime, connection state & shared UI state ---- */
let bootTs = Date.now() / 1000;
let lastState = null;
let networkMode = "";
let activeGroupID = (() => {
  try { return sessionStorage.getItem("conduit-active-group") || "default"; } catch (_) { return "default"; }
})();
let lockTargetGroupID = activeGroupID;
let lockTargetPinned = false;
let activeViewTab = "gateway";
let routeGroupsSignature = "";
let sessionExpired = false;
let gatewayOffline = false;
let consecutivePollFails = 0;
let activeEventSource = null;

function fmtUptime(sec) {
  if (!Number.isFinite(sec) || sec < 0) return "—";
  const s = Math.max(0, Math.floor(sec));
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  if (d > 0) return window.ConduitI18n.t("uptime.days", { days: d, hours: h });
  if (h > 0) return window.ConduitI18n.t("uptime.hours", { hours: h, minutes: m });
  return window.ConduitI18n.t("uptime.minutes", { minutes: m, seconds: s % 60 });
}

function updateConnectionBanner() {
  const banner = $("conn-banner");
  const text = $("conn-banner-text");
  const relogin = $("btn-relogin");
  if (!banner || !text) return;
  if (sessionExpired) {
    banner.hidden = false;
    text.textContent = window.ConduitI18n.t("conn.expired");
    if (relogin) relogin.hidden = false;
    setPill("offline");
  } else if (gatewayOffline) {
    banner.hidden = false;
    text.textContent = window.ConduitI18n.t("conn.offline");
    if (relogin) relogin.hidden = true;
    setPill("offline");
  } else {
    banner.hidden = true;
    text.textContent = "";
    if (relogin) relogin.hidden = true;
  }
}

function handleUnauthorized() {
  if (sessionExpired) return;
  sessionExpired = true;
  if (activeEventSource) {
    activeEventSource.close();
    activeEventSource = null;
  }
  updateConnectionBanner();
}

function markGatewayOnline() {
  consecutivePollFails = 0;
  if (gatewayOffline) {
    gatewayOffline = false;
    updateConnectionBanner();
  }
}

function markGatewayFailure() {
  consecutivePollFails++;
  if (consecutivePollFails >= 2 && !gatewayOffline && !sessionExpired) {
    gatewayOffline = true;
    updateConnectionBanner();
  }
}

async function apiFetch(url, opts) {
  const res = await fetch(url, opts);
  if (res.status === 401) {
    handleUnauthorized();
  }
  return res;
}

$("btn-relogin").addEventListener("click", () => {
  window.location.reload();
});

function toastIconSVG(variant) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.setAttribute("class", "toast-icon");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  if (variant === "err") {
    const c = document.createElementNS(ns, "circle");
    c.setAttribute("cx", "12"); c.setAttribute("cy", "12"); c.setAttribute("r", "9");
    svg.appendChild(c);
    path.setAttribute("d", "M15 9l-6 6M9 9l6 6");
  } else if (variant === "warn") {
    path.setAttribute("d", "M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0zM12 9v4M12 17h.01");
  } else {
    const c = document.createElementNS(ns, "circle");
    c.setAttribute("cx", "12"); c.setAttribute("cy", "12"); c.setAttribute("r", "9");
    svg.appendChild(c);
    path.setAttribute("d", "M8.5 12.5l2.5 2.5 4.5-5");
  }
  svg.appendChild(path);
  return svg;
}

/* ---- toast notifications (single stacked container, dismissible, icon-labeled & Alt+Z accessible) ---- */
function getActiveOpenDialog() {
  const dialogs = document.querySelectorAll("dialog[open]");
  return dialogs.length > 0 ? dialogs[dialogs.length - 1] : null;
}

function resolveToastRegion() {
  const openDlg = getActiveOpenDialog();
  if (openDlg) {
    let dlgRegion = openDlg.querySelector(":scope > .toast-region-dialog");
    if (!dlgRegion) {
      dlgRegion = document.createElement("div");
      dlgRegion.className = "toast-region toast-region-dialog";
      dlgRegion.setAttribute("aria-live", "polite");
      dlgRegion.setAttribute("aria-atomic", "false");
      openDlg.appendChild(dlgRegion);
    }
    return dlgRegion;
  }
  return $("toast-region");
}

function showToast(message, variant = "ok", actionLabel = null, onAction = null) {
  const region = resolveToastRegion();
  if (!region || !message) return;
  const el = document.createElement("div");
  el.className = `toast toast-${variant}`;
  if (variant === "err") el.setAttribute("role", "alert");
  el.appendChild(toastIconSVG(variant));
  const text = document.createElement("span");
  text.className = "toast-text";
  text.textContent = message;
  el.appendChild(text);
  if (actionLabel && typeof onAction === "function") {
    const act = document.createElement("button");
    act.type = "button";
    act.className = "btn btn-ghost btn-xs toast-action";
    act.textContent = actionLabel;
    act.setAttribute("aria-label", `${actionLabel}: ${message}`);
    act.addEventListener("click", () => {
      el.remove();
      onAction();
    });
    el.appendChild(act);
  }
  const closeBtn = document.createElement("button");
  closeBtn.type = "button";
  closeBtn.className = "toast-close";
  closeBtn.setAttribute("aria-label", window.ConduitI18n.t("action.dismiss"));
  closeBtn.textContent = "×";
  closeBtn.addEventListener("click", () => el.remove());
  el.appendChild(closeBtn);
  region.appendChild(el);

  const ttl = actionLabel ? 12000 : (variant === "err" ? 6000 : 3800);
  const effectiveTtl = actionLabel ? 20000 : ttl;
  if (actionLabel && actionLabel === window.ConduitI18n.t("action.undo")) {
    const actEl = el.querySelector(".toast-action");
    if (actEl) actEl.textContent = window.ConduitI18n.t("action.undoWithKey");
  }
  let timer = null;
  const startTimer = () => {
    clearTimeout(timer);
    timer = setTimeout(() => { el.remove(); }, effectiveTtl);
  };
  const pauseTimer = () => clearTimeout(timer);
  el.addEventListener("mouseenter", pauseTimer);
  el.addEventListener("mouseleave", startTimer);
  el.addEventListener("focusin", pauseTimer);
  el.addEventListener("focusout", startTimer);
  startTimer();
}

/* ---- unified confirm dialog ---- */
let confirmResolver = null;
function openConfirmDialog({ title, body, detail = "", confirmLabel = null, danger = true }) {
  const dlg = $("confirm-dialog");
  if (!dlg) return Promise.resolve(false);
  $("confirm-title").textContent = title || window.ConduitI18n.t("confirm.title");
  $("confirm-body").textContent = body || "";
  const detailEl = $("confirm-detail");
  if (detail) {
    detailEl.hidden = false;
    detailEl.textContent = detail;
  } else {
    detailEl.hidden = true;
    detailEl.textContent = "";
  }
  const okBtn = $("btn-confirm-ok");
  okBtn.textContent = confirmLabel || window.ConduitI18n.t("action.delete");
  okBtn.className = danger ? "btn btn-danger" : "btn";
  return new Promise((resolve) => {
    confirmResolver = resolve;
    dlg.showModal();
    requestAnimationFrame(() => $("btn-confirm-cancel")?.focus());
  });
}

function resolveConfirm(answer) {
  const dlg = $("confirm-dialog");
  if (dlg && dlg.open) dlg.close();
  if (confirmResolver) {
    const fn = confirmResolver;
    confirmResolver = null;
    fn(Boolean(answer));
  }
}

$("btn-confirm-ok").addEventListener("click", () => resolveConfirm(true));
$("btn-confirm-cancel").addEventListener("click", () => resolveConfirm(false));
$("btn-confirm-close").addEventListener("click", () => resolveConfirm(false));
$("confirm-dialog").addEventListener("cancel", (e) => {
  e.preventDefault();
  resolveConfirm(false);
});
$("confirm-dialog").addEventListener("click", (e) => {
  if (e.target === $("confirm-dialog")) resolveConfirm(false);
});

function wireDialogClose(dialogEl, isDirtyFn, resetDirtyFn) {
  if (!dialogEl) return;
  const attemptClose = async () => {
    if (isDirtyFn && isDirtyFn()) {
      const ok = await openConfirmDialog({
        title: window.ConduitI18n.t("form.discardTitle"),
        body: window.ConduitI18n.t("form.discardBody"),
        confirmLabel: window.ConduitI18n.t("form.discardBtn"),
        danger: true,
      });
      if (!ok) return;
    }
    if (resetDirtyFn) resetDirtyFn();
    dialogEl.close();
  };
  dialogEl.addEventListener("click", (e) => {
    if (e.target === dialogEl) attemptClose();
  });
  dialogEl.addEventListener("cancel", (e) => {
    if (isDirtyFn && isDirtyFn()) {
      e.preventDefault();
      attemptClose();
    }
  });
  return attemptClose;
}

/* ---- workspace view tabs (with ARIA roving tabindex & arrow keys) ---- */
function setActiveViewTab(viewName, focusTab = false) {
  const valid = ["gateway", "nodes", "logs"];
  activeViewTab = valid.includes(viewName) ? viewName : "gateway";
  try { sessionStorage.setItem("conduit-active-tab", activeViewTab); } catch (_) {}
  document.querySelectorAll("#view-tabs .view-tab").forEach((btn) => {
    const selected = btn.dataset.view === activeViewTab;
    btn.classList.toggle("active", selected);
    btn.setAttribute("aria-selected", String(selected));
    btn.setAttribute("tabindex", selected ? "0" : "-1");
    if (selected && focusTab) btn.focus();
  });
  valid.forEach((v) => {
    const pane = $(`view-${v}`);
    if (pane) pane.hidden = v !== activeViewTab;
  });
  if (activeViewTab === "nodes") {
    requestAnimationFrame(drawChart);
  }
}

document.querySelectorAll("#view-tabs .view-tab").forEach((btn) => {
  btn.addEventListener("click", () => setActiveViewTab(btn.dataset.view));
  btn.addEventListener("keydown", (e) => {
    const tabs = Array.from(document.querySelectorAll("#view-tabs .view-tab"));
    const idx = tabs.indexOf(btn);
    if (e.key === "ArrowRight") {
      e.preventDefault();
      setActiveViewTab(tabs[(idx + 1) % tabs.length].dataset.view, true);
    } else if (e.key === "ArrowLeft") {
      e.preventDefault();
      setActiveViewTab(tabs[(idx - 1 + tabs.length) % tabs.length].dataset.view, true);
    } else if (e.key === "Home") {
      e.preventDefault();
      setActiveViewTab(tabs[0].dataset.view, true);
    } else if (e.key === "End") {
      e.preventDefault();
      setActiveViewTab(tabs[tabs.length - 1].dataset.view, true);
    }
  });
});
try {
  const savedTab = sessionStorage.getItem("conduit-active-tab");
  if (savedTab) setActiveViewTab(savedTab);
} catch (_) {}

function routeGroupsStructuralSig(groups) {
  return groups.map((g) => [
    g.id, g.name, g.mode, g.country, g.node, g.enabled, g.state, g.detail,
    g.current_node ? `${g.current_node.host_name}:${g.current_node.ip}:${g.current_node.country_short}` : "",
    g.target_node ? g.target_node.host_name : "",
  ].join("\x1f")).join("\x1e");
}

function computeGatewayHealthState(snap) {
  if (sessionExpired || gatewayOffline) return "offline";
  const enabledGroups = routeGroups.filter((g) => g.enabled);
  const hasErrorInbound = inbounds.some((item) => item.enabled && item.status === "error");
  if (enabledGroups.some((g) => g.state === "drifting") || hasErrorInbound) return "degraded";
  if (enabledGroups.some((g) => g.state === "connecting" || g.state === "fetching")) return "connecting";
  if (enabledGroups.some((g) => g.state === "connected")) return "connected";
  if (enabledGroups.length > 0) return "idle";
  return snap ? (snap.state || "idle") : "idle";
}

function computeGatewayHealthDetail() {
  const issues = [];
  for (const g of routeGroups) {
    if (g.enabled && g.state === "drifting") issues.push(g.name || g.id);
  }
  for (const item of inbounds) {
    if (item.enabled && item.status === "error") issues.push(`${item.name || item.id} (:${item.port})`);
  }
  return issues.join(", ");
}

function setActiveGroupID(nextID) {
  const id = nextID || "default";
  if (activeGroupID === id) return;
  saveCurrentRouteDraft();
  activeGroupID = id;
  try { sessionStorage.setItem("conduit-active-group", id); } catch (_) {}
  if (!lockTargetPinned) lockTargetGroupID = id;
  syncGroupSelectors();
  restoreRouteDraftForGroup(id);
  populateRouteSelects(true);
  renderRouteGroups();
  renderTable(true);
  if (lastState) {
    renderState(lastState, { fromNetwork: false });
    renderLatencySummaryAndChart();
  }
}

function syncGroupSelectors() {
  const list = routeGroups.length > 0
    ? routeGroups
    : [{ id: "default", name: window.ConduitI18n.t("groups.defaultName"), mode: "auto" }];
  const validIDs = new Set(list.map((g) => g.id));
  const prevActive = activeGroupID;
  const prevLock = lockTargetGroupID;
  if (!validIDs.has(activeGroupID)) activeGroupID = list[0].id;
  try { sessionStorage.setItem("conduit-active-group", activeGroupID); } catch (_) {}
  if (!validIDs.has(lockTargetGroupID)) {
    lockTargetGroupID = activeGroupID;
    lockTargetPinned = false;
  }

  // Prune caches belonging to deleted route groups so recreated IDs never inherit stale state.
  for (const gid of Array.from(routeDraftsByGroup.keys())) {
    if (!validIDs.has(gid)) routeDraftsByGroup.delete(gid);
  }
  for (const gid of Array.from(latSeriesByGroup.keys())) {
    if (!validIDs.has(gid)) {
      latSeriesByGroup.delete(gid);
      latLastSampleAt.delete(gid);
    }
  }

  const sig = list.map((g) => `${g.id}:${g.name || g.id}`).join("|");
  const multiGroup = list.length > 1;
  let lockOverrideOpen = false;
  const lockSelEl = $("lock-target-group");
  if (lockSelEl) lockOverrideOpen = !lockSelEl.hidden;
  const fill = (id, selectedValue, hideWhenSingle = false) => {
    const sel = $(id);
    if (!sel) return;
    if (hideWhenSingle) sel.hidden = !multiGroup;
    if (sel.dataset.sig !== sig) {
      sel.replaceChildren();
      for (const g of list) {
        const opt = document.createElement("option");
        opt.value = g.id;
        opt.textContent = g.name || g.id;
        sel.appendChild(opt);
      }
      sel.dataset.sig = sig;
    }
    if (document.activeElement !== sel) {
      sel.value = selectedValue;
    }
  };
  fill("workspace-group-select", activeGroupID, true);
  fill("lock-target-group", lockTargetGroupID, false);
  const singleNameEl = $("workspace-group-single");
  const inspected = groupByID(activeGroupID) || list[0];
  const label = inspected ? (inspected.name || inspected.id) : window.ConduitI18n.t("groups.defaultName");
  if (singleNameEl) {
    singleNameEl.textContent = label;
    singleNameEl.hidden = multiGroup;
  }
  const wsMeta = $("workspace-group-meta");
  if (wsMeta && inspected) {
    const st = formatGroupState(inspected);
    wsMeta.textContent = `${formatGroupPolicy(inspected)} · ${st.text}`;
  }
  const quickLabel = $("quick-route-group-label");
  if (quickLabel) quickLabel.textContent = label;
  const latBadge = $("latency-group-badge");
  if (latBadge) {
    latBadge.textContent = label;
    latBadge.hidden = !multiGroup;
  }
  const nodeBadge = $("c-node-group");
  if (nodeBadge) {
    nodeBadge.textContent = label;
    nodeBadge.hidden = !multiGroup;
  }
  const lockWrap = document.querySelector(".lock-target-wrap");
  if (lockWrap) lockWrap.hidden = !multiGroup;
  const lockGrp = groupByID(lockTargetGroupID) || inspected;
  const lockLabel = lockGrp ? (lockGrp.name || lockGrp.id) : label;
  const lockNameEl = $("lock-target-name");
  if (lockNameEl) lockNameEl.textContent = lockLabel;
  const diverged = multiGroup && lockTargetGroupID !== activeGroupID;
  const lockWarnEl = $("lock-target-warn");
  if (lockWarnEl) lockWarnEl.hidden = !diverged;
  const lockChangeBtn = $("btn-lock-target-override");
  if (lockChangeBtn) lockChangeBtn.hidden = !multiGroup;
  const lockResetBtn = $("btn-lock-target-reset");
  if (lockResetBtn) lockResetBtn.hidden = !diverged;
  if (lockSelEl) lockSelEl.hidden = !(multiGroup && (lockOverrideOpen || diverged));
  const egressBadge = $("c-egress-group");
  if (egressBadge) {
    egressBadge.textContent = label;
    egressBadge.hidden = !multiGroup;
  }

  if (prevActive !== activeGroupID) {
    restoreRouteDraftForGroup(activeGroupID);
    populateRouteSelects(true);
    renderLatencySummaryAndChart();
    renderTable(true);
  } else if (prevLock !== lockTargetGroupID) {
    renderTable(true);
  }
}

/* ---- state render ---- */
function renderState(snap, { fromNetwork = true } = {}) {
  if (!snap || typeof snap !== "object" || snap.error) return;
  if (fromNetwork) markGatewayOnline();
  // Preserve config ports if an SSE payload omits them.
  if (lastState) {
    if (snap.ui_port == null && lastState.ui_port != null) snap.ui_port = lastState.ui_port;
    if (snap.proxy_port == null && lastState.proxy_port != null) snap.proxy_port = lastState.proxy_port;
  }
  lastState = snap;
  if (snap.network_mode) networkMode = snap.network_mode;
  if (typeof snap.uptime_sec === "number" && Number.isFinite(snap.uptime_sec)) {
    bootTs = Date.now() / 1000 - snap.uptime_sec;
  }

  if (Array.isArray(snap.route_groups)) {
    const nextSig = routeGroupsStructuralSig(snap.route_groups);
    routeGroups = snap.route_groups;
    syncGroupSelectors();
    if (nextSig !== routeGroupsSignature) {
      routeGroupsSignature = nextSig;
      renderRouteGroups();
      renderInbounds();
      renderTable();
      syncQuickRouteFromGroup(false);
    }
  } else {
    syncGroupSelectors();
  }

  const inspected = groupByID(activeGroupID);
  const n = inspected ? (inspected.current_node || null) : (snap.current_node || null);
  const target = inspected ? (inspected.target_node || null) : (snap.target_node || null);
  const detail = inspected ? (inspected.detail || "") : (snap.detail || "");

  $("c-node").textContent = n ? n.host_name : "—";
  $("c-node-sub").textContent = n
    ? `${n.country_short || "??"} · ${n.remote_host}:${n.remote_port} · ${n.remote_proto || "udp"}`
    : detail || "—";

  $("c-egress").textContent = n ? (n.ip || "—") : "—";
  $("c-egress-sub").textContent = n
    ? [countryRegionName(n.country_short, n.country_long), n.operator].filter(Boolean).join(" · ") || "—"
    : "—";

  if (Array.isArray(snap.inbounds)) {
    mergeInboundSummaries(snap.inbounds);
    const activeCount = snap.inbounds.filter((item) => item.status === "listening").length;
    $("c-proxy").textContent = `${activeCount} / ${snap.inbounds.length}`;
    $("c-proxy-sub").textContent = window.ConduitI18n.t("card.proxyMultiSub", {
      active: activeCount,
      groups: routeGroups.length || 1,
    });
  } else {
    $("c-proxy").textContent = snap.proxy_port || "7928";
    $("c-proxy-sub").textContent = window.ConduitI18n.t("card.proxySub");
  }

  const healthState = computeGatewayHealthState(snap);
  setPill(healthState);
  const pill = $("status-pill");
  if (pill) {
    if (healthState === "degraded") {
      const detailTxt = computeGatewayHealthDetail();
      pill.title = detailTxt ? window.ConduitI18n.t("status.degradedTip", { detail: detailTxt }) : "";
    } else {
      pill.title = "";
    }
  }
  $("c-uptime").textContent = fmtUptime(snap.uptime_sec);
  const uptimeSub = $("c-uptime-sub");
  if (uptimeSub) {
    const enabledGroups = routeGroups.filter((g) => g.enabled).length;
    const totalGroups = routeGroups.length || 1;
    const modeStr = snap.network_mode || networkMode || "host";
    uptimeSub.textContent = window.ConduitI18n.t("workspace.runtimeSub", {
      mode: modeStr,
      active: enabledGroups,
      total: totalGroups,
    });
    uptimeSub.title = window.ConduitI18n.t(modeStr === "container" ? "workspace.modeContainerTip" : "workspace.modeHostTip");
  }
  const blCount = snap.blacklist_count || 0;
  const blBadge = $("nodes-blacklist-badge");
  if (blBadge) {
    blBadge.textContent = String(blCount);
    blBadge.hidden = blCount === 0;
  }

  const switchBtn = $("btn-switch-node");
  if (switchBtn) {
    const isFixed = Boolean(inspected && inspected.mode === "fixed");
    const isDisabled = Boolean(inspected && !inspected.enabled);
    switchBtn.disabled = isFixed || isDisabled;
    switchBtn.title = isFixed
      ? window.ConduitI18n.t("workspace.switchNodeFixedHint")
      : window.ConduitI18n.t("action.switchNodeTitle");
  }
  const blCurBtn = $("btn-blacklist-current");
  if (blCurBtn) {
    blCurBtn.disabled = !(n && n.host_name);
  }
  const recoverGroupBtn = $("btn-recover-group-blacklist");
  if (recoverGroupBtn) {
    const isAllBlacklisted = Boolean(inspected && inspected.enabled && !n && detail === "all candidates blacklisted");
    recoverGroupBtn.hidden = !isAllBlacklisted;
    recoverGroupBtn.disabled = !isAllBlacklisted;
  }

  const healthBanner = $("health-banner");
  const healthText = $("health-banner-text");
  if (healthBanner && healthText) {
    if (healthState === "drifting") {
      const driftingNames = routeGroups.filter((g) => g.enabled && g.state === "drifting").map((g) => g.name || g.id);
      const groupStr = driftingNames.length ? driftingNames.join(", ") : (inspected ? (inspected.name || inspected.id) : window.ConduitI18n.t("groups.defaultName"));
      healthText.textContent = window.ConduitI18n.t("health.driftingBanner", { groups: groupStr });
      healthBanner.classList.add("is-error");
      healthBanner.hidden = false;
    } else if (healthState === "degraded") {
      const detailTxt = computeGatewayHealthDetail();
      healthText.textContent = window.ConduitI18n.t("health.degradedBanner", { detail: detailTxt || "—" });
      healthBanner.classList.remove("is-error");
      healthBanner.hidden = false;
    } else {
      healthBanner.hidden = true;
      healthText.textContent = "";
    }
  }
  if ($("status-popover") && !$("status-popover").hidden) {
    renderStatusPopover();
  }

  const hint = $("switch-hint");
  if (hint) {
    if (target && n && target.host_name && target.host_name !== n.host_name) {
      const grpPrefix = inspected ? `[${inspected.name || inspected.id}] ` : "";
      hint.hidden = false;
      hint.textContent = grpPrefix + window.ConduitI18n.t("card.switching", {
        target: target.host_name,
        current: n.host_name,
      });
    } else {
      hint.hidden = true;
      hint.textContent = "";
    }
  }
}

const wsSelect = $("workspace-group-select");
if (wsSelect) wsSelect.addEventListener("change", (e) => setActiveGroupID(e.target.value));

const lockOverrideBtn = $("btn-lock-target-override");
if (lockOverrideBtn) {
  lockOverrideBtn.addEventListener("click", () => {
    const sel = $("lock-target-group");
    if (!sel) return;
    sel.hidden = !sel.hidden;
    if (!sel.hidden) sel.focus();
  });
}
const lockResetBtn = $("btn-lock-target-reset");
if (lockResetBtn) {
  lockResetBtn.addEventListener("click", () => {
    lockTargetGroupID = activeGroupID;
    lockTargetPinned = false;
    const sel = $("lock-target-group");
    if (sel) sel.hidden = true;
    syncGroupSelectors();
    renderTable(true);
  });
}
const lockTargetSel = $("lock-target-group");
if (lockTargetSel) {
  lockTargetSel.addEventListener("change", (e) => {
    lockTargetGroupID = e.target.value || "default";
    lockTargetPinned = lockTargetGroupID !== activeGroupID;
    if (!lockTargetPinned) lockTargetSel.hidden = true;
    syncGroupSelectors();
    renderTable(true);
  });
}

function renderStatusPopover() {
  const body = $("status-popover-body");
  if (!body) return;
  body.replaceChildren();
  const detail = computeGatewayHealthDetail();
  if (!detail) {
    const okLine = document.createElement("div");
    okLine.textContent = window.ConduitI18n.t("health.allHealthy");
    body.appendChild(okLine);
  }
  if (routeGroups.length > 0) {
    const sec = document.createElement("div");
    sec.className = "status-popover-group";
    const title = document.createElement("div");
    title.className = "status-popover-title";
    title.textContent = window.ConduitI18n.t("health.groupsLabel");
    sec.appendChild(title);
    for (const g of routeGroups) {
      const row = document.createElement("div");
      row.className = "status-popover-row";
      const name = document.createElement("strong");
      name.textContent = g.name || g.id;
      const st = formatGroupState(g);
      const stEl = document.createElement("span");
      stEl.className = "status-inline" + (st.cls ? " " + st.cls : "");
      const dot = document.createElement("span");
      dot.className = "sdot";
      const txt = document.createElement("span");
      txt.textContent = st.text;
      stEl.append(dot, txt);
      row.append(name, stEl);
      sec.appendChild(row);
    }
    body.appendChild(sec);
  }
  if (inbounds.length > 0) {
    const sec = document.createElement("div");
    sec.className = "status-popover-group";
    const title = document.createElement("div");
    title.className = "status-popover-title";
    title.textContent = window.ConduitI18n.t("health.portsLabel");
    sec.appendChild(title);
    for (const item of inbounds) {
      const row = document.createElement("div");
      row.className = "status-popover-row";
      const name = document.createElement("strong");
      name.textContent = `${item.name || item.id} (:${item.port})`;
      const info = inboundStatusInfo(item, groupByID(item.route_group_id));
      const stEl = document.createElement("span");
      stEl.className = "status-inline" + (info.cls ? " " + info.cls : "");
      const dot = document.createElement("span");
      dot.className = "sdot";
      const txt = document.createElement("span");
      txt.textContent = info.text;
      stEl.append(dot, txt);
      row.append(name, stEl);
      sec.appendChild(row);
    }
    body.appendChild(sec);
  }
}

function setStatusPopoverOpen(open) {
  const pop = $("status-popover");
  const pill = $("status-pill");
  if (!pop || !pill) return;
  pop.hidden = !open;
  pill.setAttribute("aria-expanded", String(open));
  if (open) {
    renderStatusPopover();
    requestAnimationFrame(() => pop.focus());
  }
}

const statusPopClose = $("btn-status-popover-close");
if (statusPopClose) {
  statusPopClose.addEventListener("click", () => {
    setStatusPopoverOpen(false);
    $("status-pill")?.focus();
  });
}

$("status-pill").addEventListener("click", (e) => {
  e.stopPropagation();
  const pop = $("status-popover");
  if (!pop) return;
  setStatusPopoverOpen(pop.hidden);
});
document.addEventListener("click", (e) => {
  const pop = $("status-popover");
  if (pop && !pop.hidden && !e.target.closest(".status-pill-wrap")) {
    setStatusPopoverOpen(false);
  }
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") {
    const pop = $("status-popover");
    if (pop && !pop.hidden) {
      setStatusPopoverOpen(false);
      $("status-pill")?.focus();
    }
  }
});

const healthLogsBtn = $("btn-health-logs");
if (healthLogsBtn) {
  healthLogsBtn.addEventListener("click", () => setActiveViewTab("logs", true));
}

const logoutBtn = $("btn-logout");
async function performLogout(triggerBtn) {
  if (triggerBtn) triggerBtn.disabled = true;
  try {
    await fetch("./api/logout", { method: "POST" });
  } catch (_) {}
  if (activeEventSource) { activeEventSource.close(); activeEventSource = null; }
  location.href = "./";
}
if (logoutBtn) {
  logoutBtn.addEventListener("click", () => performLogout(logoutBtn));
}

function syncMobileMoreMenuLabels() {
  const langBtn = $("btn-mobile-lang");
  if (langBtn && window.ConduitI18n) {
    const cur = window.ConduitI18n.locale ? window.ConduitI18n.locale() : "zh-CN";
    const names = { "zh-CN": "简体中文", "zh-TW": "繁體中文", "en": "English" };
    langBtn.textContent = window.ConduitI18n.t("mobile.languageCycle", { name: names[cur] || cur });
  }
  const themeBtn = $("btn-mobile-theme");
  if (themeBtn && window.ConduitTheme) {
    const curTheme = document.documentElement.dataset.themePref || localStorage.getItem("conduit-theme") || "system";
    const keyMap = { system: "theme.system", dark: "theme.dark", light: "theme.light" };
    themeBtn.textContent = window.ConduitI18n.t(keyMap[curTheme] || "theme.system");
  }
}
function setMobileMoreOpen(open) {
  const menu = $("mobile-more-menu");
  const btn = $("btn-mobile-more");
  if (!menu || !btn) return;
  menu.hidden = !open;
  btn.setAttribute("aria-expanded", String(open));
  if (open) syncMobileMoreMenuLabels();
}
if ($("btn-mobile-more")) {
  $("btn-mobile-more").addEventListener("click", (e) => {
    e.stopPropagation();
    const menu = $("mobile-more-menu");
    if (menu) setMobileMoreOpen(menu.hidden);
  });
}
document.addEventListener("click", (e) => {
  const menu = $("mobile-more-menu");
  if (menu && !menu.hidden && !e.target.closest(".mobile-more-wrap")) setMobileMoreOpen(false);
});
if ($("btn-mobile-lang")) {
  $("btn-mobile-lang").addEventListener("click", () => {
    const order = ["zh-CN", "zh-TW", "en"];
    const cur = window.ConduitI18n.locale ? window.ConduitI18n.locale() : "zh-CN";
    const next = order[(order.indexOf(cur) + 1) % order.length];
    const opt = document.querySelector(`.language-option[data-language="${next}"]`);
    if (opt) opt.click();
    syncMobileMoreMenuLabels();
  });
}
if ($("btn-mobile-theme")) {
  $("btn-mobile-theme").addEventListener("click", () => {
    const order = ["system", "dark", "light"];
    const cur = localStorage.getItem("conduit-theme") || "system";
    const next = order[(order.indexOf(cur) + 1) % order.length];
    const opt = document.querySelector(`.theme-option[data-theme="${next}"]`);
    if (opt) opt.click();
    syncMobileMoreMenuLabels();
  });
}
if ($("btn-mobile-sources")) {
  $("btn-mobile-sources").addEventListener("click", () => { setMobileMoreOpen(false); $("btn-sources")?.click(); });
}
if ($("btn-mobile-help")) {
  $("btn-mobile-help").addEventListener("click", () => { setMobileMoreOpen(false); openHelpDialog(); });
}
if ($("btn-mobile-logout")) {
  $("btn-mobile-logout").addEventListener("click", () => { setMobileMoreOpen(false); performLogout($("btn-mobile-logout")); });
}

async function switchRouteGroupNode(groupID, triggerBtn) {
  const grp = groupByID(groupID);
  const groupName = grp ? (grp.name || grp.id) : groupID;
  const prevText = triggerBtn ? triggerBtn.textContent : "";
  if (triggerBtn) {
    triggerBtn.disabled = true;
    triggerBtn.textContent = window.ConduitI18n.t("action.switchingNode");
  }
  try {
    const res = await apiFetch(`./api/route-groups/${encodeURIComponent(groupID)}/switch`, { method: "POST" });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      showToast(apiErrorText(body, "errors.no_alternative_node"), "err");
      return;
    }
    const snapRes = await apiFetch("./api/state").catch(() => null);
    if (snapRes && snapRes.ok) {
      const snap = await snapRes.json().catch(() => null);
      if (snap) renderState(snap);
    }
    await loadRouteGroups();
    const nextHost = body && body.current_node && body.current_node.host_name;
    if (nextHost) {
      showToast(window.ConduitI18n.t("workspace.switchNodeDone", { group: groupName, host: nextHost }), "ok");
    } else {
      showToast(window.ConduitI18n.t("workspace.switchNodeRequested", { group: groupName }), "ok");
    }
  } catch (_) {
    showToast(window.ConduitI18n.t("errors.network"), "err");
  } finally {
    if (triggerBtn) {
      triggerBtn.textContent = prevText;
      if (lastState) renderState(lastState, { fromNetwork: false });
      else triggerBtn.disabled = false;
    }
  }
}

async function restoreSingleBlacklistNode(host, triggerBtn) {
  if (!host) return false;
  if (triggerBtn) triggerBtn.disabled = true;
  try {
    const res = await apiFetch("./api/actions/restore-blacklist-node", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ host }),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      showToast(apiErrorText(body, "blacklist.restoreFailed"), "err");
      return false;
    }
    await Promise.all([
      $("blacklist-dialog")?.open ? loadBlacklistManager() : Promise.resolve(),
      loadNodes(),
      apiFetch("./api/state").then((r) => r.ok ? r.json() : null).then((snap) => { if (snap) renderState(snap); }),
    ]);
    showToast(window.ConduitI18n.t("blacklist.restoredSingleToast", { host }), "ok");
    return true;
  } catch (_) {
    showToast(window.ConduitI18n.t("errors.network"), "err");
    return false;
  } finally {
    if (triggerBtn) triggerBtn.disabled = false;
  }
}

async function blacklistNodeHost(host, triggerBtn, { confirmActive = false } = {}) {
  if (!host) return;
  const isActiveLive = routeGroups.some((g) => g.enabled && g.current_node && g.current_node.host_name === host);
  if (confirmActive || isActiveLive) {
    const ok = await openConfirmDialog({
      title: window.ConduitI18n.t("blacklist.confirmTitle", { host }),
      body: window.ConduitI18n.t("blacklist.confirmBody"),
      detail: host,
      confirmLabel: window.ConduitI18n.t("action.blacklistNode"),
      danger: true,
    });
    if (!ok) return;
  }
  if (triggerBtn) triggerBtn.disabled = true;
  try {
    const res = await apiFetch("./api/blacklist", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ host, reason: "manual" }),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      showToast(apiErrorText(body, "nodes.blacklistFailed"), "err");
      return;
    }
    const snapRes = await apiFetch("./api/state").catch(() => null);
    if (snapRes && snapRes.ok) {
      const snap = await snapRes.json().catch(() => null);
      if (snap) renderState(snap);
    }
    await Promise.all([loadRouteGroups(), loadNodes()]);
    showToast(window.ConduitI18n.t("nodes.blacklistedToast", { host }), "ok", window.ConduitI18n.t("action.undo"), async () => {
      await restoreSingleBlacklistNode(host);
    });
  } catch (_) {
    showToast(window.ConduitI18n.t("errors.network"), "err");
  } finally {
    if (triggerBtn) triggerBtn.disabled = false;
  }
}

const switchNodeBtn = $("btn-switch-node");
if (switchNodeBtn) {
  switchNodeBtn.addEventListener("click", () => switchRouteGroupNode(activeGroupID, switchNodeBtn));
}
const blacklistCurBtn = $("btn-blacklist-current");
if (blacklistCurBtn) {
  blacklistCurBtn.addEventListener("click", () => {
    const grp = groupByID(activeGroupID);
    const cur = grp ? grp.current_node : (lastState ? lastState.current_node : null);
    if (cur && cur.host_name) blacklistNodeHost(cur.host_name, blacklistCurBtn, { confirmActive: true });
  });
}
const recoverGroupBlBtn = $("btn-recover-group-blacklist");
if (recoverGroupBlBtn) {
  recoverGroupBlBtn.addEventListener("click", () => {
    const grp = groupByID(activeGroupID);
    if (grp && grp.mode === "fixed" && grp.node) {
      const host = String(grp.node).trim();
      openBlacklistDialog({ text: host, country: "", scope: "all", autoTest: true, hosts: [host] });
      return;
    }
    const rawCountry = grp && grp.mode === "country"
      ? String(grp.country || "").split(",").map((c) => c.trim().toUpperCase()).filter(Boolean).join(",")
      : "";
    openBlacklistDialog({ country: rawCountry, scope: "in_pool", autoTest: true, rawCountry });
  });
}

/* ---- blacklist manager ---- */
let blacklistEntries = {};
let blacklistTest = { running: false, total: 0, completed: 0, results: [] };
let blacklistPollTimer = null;
let blacklistFilterText = "";
let blacklistFilterCountry = "";
let blacklistFilterScope = "all";
const selectedBlacklistHosts = new Set();
const selectedNodeHosts = new Set();

const LEGACY_AUTO_BLACKLIST_PREFIXES = [
  "tcp preflight failed",
  "authentication failed",
  "connect failed",
  "handshake timeout",
  "initial probe degraded",
  "standby health degraded",
  "standby stale probe failed",
  "health degraded",
  "probe failed",
  "tunnel exited",
  "openvpn exited",
  "process exited",
  "preserved tunnel exited",
  "context deadline exceeded",
  "context canceled",
];

function isManualBlacklistEntry(entry) {
  if (!entry) return false;
  const src = String(entry.source || "").trim().toLowerCase();
  if (src) return src === "manual";
  const reason = String(entry.reason || "").trim().toLowerCase();
  if (!reason) return true;
  return !LEGACY_AUTO_BLACKLIST_PREFIXES.some((prefix) => reason.startsWith(prefix));
}

function blacklistSourceLabel(entry) {
  return window.ConduitI18n.t(isManualBlacklistEntry(entry) ? "blacklist.sourceManual" : "blacklist.sourceAuto");
}

function hasBlacklistFilter() {
  return Boolean(blacklistFilterText.trim() || blacklistFilterCountry || blacklistFilterScope !== "all");
}

function getFilteredBlacklistData() {
  const allEntries = Object.entries(blacklistEntries).sort(([a], [b]) => a.localeCompare(b));
  const nodeByHost = new Map(nodes.map((n) => [n.host_name, n]));
  const q = blacklistFilterText.trim().toLowerCase();
  const wantedCountries = blacklistFilterCountry
    ? new Set(blacklistFilterCountry.split(",").map((c) => c.trim().toUpperCase()).filter(Boolean))
    : null;
  const filtered = allEntries.filter(([host, entry]) => {
    const n = nodeByHost.get(host);
    if (blacklistFilterScope === "in_pool" && !n) return false;
    if (blacklistFilterScope === "missing" && n) return false;
    if (wantedCountries && wantedCountries.size > 0) {
      const cc = n ? displayCountryCode(n) : "";
      if (!wantedCountries.has(cc)) return false;
    }
    if (!q) return true;
    const hay = [
      host,
      entry && entry.reason,
      entry && entry.source,
      n && n.ip,
      n && displayCountryCode(n),
      n && countryRegionName(displayCountryCode(n), n.country_long),
    ].filter(Boolean).join(" ").toLowerCase();
    return hay.includes(q);
  });
  return { allEntries, filtered, nodeByHost };
}

function populateBlacklistCountryFilter(nodeByHost) {
  const el = $("blacklist-filter-country");
  if (!el) return;
  const countries = {};
  for (const host of Object.keys(blacklistEntries)) {
    const n = nodeByHost.get(host);
    if (!n) continue;
    const cc = displayCountryCode(n);
    if (cc) countries[cc] = countryRegionName(cc, n.country_long);
  }
  if (blacklistFilterCountry && !countries[blacklistFilterCountry]) {
    const parts = blacklistFilterCountry.split(",").map((c) => c.trim().toUpperCase()).filter(Boolean);
    if (parts.length > 1) {
      countries[blacklistFilterCountry] = parts.map((c) => countryRegionName(c)).join(" / ");
    } else if (parts.length === 1) {
      countries[parts[0]] = countryRegionName(parts[0]);
    }
  }
  blacklistFilterCountry = fillSelect(
    "blacklist-filter-country",
    Object.keys(countries).sort().map((code) => ({ value: code, label: code + " · " + countries[code] })),
    blacklistFilterCountry,
    window.ConduitI18n.t("nodes.allCountries")
  );
}

function updateBlacklistSelectionUI(visibleHosts) {
  const btn = $("btn-blacklist-restore-selected");
  const allCb = $("blacklist-select-all");
  const hosts = Array.isArray(visibleHosts) ? visibleHosts : Object.keys(blacklistEntries);
  for (const h of Array.from(selectedBlacklistHosts)) {
    if (!blacklistEntries[h]) selectedBlacklistHosts.delete(h);
  }
  const count = selectedBlacklistHosts.size;
  if (btn) {
    btn.hidden = count === 0;
    btn.disabled = blacklistTest.running || count === 0;
    btn.textContent = window.ConduitI18n.t("blacklist.restoreSelected", { count });
  }
  if (allCb) {
    const visSelected = hosts.filter((h) => selectedBlacklistHosts.has(h)).length;
    allCb.disabled = hosts.length === 0;
    allCb.checked = hosts.length > 0 && visSelected === hosts.length;
    allCb.indeterminate = visSelected > 0 && visSelected < hosts.length;
  }
}

function updateNodeSelectionUI(visibleHosts) {
  const bar = $("node-batch-bar");
  const cntEl = $("node-batch-count");
  const blBtn = $("btn-nodes-batch-blacklist");
  const restoreBtn = $("btn-nodes-batch-restore");
  const allCb = $("node-select-all");
  const nodeByHost = new Map(nodes.map((n) => [n.host_name, n]));
  for (const h of Array.from(selectedNodeHosts)) {
    if (!nodeByHost.has(h)) selectedNodeHosts.delete(h);
  }
  const count = selectedNodeHosts.size;
  const selectedHosts = Array.from(selectedNodeHosts);
  const blSelectedCount = selectedHosts.filter((h) => Boolean(nodeByHost.get(h)?.blacklist)).length;
  const activeSelectedCount = count - blSelectedCount;
  if (bar) bar.hidden = count === 0;
  if (cntEl) cntEl.textContent = window.ConduitI18n.t("nodes.selectedCount", { count });
  if (blBtn) {
    blBtn.hidden = activeSelectedCount === 0;
    blBtn.textContent = window.ConduitI18n.t("nodes.blacklistSelected", { count: activeSelectedCount });
  }
  if (restoreBtn) {
    restoreBtn.hidden = blSelectedCount === 0;
    restoreBtn.textContent = window.ConduitI18n.t("nodes.restoreSelected", { count: blSelectedCount });
  }
  if (allCb && Array.isArray(visibleHosts)) {
    const visSelected = visibleHosts.filter((h) => selectedNodeHosts.has(h)).length;
    allCb.disabled = visibleHosts.length === 0;
    allCb.checked = visibleHosts.length > 0 && visSelected === visibleHosts.length;
    allCb.indeterminate = visSelected > 0 && visSelected < visibleHosts.length;
  }
}

function formatBlacklistTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : new Intl.DateTimeFormat(window.ConduitI18n.locale(), {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
  }).format(date);
}

function renderBlacklistManager() {
  const tbody = document.querySelector("#blacklist-table tbody");
  const { allEntries, filtered: entries, nodeByHost } = getFilteredBlacklistData();
  populateBlacklistCountryFilter(nodeByHost);
  const clearBtn = $("btn-blacklist-clear-filters");
  if (clearBtn) clearBtn.hidden = !hasBlacklistFilter();
  const resultByHost = new Map((blacklistTest.results || []).map((r) => [r.host, r]));
  const completed = blacklistTest.completed || 0;
  const hasTestRun = Boolean(blacklistTest.running || blacklistTest.started_at || blacklistTest.finished_at);
  const total = hasTestRun && Number.isFinite(blacklistTest.total) ? blacklistTest.total : allEntries.length;
  $("blacklist-progress").textContent = blacklistTest.running
    ? window.ConduitI18n.t("blacklist.progressRunning", { completed, total })
    : (blacklistTest.started_at ? window.ConduitI18n.t("blacklist.progressDone", { completed, total }) : (total ? window.ConduitI18n.t("blacklist.notTested") : window.ConduitI18n.t("blacklist.quarantinedCount", { count: 0 })));

  const filteredActive = hasBlacklistFilter();
  $("btn-blacklist-test").disabled = blacklistTest.running || entries.length === 0;
  $("btn-blacklist-test").textContent = blacklistTest.running
    ? window.ConduitI18n.t("blacklist.testing")
    : (filteredActive
      ? window.ConduitI18n.t("blacklist.testFiltered", { count: entries.length })
      : window.ConduitI18n.t("blacklist.test"));
  const passed = allEntries.filter(([host]) => resultByHost.get(host)?.status === "passed").length;
  $("btn-blacklist-restore").disabled = blacklistTest.running || passed === 0;

  const visibleHosts = entries.map(([host]) => host);
  tbody.replaceChildren();
  if (entries.length === 0) {
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 7;
    td.className = "empty-note";
    td.textContent = window.ConduitI18n.t(allEntries.length > 0 && filteredActive ? "blacklist.filterEmpty" : "blacklist.emptyDetail");
    tr.appendChild(td);
    tbody.appendChild(tr);
    updateBlacklistSelectionUI(visibleHosts);
    return;
  }
  const cell = (className, value, title = "", labelKey = "") => {
    const td = document.createElement("td");
    td.className = className;
    td.textContent = value;
    if (title) td.title = title;
    if (labelKey) td.dataset.label = window.ConduitI18n.t(labelKey);
    return td;
  };
  for (const [host, entry] of entries) {
    const tr = document.createElement("tr");
    const selTd = document.createElement("td");
    selTd.className = "sel-col";
    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.checked = selectedBlacklistHosts.has(host);
    cb.setAttribute("aria-label", window.ConduitI18n.t("nodes.selectRow", { host }));
    cb.addEventListener("change", () => {
      if (cb.checked) selectedBlacklistHosts.add(host);
      else selectedBlacklistHosts.delete(host);
      updateBlacklistSelectionUI(visibleHosts);
    });
    selTd.appendChild(cb);
    tr.appendChild(selTd);
    const n = nodeByHost.get(host);
    const cc = n ? displayCountryCode(n) : "";
    const nodeText = n
      ? `${countryRegionName(cc, n.country_long) || "—"} · ${n.ip || "—"}`
      : window.ConduitI18n.t("blacklist.nodeMissing");
    const result = resultByHost.get(host) || { status: "pending" };
    const label = window.ConduitI18n.t(`blacklist.${result.status || "unknown"}`);
    const detail = result.code ? window.ConduitI18n.errorMessage(result) : label;
    const hostTd = cell("host-cell cell-primary", "", host);
    const hostSpan = document.createElement("span");
    hostSpan.textContent = host;
    const srcTag = document.createElement("span");
    srcTag.className = "blacklist-source-tag";
    srcTag.textContent = blacklistSourceLabel(entry);
    hostTd.append(hostSpan, srcTag);
    tr.appendChild(hostTd);
    tr.appendChild(cell("ip-cell", nodeText, nodeText, "blacklist.node"));
    tr.appendChild(cell("", entry.reason || "—", entry.reason || "", "blacklist.reason"));
    tr.appendChild(cell("mono", formatBlacklistTime(entry.marked_at), "", "blacklist.time"));
    tr.appendChild(cell(`blacklist-result ${result.status}`, detail, detail, "blacklist.result"));
    const actTd = document.createElement("td");
    actTd.className = "act-col";
    const restoreOneBtn = document.createElement("button");
    restoreOneBtn.type = "button";
    restoreOneBtn.className = "btn btn-ghost btn-xs";
    restoreOneBtn.textContent = window.ConduitI18n.t("action.restoreNode");
    restoreOneBtn.disabled = blacklistTest.running;
    restoreOneBtn.addEventListener("click", () => restoreSingleBlacklistNode(host, restoreOneBtn));
    actTd.appendChild(restoreOneBtn);
    tr.appendChild(actTd);
    tbody.appendChild(tr);
  }
  updateBlacklistSelectionUI(visibleHosts);
}

async function loadBlacklistManager() {
  const errEl = $("blacklist-err");
  const retryBtn = $("btn-blacklist-retry");
  setFormMessage(errEl, "", false);
  if (retryBtn) retryBtn.hidden = true;
  try {
    const [entriesResponse, testResponse] = await Promise.all([
      apiFetch("./api/blacklist"),
      apiFetch("./api/actions/test-blacklist"),
    ]);
    if (!entriesResponse.ok || !testResponse.ok) {
      setFormMessage(errEl, window.ConduitI18n.t("blacklist.loadFailed"), true);
      if (retryBtn) retryBtn.hidden = false;
      return;
    }
    blacklistEntries = await entriesResponse.json();
    blacklistTest = await testResponse.json();
    renderBlacklistManager();
    clearTimeout(blacklistPollTimer);
    if ($("blacklist-dialog").open && blacklistTest.running) {
      blacklistPollTimer = setTimeout(loadBlacklistManager, 900);
    }
  } catch (_) {
    setFormMessage(errEl, window.ConduitI18n.t("blacklist.loadFailed"), true);
    if (retryBtn) retryBtn.hidden = false;
  }
}

async function startBlacklistVerification(opts = null) {
  const btn = $("btn-blacklist-test");
  if (btn) btn.disabled = true;
  try {
    const fetchInit = { method: "POST" };
    if (opts && ((Array.isArray(opts.hosts) && opts.hosts.length > 0) || opts.country || opts.in_pool_only)) {
      fetchInit.headers = { "Content-Type": "application/json" };
      fetchInit.body = JSON.stringify(opts);
    }
    const response = await apiFetch("./api/actions/test-blacklist", fetchInit);
    const body = await response.json().catch(() => ({}));
    if (!response.ok) {
      showToast(apiErrorText(body, "blacklist.testFailed"), "err");
      return;
    }
    await loadBlacklistManager();
  } catch (_) {
    showToast(window.ConduitI18n.t("errors.network"), "err");
  } finally {
    const { filtered } = getFilteredBlacklistData();
    if (btn) btn.disabled = blacklistTest.running || filtered.length === 0;
  }
}

async function openBlacklistDialog(preset = null) {
  if (preset && typeof preset === "object") {
    blacklistFilterText = preset.text || "";
    blacklistFilterCountry = preset.country || "";
    blacklistFilterScope = preset.scope || "all";
    if ($("blacklist-filter-text")) $("blacklist-filter-text").value = blacklistFilterText;
    if ($("blacklist-filter-country")) $("blacklist-filter-country").value = blacklistFilterCountry;
    if ($("blacklist-filter-scope")) $("blacklist-filter-scope").value = blacklistFilterScope;
  }
  const dialog = $("blacklist-dialog");
  dialog.showModal();
  requestAnimationFrame(() => {
    const btn = $("btn-blacklist-test");
    if (btn && !btn.disabled) btn.focus();
    else $("btn-blacklist-close")?.focus();
  });
  await loadBlacklistManager();
  if (preset && preset.autoTest && !blacklistTest.running) {
    if (Array.isArray(preset.hosts) && preset.hosts.length > 0) {
      await startBlacklistVerification({ hosts: preset.hosts });
    } else {
      const opts = { in_pool_only: true };
      if (preset.rawCountry) opts.country = preset.rawCountry;
      else if (preset.country) opts.country = preset.country;
      await startBlacklistVerification(opts);
    }
  }
}
if ($("btn-blacklist")) $("btn-blacklist").addEventListener("click", () => openBlacklistDialog());
if ($("btn-blacklist-nodes")) $("btn-blacklist-nodes").addEventListener("click", () => openBlacklistDialog());
$("btn-blacklist-retry").addEventListener("click", loadBlacklistManager);
if ($("blacklist-filter-text")) {
  $("blacklist-filter-text").addEventListener("input", (e) => {
    blacklistFilterText = e.target.value || "";
    renderBlacklistManager();
  });
}
if ($("blacklist-filter-country")) {
  $("blacklist-filter-country").addEventListener("change", (e) => {
    blacklistFilterCountry = e.target.value || "";
    renderBlacklistManager();
  });
}
if ($("blacklist-filter-scope")) {
  $("blacklist-filter-scope").addEventListener("change", (e) => {
    blacklistFilterScope = e.target.value || "all";
    renderBlacklistManager();
  });
}
if ($("btn-blacklist-clear-filters")) {
  $("btn-blacklist-clear-filters").addEventListener("click", () => {
    blacklistFilterText = "";
    blacklistFilterCountry = "";
    blacklistFilterScope = "all";
    if ($("blacklist-filter-text")) $("blacklist-filter-text").value = "";
    if ($("blacklist-filter-country")) $("blacklist-filter-country").value = "";
    if ($("blacklist-filter-scope")) $("blacklist-filter-scope").value = "all";
    renderBlacklistManager();
  });
}

$("btn-blacklist-close").addEventListener("click", () => $("blacklist-dialog").close());
if ($("btn-blacklist-done")) $("btn-blacklist-done").addEventListener("click", () => $("blacklist-dialog").close());
if ($("blacklist-select-all")) {
  $("blacklist-select-all").addEventListener("change", (e) => {
    const { filtered } = getFilteredBlacklistData();
    if (e.target.checked) filtered.forEach(([h]) => selectedBlacklistHosts.add(h));
    else filtered.forEach(([h]) => selectedBlacklistHosts.delete(h));
    renderBlacklistManager();
  });
}
if ($("btn-blacklist-restore-selected")) {
  $("btn-blacklist-restore-selected").addEventListener("click", async () => {
    const hosts = Array.from(selectedBlacklistHosts);
    if (hosts.length === 0) return;
    const btn = $("btn-blacklist-restore-selected");
    btn.disabled = true;
    let restoredCount = 0;
    let failedCount = 0;
    let lastErrBody = null;
    try {
      for (const host of hosts) {
        try {
          const r = await apiFetch("./api/actions/restore-blacklist-node", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ host }),
          });
          if (r.ok) {
            restoredCount++;
            selectedBlacklistHosts.delete(host);
          } else {
            failedCount++;
            lastErrBody = await r.json().catch(() => null);
          }
        } catch (_) {
          failedCount++;
        }
      }
      await Promise.all([
        loadNodes(),
        apiFetch("./api/state").then((r) => r.ok ? r.json() : null).then((snap) => { if (snap) renderState(snap); }),
      ]);
      await loadBlacklistManager();
      if (restoredCount > 0 && failedCount === 0) {
        showToast(window.ConduitI18n.t("blacklist.restoredBatchToast", { count: restoredCount }), "ok");
      } else if (restoredCount > 0 && failedCount > 0) {
        showToast(window.ConduitI18n.t("blacklist.restoredPartialToast", { done: restoredCount, failed: failedCount }), "err");
      } else if (failedCount > 0) {
        showToast(lastErrBody ? apiErrorText(lastErrBody, "blacklist.restoreFailed") : window.ConduitI18n.t("blacklist.restoreFailed"), "err");
      }
    } finally {
      btn.disabled = blacklistTest.running || selectedBlacklistHosts.size === 0;
    }
  });
}
$("blacklist-dialog").addEventListener("close", () => {
  clearTimeout(blacklistPollTimer);
  blacklistPollTimer = null;
});

$("btn-blacklist-test").addEventListener("click", async () => {
  if (hasBlacklistFilter()) {
    const { filtered } = getFilteredBlacklistData();
    await startBlacklistVerification({ hosts: filtered.map(([host]) => host) });
  } else {
    await startBlacklistVerification();
  }
});

$("btn-blacklist-restore").addEventListener("click", async () => {
  const btn = $("btn-blacklist-restore");
  btn.disabled = true;
  try {
    const response = await apiFetch("./api/actions/restore-available-blacklist", { method: "POST" });
    const body = await response.json().catch(() => ({}));
    if (!response.ok) {
      showToast(apiErrorText(body, "blacklist.restoreFailed"), "err");
      return;
    }
    const count = Array.isArray(body.restored) ? body.restored.length : (Number(body.restored) || 0);
    showToast(window.ConduitI18n.t("blacklist.restoredToast", { count }), "ok");
    await Promise.all([
      loadBlacklistManager(),
      loadNodes(),
      apiFetch("./api/state").then((r) => r.ok ? r.json() : null).then((snap) => { if (snap) renderState(snap); }),
    ]);
  } catch (_) {
    showToast(window.ConduitI18n.t("errors.network"), "err");
  } finally {
    const resultByHost = new Map((blacklistTest.results || []).map((r) => [r.host, r]));
    const passed = Object.keys(blacklistEntries).filter((host) => resultByHost.get(host)?.status === "passed").length;
    btn.disabled = blacklistTest.running || passed === 0;
  }
});

/* ---- VPNGate source settings ---- */
let sourceStatus = null;
let sourcePollTimer = null;
let sourceDirty = false;

function formatSourceTime(value) {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : new Intl.DateTimeFormat(window.ConduitI18n.locale(), {
    year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
  }).format(date);
}

function renderSourceStatus(status) {
  if (!status) return;
  sourceStatus = status;
  $("sources-official").value = status.official_url || "—";
  $("sources-current").textContent = status.current_source || window.ConduitI18n.t("sources.none");
  $("sources-last-attempt").textContent = formatSourceTime(status.last_attempt_at);
  $("sources-last-success").textContent = formatSourceTime(status.last_success_at);
  const attempts = status.attempts || [];
  $("sources-attempts").replaceChildren();
  for (const attempt of attempts) {
    const line = document.createElement("div");
    line.className = attempt.ok ? "source-attempt ok" : "source-attempt failed";
    line.textContent = window.ConduitI18n.t("sources.attempt", {
      url: attempt.url,
      result: attempt.ok ? window.ConduitI18n.t("sources.ok") : (attempt.error || window.ConduitI18n.t("sources.failed")),
    });
    $("sources-attempts").appendChild(line);
  }
  const message = $("sources-save-msg");
  if (status.refreshing && !message.classList.contains("err")) {
    message.textContent = window.ConduitI18n.t("sources.refreshing");
    message.classList.remove("err");
    message.dataset.refreshing = "true";
  } else if (message.dataset.refreshing === "true") {
    message.textContent = "";
    delete message.dataset.refreshing;
  }
}

function scheduleSourceStatusPoll() {
  clearTimeout(sourcePollTimer);
  if ($("sources-dialog").open) sourcePollTimer = setTimeout(() => loadSourceStatus(false), 900);
}

function loadSourceStatus(syncMirrors = false) {
  const retryBtn = $("btn-sources-retry");
  if (retryBtn) retryBtn.hidden = true;
  return apiFetch("./api/vpngate-sources")
    .then((response) => (response.ok ? response.json() : null))
    .then((status) => {
      if (!status) {
        setFormMessage($("sources-save-msg"), window.ConduitI18n.t("sources.loadFailed"), true);
        if (retryBtn) retryBtn.hidden = false;
        return null;
      }
      if ($("sources-save-msg").classList.contains("err")) {
        setFormMessage($("sources-save-msg"), "", false);
      }
      renderSourceStatus(status);
      if (syncMirrors && !sourceDirty) $("sources-text").value = (status.mirrors || []).join("\n");
      clearTimeout(sourcePollTimer);
      if ($("sources-dialog").open) scheduleSourceStatusPoll();
      return status;
    })
    .catch(() => {
      setFormMessage($("sources-save-msg"), window.ConduitI18n.t("sources.loadFailed"), true);
      if (retryBtn) retryBtn.hidden = false;
      return null;
    });
}
if ($("btn-sources-retry")) $("btn-sources-retry").addEventListener("click", () => loadSourceStatus(!sourceDirty));

function showSourceInputMessage(message, error = false) {
  const node = $("sources-input-msg");
  node.textContent = message || "";
  node.classList.toggle("err", error);
}

function normalizePastedURLs(text) {
  const sources = [];
  const seen = new Set();
  const starts = [];
  const startRe = /\bhttps?:\/\//gi;
  let match;
  while ((match = startRe.exec(text)) !== null) starts.push(match.index);
  let coveredUntil = 0;
  for (const start of starts) {
    if (start < coveredUntil) continue;
    const segment = cutPastedURLSegment(text.slice(start));
    coveredUntil = start + segment.length;
    let token = segment;
    token = trimPastedURLToken(token);
    try {
      const url = new URL(token);
      if (!["http:", "https:"].includes(url.protocol) || (url.password && !url.username)) continue;
      const rawHost = url.hostname.toLowerCase().replace(/\.$/, "");
      const host = rawHost.includes(":") && !rawHost.startsWith("[") ? `[${rawHost}]` : rawHost;
      const keepPort = url.port && !((url.protocol === "http:" && url.port === "80") || (url.protocol === "https:" && url.port === "443"));
      const origin = url.protocol + "//" + host + (keepPort ? ":" + url.port : "");
      const userinfo = url.username
        ? url.username + (url.password ? ":" + url.password : "") + "@"
        : "";
      const source = url.protocol + "//" + userinfo + host + (keepPort ? ":" + url.port : "");
      if (!seen.has(origin)) { seen.add(origin); sources.push(source); }
    } catch (_) {}
  }
  return sources;
}

function cutPastedURLSegment(segment) {
  const schemeEnd = segment.search(/:\/\//);
  for (let i = 0; i < segment.length; i++) {
    const ch = segment[i];
    if (/[\s<>"'()（）},;|，；、｜]/u.test(ch)) return segment.slice(0, i);
    if ((ch === "[" || ch === "{" || ch === "【") && (schemeEnd < 0 || i > schemeEnd + 3)) return segment.slice(0, i);
  }
  return segment;
}

function trimPastedURLToken(token) {
  while (token) {
    const last = token[token.length - 1];
    if (/[.,;:!?\}>'"`’‘”“〉》】》，。；：！？…]/u.test(last)) {
      token = token.slice(0, -1);
      continue;
    }
    if (last === ")" && [...token].filter((c) => c === ")").length > [...token].filter((c) => c === "(").length) {
      token = token.slice(0, -1);
      continue;
    }
    if (last === "]" && [...token].filter((c) => c === "]").length > [...token].filter((c) => c === "[").length) {
      token = token.slice(0, -1);
      continue;
    }
    if (last === "）" && [...token].filter((c) => c === "）").length > [...token].filter((c) => c === "（").length) {
      token = token.slice(0, -1);
      continue;
    }
    if (last === "】" && [...token].filter((c) => c === "】").length > [...token].filter((c) => c === "【").length) {
      token = token.slice(0, -1);
      continue;
    }
    break;
  }
  return token;
}

$("sources-text").addEventListener("paste", (event) => {
  event.preventDefault();
  const text = event.clipboardData?.getData("text") || "";
  const input = $("sources-text");
  const before = input.value.slice(0, input.selectionStart);
  const after = input.value.slice(input.selectionEnd);
  if (normalizePastedURLs(text).length === 0) {
    showSourceInputMessage(window.ConduitI18n.t("sources.noURL"), true);
    return;
  }
  const sources = normalizePastedURLs(before + text + after);
  if (sources.length === 0) {
    showSourceInputMessage(window.ConduitI18n.t("sources.noURL"), true);
    return;
  }
  input.value = sources.join("\n");
  sourceDirty = true;
  showSourceInputMessage("");
});

$("sources-text").addEventListener("input", () => {
  sourceDirty = true;
  showSourceInputMessage("");
});

const closeSourcesDialog = wireDialogClose($("sources-dialog"), () => sourceDirty, () => { sourceDirty = false; });

$("btn-sources").addEventListener("click", () => {
  $("sources-dialog").showModal();
  requestAnimationFrame(() => $("sources-text")?.focus());
  const message = $("sources-save-msg");
  message.textContent = "";
  message.classList.remove("err");
  delete message.dataset.refreshing;
  sourceDirty = false;
  loadSourceStatus(true);
});
$("btn-sources-close").addEventListener("click", closeSourcesDialog);
$("btn-sources-cancel").addEventListener("click", closeSourcesDialog);
$("sources-dialog").addEventListener("close", () => {
  clearTimeout(sourcePollTimer);
  sourcePollTimer = null;
  showSourceInputMessage("");
  const message = $("sources-save-msg");
  message.textContent = "";
  message.classList.remove("err");
  delete message.dataset.refreshing;
  sourceDirty = false;
});

$("btn-sources-save").addEventListener("click", async () => {
  const button = $("btn-sources-save");
  button.disabled = true;
  const message = $("sources-save-msg");
  message.textContent = window.ConduitI18n.t("action.applying");
  message.classList.remove("err");
  delete message.dataset.refreshing;
  try {
    const response = await apiFetch("./api/vpngate-sources", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text: $("sources-text").value }),
    });
    const result = await response.json().catch(() => ({}));
    if (!response.ok) {
      setFormMessage(message, apiErrorText(result, "sources.saveFailed"), true);
      return;
    }
    $("sources-text").value = (result.mirrors || []).join("\n");
    sourceDirty = false;
    const issues = result.issues || [];
    showSourceInputMessage(issues.length ? window.ConduitI18n.t("sources.filtered", { count: issues.length }) : "", Boolean(issues.length));
    message.textContent = window.ConduitI18n.t("sources.saved");
    message.classList.remove("err");
    await loadSourceStatus(false);
    scheduleSourceStatusPoll();
  } catch (_) {
    message.textContent = window.ConduitI18n.t("errors.network");
    message.classList.add("err");
  } finally {
    button.disabled = false;
  }
});

/* ---- node table ---- */
let nodes = [];
let sortKey = "latency";
let sortDir = 1;
let filterText = "";
let filterCountry = "";
let filterSource = "";
let filterAttr = "";
let filterBlacklist = "";

function countryRegionName(countryShort, fallback) {
  return window.ConduitI18n.regionName(countryShort, fallback || "");
}

function purityOf(n) {
  return n && n.purity ? n.purity : null;
}

function displayCountryCode(n) {
  const p = purityOf(n);
  return String((p && p.country) || n.country_short || "").toUpperCase();
}

function sourceKey(n) {
  const p = purityOf(n);
  return String((p && p.source) || "").toLowerCase();
}

function attrList(n) {
  const p = purityOf(n);
  return Array.isArray(p && p.attrs) ? p.attrs : [];
}

function sourceLabel(source) {
  const key = {
    isp: "nodes.sourceIsp",
    hosting: "nodes.sourceHosting",
    business: "nodes.sourceBusiness",
    education: "nodes.sourceEducation",
  }[source];
  return key ? window.ConduitI18n.t(key) : (source || "—");
}

function attrLabel(attr) {
  const key = {
    vpn: "nodes.attrVpn",
    proxy: "nodes.attrProxy",
    tor: "nodes.attrTor",
    relay: "nodes.attrRelay",
    hosting: "nodes.attrHosting",
    mobile: "nodes.attrMobile",
    anycast: "nodes.attrAnycast",
    anonymous: "nodes.attrAnonymous",
    satellite: "nodes.attrSatellite",
  }[attr];
  return key ? window.ConduitI18n.t(key) : attr;
}

function fillSelect(id, options, selected, allLabel) {
  const el = $(id);
  if (!el) return selected;
  const sig = allLabel + "|" + options.map((opt) => `${opt.value}:${opt.label}`).join("|");
  if (document.activeElement === el) {
    return el.value;
  }
  if (el.dataset.sig === sig) {
    const desired = selected && options.some((opt) => opt.value === selected) ? selected : "";
    if (el.value !== desired) el.value = desired;
    return el.value;
  }
  const previous = selected;
  el.replaceChildren();
  const all = document.createElement("option");
  all.value = "";
  all.textContent = allLabel;
  el.appendChild(all);
  options.forEach((opt) => {
    const option = document.createElement("option");
    option.value = opt.value;
    option.textContent = opt.label;
    el.appendChild(option);
  });
  el.value = options.some((opt) => opt.value === previous) ? previous : "";
  el.dataset.sig = sig;
  return el.value;
}

function populateNodeFilters() {
  const countries = {};
  const sources = {};
  const attrs = {};
  nodes.forEach((n) => {
    const cc = displayCountryCode(n);
    if (cc) countries[cc] = countryRegionName(cc, n.country_long);
    const src = sourceKey(n);
    if (src) sources[src] = sourceLabel(src);
    attrList(n).forEach((a) => { attrs[a] = attrLabel(a); });
  });
  filterCountry = fillSelect(
    "filter-country",
    Object.keys(countries).sort().map((code) => ({ value: code, label: code + " · " + countries[code] })),
    filterCountry,
    window.ConduitI18n.t("nodes.allCountries")
  );
  filterSource = fillSelect(
    "filter-source",
    Object.keys(sources).sort().map((value) => ({ value: value, label: sources[value] })),
    filterSource,
    window.ConduitI18n.t("nodes.allSources")
  );
  filterAttr = fillSelect(
    "filter-attr",
    Object.keys(attrs).sort().map((value) => ({ value: value, label: attrs[value] })),
    filterAttr,
    window.ConduitI18n.t("nodes.allAttrs")
  );
}

function sortValue(n) {
  const p = purityOf(n);
  if (sortKey === "latency") return n.tested && n.latency_ms > 0 ? n.latency_ms : Infinity;
  if (sortKey === "country") return displayCountryCode(n);
  if (sortKey === "source") return sourceKey(n);
  if (sortKey === "attrs") return attrList(n).join(",");
  if (sortKey === "postal") return (p && (p.postal || p.city)) || "";
  if (sortKey === "host") return n.host_name || "";
  if (sortKey === "ip") return n.ip || "";
  if (sortKey === "proto") return n.remote_proto || "";
  return n[sortKey] ?? "";
}

function loadNodes() {
  if (sessionExpired) return Promise.resolve();
  return apiFetch("./api/nodes")
    .then((r) => (r.ok ? r.json() : null))
    .then((list) => {
      if (!Array.isArray(list)) return;
      nodes = list;
      populateNodeFilters();
      renderTable();
      populateRouteSelects();
      if ($("blacklist-dialog")?.open) {
        renderBlacklistManager();
      }
    })
    .catch(() => {});
}

/* ---- shared country chip & sorted node selectors ---- */
function countryCountsFromNodes() {
  const counts = {};
  for (const n of nodes) {
    const cc = displayCountryCode(n);
    if (cc) counts[cc] = (counts[cc] || 0) + 1;
  }
  return counts;
}

function renderSharedCountryChips(container, selectedSet, onToggle, filterQuery = "") {
  if (!container) return;
  const counts = countryCountsFromNodes();
  const q = String(filterQuery || "").trim().toLowerCase();
  const codeSet = new Set(Object.keys(counts));
  if (selectedSet && typeof selectedSet[Symbol.iterator] === "function") {
    for (const cc of selectedSet) {
      const clean = String(cc || "").trim().toUpperCase();
      if (clean) codeSet.add(clean);
    }
  }
  const codes = Array.from(codeSet)
    .filter((cc) => {
      if (!q) return true;
      return cc.toLowerCase().includes(q) || countryRegionName(cc).toLowerCase().includes(q);
    })
    .sort((a, b) => {
      const sa = selectedSet.has(a) ? 1 : 0;
      const sb = selectedSet.has(b) ? 1 : 0;
      if (sa !== sb) return sb - sa;
      return ((counts[b] || 0) - (counts[a] || 0)) || a.localeCompare(b);
    });
  container.replaceChildren();
  if (codes.length === 0) {
    const empty = document.createElement("span");
    empty.className = "empty-note";
    empty.textContent = window.ConduitI18n.t("nodes.noCountryMatch");
    container.appendChild(empty);
    return;
  }
  for (const cc of codes) {
    const isSel = selectedSet.has(cc);
    const name = countryRegionName(cc);
    const chip = document.createElement("button");
    chip.type = "button";
    chip.className = "cc-chip" + (isSel ? " selected" : "");
    chip.dataset.code = cc;
    chip.setAttribute("aria-pressed", String(isSel));
    chip.title = `${cc} · ${name}`;
    chip.textContent = `${cc} ${name} (${counts[cc] || 0})`;
    chip.addEventListener("click", () => onToggle(cc, chip));
    container.appendChild(chip);
  }
}

function buildSortedNodeOptions(selectEl, selectedValue, filterQuery = "") {
  if (!selectEl) return;
  const q = String(filterQuery || "").trim().toLowerCase();
  const rows = nodes
    .map((n) => ({ n, lat: n.tested && n.latency_ms > 0 ? n.latency_ms : Infinity }))
    .filter(({ n }) => {
      if (!q) return true;
      const hay = [n.host_name, n.ip, n.country_short, countryRegionName(n.country_short, n.country_long), sourceLabel(sourceKey(n))].join(" ").toLowerCase();
      return hay.includes(q);
    })
    .sort((a, b) => a.lat - b.lat);
  const sig = q + "::" + rows.map(({ n, lat }) => `${n.host_name}:${lat}:${n.ping}:${sourceKey(n)}`).join("|") + "::" + (selectedValue || "");
  if (selectEl.dataset.sig === sig || document.activeElement === selectEl) return;

  const preserve = selectedValue;
  selectEl.replaceChildren();
  const empty = document.createElement("option");
  empty.value = "";
  empty.textContent = window.ConduitI18n.t("route.selectNode");
  selectEl.appendChild(empty);
  for (const { n, lat } of rows) {
    const latTxt = lat === Infinity ? "—" : `${lat}ms`;
    const region = countryRegionName(n.country_short, n.country_long);
    const src = sourceKey(n);
    const srcTxt = src ? ` · ${sourceLabel(src)}` : "";
    const option = document.createElement("option");
    option.value = n.host_name || "";
    option.dataset.ip = n.ip || "";
    option.textContent = `${n.host_name || ""} · ${region}${srcTxt} · ${latTxt} · ping ${n.ping ?? "—"}`;
    selectEl.appendChild(option);
  }
  if (preserve) {
    if (!Array.from(selectEl.options).some((o) => o.value === preserve)) {
      const custom = document.createElement("option");
      custom.value = preserve;
      custom.textContent = preserve;
      selectEl.appendChild(custom);
    }
    selectEl.value = preserve;
  }
  selectEl.dataset.sig = sig;
}

let lastRouteCountriesSig = "";

function populateRouteSelects(forceChips = false) {
  const counts = countryCountsFromNodes();
  const qCountry = $("route-country-filter") ? $("route-country-filter").value : "";
  const countriesSig = qCountry + "::" + Object.keys(counts).sort().map((c) => `${c}:${counts[c]}`).join("|");
  const cc = $("route-country-list");
  if (cc && (forceChips || countriesSig !== lastRouteCountriesSig)) {
    lastRouteCountriesSig = countriesSig;
    renderSharedCountryChips(cc, routeDraftCountries, (code, chip) => {
      routeDraftDirty = true;
      if (routeDraftCountries.has(code)) routeDraftCountries.delete(code);
      else routeDraftCountries.add(code);
      const sel = routeDraftCountries.has(code);
      chip.classList.toggle("selected", sel);
      chip.setAttribute("aria-pressed", String(sel));
      syncRouteApplyButtonStyle();
    }, qCountry);
  }
  const nn = $("route-node");
  const qNode = $("route-node-filter") ? $("route-node-filter").value : "";
  if (nn && document.activeElement !== nn) {
    buildSortedNodeOptions(nn, routeDraftDirty ? routeDraftNode : (routeCfg.mode === "fixed" ? routeCfg.node : ""), qNode);
  }
}

let lastNodeTableSig = "";

function syncClearNodeFiltersButton() {
  const btn = $("btn-clear-node-filters");
  if (!btn) return;
  const hasFilter = Boolean(filterText || filterCountry || filterSource || filterAttr || filterBlacklist);
  btn.hidden = !hasFilter;
}

function formatCompactScore(val) {
  const num = Number(val);
  if (!Number.isFinite(num) || num <= 0) return "—";
  if (num >= 1_000_000) return `${(num / 1_000_000).toFixed(1)}M`;
  if (num >= 10_000) return `${Math.round(num / 1_000)}K`;
  return num.toLocaleString();
}

function renderTable(force = false) {
  syncClearNodeFiltersButton();
  const q = filterText.toLowerCase();
  let rows = nodes.filter((n) => {
    const p = purityOf(n);
    const cc = displayCountryCode(n);
    if (filterCountry && cc !== filterCountry) return false;
    if (filterSource && sourceKey(n) !== filterSource) return false;
    if (filterAttr && attrList(n).indexOf(filterAttr) < 0) return false;
    if (filterBlacklist === "active" && n.blacklist) return false;
    if (filterBlacklist === "blacklisted" && !n.blacklist) return false;
    if (!q) return true;
    const hay = [
      n.host_name, n.ip, n.country_short, n.country_long, n.remote_proto, cc,
      sourceKey(n), sourceLabel(sourceKey(n)), attrList(n).join(" "),
      p && p.postal, p && p.city, p && p.org,
    ].join(" ").toLowerCase();
    return hay.includes(q);
  });

  rows.sort((a, b) => {
    const va = sortValue(a);
    const vb = sortValue(b);
    if (typeof va === "number" && typeof vb === "number") return (va - vb) * sortDir;
    return String(va).localeCompare(String(vb)) * sortDir;
  });

  $("node-count").textContent = rows.length;

  const lockGrp = groupByID(lockTargetGroupID);
  const currentHost = lockGrp && lockGrp.current_node ? lockGrp.current_node.host_name : "";
  const lockedHost = lockGrp && lockGrp.mode === "fixed" ? (lockGrp.node || "") : "";

  const tbody = document.querySelector("#node-table tbody");
  const sig = `${sortKey}:${sortDir}:${q}:${filterCountry}:${filterSource}:${filterAttr}:${filterBlacklist}:${currentHost}:${lockedHost}:` +
    rows.map((n) => {
      const p = purityOf(n);
      const puritySig = p ? `${p.status || ""}:${p.country || ""}:${p.hosting ? 1 : 0}:${p.postal || ""}:${p.city || ""}:${p.region || ""}` : "";
      const blSig = n.blacklist ? `1:${n.blacklist.source || ""}:${n.blacklist.reason || ""}` : "0";
      return `${n.host_name}:${n.tested ? 1 : 0}:${n.latency_ms}:${n.ip || ""}:${n.remote_proto || ""}:${n.country_short || ""}:${n.score}:${n.ping}:${sourceKey(n)}:${attrList(n).join(",")}:${puritySig}:${blSig}`;
    }).join("|");
  if (!force && sig === lastNodeTableSig) return;

  // Preserve keyboard focus inside #node-table if a lock button is currently focused.
  const focusedHost = document.activeElement && tbody.contains(document.activeElement)
    ? document.activeElement.dataset.host
    : null;
  lastNodeTableSig = sig;

  tbody.replaceChildren();
  if (rows.length === 0) {
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 8;
    td.className = "empty-note";
    const wrap = document.createElement("div");
    wrap.className = "empty-state-row";
    const msg = document.createElement("span");
    const hasFilter = Boolean(filterText || filterCountry || filterSource || filterAttr || filterBlacklist);
    msg.textContent = window.ConduitI18n.t(hasFilter && nodes.length > 0 ? "nodes.filterEmpty" : "nodes.empty");
    wrap.appendChild(msg);
    if (hasFilter) {
      const clearBtn = document.createElement("button");
      clearBtn.type = "button";
      clearBtn.className = "btn btn-ghost btn-xs";
      clearBtn.textContent = window.ConduitI18n.t("nodes.clearFilters");
      clearBtn.addEventListener("click", clearNodeFilters);
      wrap.appendChild(clearBtn);
    } else {
      const refBtn = document.createElement("button");
      refBtn.type = "button";
      refBtn.className = "btn btn-xs";
      refBtn.textContent = window.ConduitI18n.t("action.refresh");
      refBtn.addEventListener("click", () => $("btn-refresh").click());
      wrap.appendChild(refBtn);
    }
    td.appendChild(wrap);
    tr.appendChild(td);
    tbody.appendChild(tr);
    updateNodeSelectionUI([]);
    return;
  }

  const visibleHosts = [];
  for (const n of rows) {
    if (n.host_name) visibleHosts.push(n.host_name);
    const lat = n.tested && n.latency_ms > 0 ? n.latency_ms + "ms" : "—";
    const latCls = n.tested && n.latency_ms > 0
      ? (n.latency_ms < 200 ? "lat-ok" : n.latency_ms < 500 ? "lat-mid" : "lat-dead")
      : "lat-dead";
    const p = purityOf(n);
    const countryCode = displayCountryCode(n) || "??";
    const country = countryRegionName(countryCode, n.country_long);
    const vgCode = String(n.country_short || "").toUpperCase();
    const countryTitle = vgCode && vgCode !== countryCode ? country + " · VPNGate " + vgCode : country;
    const isCurrent = Boolean(currentHost && n.host_name === currentHost);
    const isLocked = Boolean(lockedHost && n.host_name === lockedHost);
    const blEntry = n.blacklist || null;
    const tr = document.createElement("tr");
    tr.dataset.host = n.host_name || "";
    if (isLocked) tr.classList.add("is-locked-node");
    else if (isCurrent) tr.classList.add("is-current-node");
    else if (blEntry) tr.classList.add("is-blacklisted-node");

    const cell = (className, value, title, labelKey) => {
      const td = document.createElement("td");
      td.className = className;
      td.textContent = value;
      if (title) td.title = title;
      if (labelKey) td.dataset.label = window.ConduitI18n.t(labelKey);
      return td;
    };
    const selTd = document.createElement("td");
    selTd.className = "sel-col";
    const rowCb = document.createElement("input");
    rowCb.type = "checkbox";
    rowCb.className = "node-row-cb";
    rowCb.dataset.host = n.host_name || "";
    rowCb.checked = selectedNodeHosts.has(n.host_name || "");
    rowCb.setAttribute("aria-label", window.ConduitI18n.t("nodes.selectRow", { host: n.host_name || "" }));
    selTd.appendChild(rowCb);
    tr.appendChild(selTd);
    const pingTxt = n.ping != null && n.ping !== "" && Number(n.ping) > 0 ? `${n.ping}ms` : "—";
    const latCell = cell("num cell-latency " + latCls, "", `${window.ConduitI18n.t("nodes.latency")}: ${lat} · ${window.ConduitI18n.t("nodes.ping")}: ${pingTxt}`, "nodes.latency");
    const latStack = document.createElement("div");
    latStack.className = "cell-stack";
    const latMain = document.createElement("span");
    latMain.textContent = lat;
    const latSub = document.createElement("span");
    latSub.className = "cell-sub-meta mono";
    latSub.textContent = `Ping ${pingTxt}`;
    latStack.append(latMain, latSub);
    latCell.appendChild(latStack);
    tr.appendChild(latCell);

    const postal = (p && (p.postal || p.city)) || "";
    const locTitle = [countryTitle, p && p.city, p && p.region, p && p.postal].filter(Boolean).join(" · ");
    const countryCell = cell("country-cell", "", locTitle || countryTitle, "nodes.country");
    const countryStack = document.createElement("div");
    countryStack.className = "cell-stack";
    const countryVal = document.createElement("span");
    countryVal.className = "country-val";
    const code = document.createElement("span");
    code.className = "country-code";
    code.textContent = countryCode;
    const countryName = document.createElement("span");
    countryName.className = "country-name";
    countryName.textContent = country;
    countryVal.append(code, countryName);
    countryStack.appendChild(countryVal);
    if (postal) {
      const postEl = document.createElement("span");
      postEl.className = "cell-sub-meta mono";
      postEl.textContent = postal;
      countryStack.appendChild(postEl);
    }
    countryCell.appendChild(countryStack);
    tr.appendChild(countryCell);

    const hostIpCell = cell("host-cell cell-primary", "", `${n.host_name || ""} · ${n.ip || ""}`, "nodes.hostIp");
    const hostStack = document.createElement("div");
    hostStack.className = "cell-stack";
    const hostLine = document.createElement("span");
    hostLine.className = "country-val";
    const hostNameSpan = document.createElement("strong");
    hostNameSpan.textContent = n.host_name || "—";
    hostLine.appendChild(hostNameSpan);
    if (isCurrent) {
      const badge = document.createElement("span");
      badge.className = "node-state-badge is-ok";
      badge.textContent = window.ConduitI18n.t("nodes.currentBadge");
      hostLine.appendChild(badge);
    }
    if (isLocked) {
      const badge = document.createElement("span");
      badge.className = "node-state-badge is-lock";
      badge.textContent = window.ConduitI18n.t("nodes.lockedBadge");
      hostLine.appendChild(badge);
    }
    if (blEntry) {
      const badge = document.createElement("span");
      badge.className = "node-state-badge is-bl";
      badge.textContent = window.ConduitI18n.t("nodes.blacklistedBadge");
      badge.title = window.ConduitI18n.t("nodes.blacklistedTip", {
        source: blacklistSourceLabel(blEntry),
        reason: blEntry.reason || "—",
      });
      hostLine.appendChild(badge);
    }
    const ipSub = document.createElement("span");
    ipSub.className = "cell-sub-meta mono";
    ipSub.textContent = n.ip || "—";
    hostStack.append(hostLine, ipSub);
    hostIpCell.appendChild(hostStack);
    tr.appendChild(hostIpCell);

    const src = sourceKey(n);
    const labels = attrList(n);
    const sourceRiskCell = cell("source-risk-cell", "", src, "nodes.sourceRisk");
    const riskWrap = document.createElement("div");
    riskWrap.className = "attr-tags";
    const srcBadge = document.createElement("span");
    if (!p || p.status === "pending") {
      srcBadge.className = "purity-pending";
      srcBadge.textContent = window.ConduitI18n.t("nodes.purityPending");
    } else if (p.status === "error") {
      srcBadge.className = "purity-error";
      srcBadge.textContent = window.ConduitI18n.t("nodes.purityError");
    } else {
      srcBadge.className = "source-cell" + ((p.hosting || src === "hosting") ? " source-hosting" : (src === "isp" ? " source-isp" : ""));
      srcBadge.textContent = sourceLabel(src);
    }
    riskWrap.appendChild(srcBadge);
    labels.forEach((a) => {
      if (a === "vpn" && labels.length > 1) return;
      const tag = document.createElement("span");
      tag.className = "attr-tag attr-" + a;
      tag.textContent = attrLabel(a);
      riskWrap.appendChild(tag);
    });
    sourceRiskCell.appendChild(riskWrap);
    tr.appendChild(sourceRiskCell);

    const protoDisplay = n.remote_port ? `${(n.remote_proto || "udp").toUpperCase()} :${n.remote_port}` : (n.remote_proto || "udp").toUpperCase();
    tr.appendChild(cell("proto-cell mono", protoDisplay, protoDisplay, "nodes.protocol"));
    tr.appendChild(cell("num", formatCompactScore(n.score), n.score != null ? String(n.score) : "", "nodes.score"));
    const action = cell("act-col", "");
    const actWrap = document.createElement("div");
    actWrap.className = "node-row-actions";
    const lock = document.createElement("button");
    lock.type = "button";
    lock.className = isLocked ? "btn btn-ghost active btn-lock" : "btn btn-ghost btn-lock";
    lock.dataset.host = n.host_name || "";
    lock.dataset.locked = isLocked ? "true" : "false";
    lock.title = isLocked ? window.ConduitI18n.t("nodes.unlockLabel", { host: n.host_name || "" }) : window.ConduitI18n.t("nodes.lockTitle");
    lock.setAttribute("aria-label", window.ConduitI18n.t(isLocked ? "nodes.unlockLabel" : "action.lockLabel", { host: n.host_name || "" }));
    lock.textContent = window.ConduitI18n.t(isLocked ? "nodes.unlock" : "nodes.lock");
    const blBtn = document.createElement("button");
    blBtn.type = "button";
    blBtn.dataset.host = n.host_name || "";
    if (blEntry) {
      blBtn.className = "btn btn-ghost btn-xs btn-node-restore";
      blBtn.title = window.ConduitI18n.t("nodes.blacklistedTip", {
        source: blacklistSourceLabel(blEntry),
        reason: blEntry.reason || "—",
      });
      blBtn.textContent = window.ConduitI18n.t("action.restoreNode");
    } else {
      blBtn.className = "btn btn-ghost btn-xs btn-danger-ghost btn-node-blacklist";
      blBtn.title = window.ConduitI18n.t("action.blacklistNodeTitle");
      blBtn.textContent = window.ConduitI18n.t("action.blacklistNode");
    }
    actWrap.append(lock, blBtn);
    action.appendChild(actWrap);
    tr.appendChild(action);
    tbody.appendChild(tr);
  }

  tbody.querySelectorAll(".node-row-cb").forEach((cb) => {
    cb.addEventListener("change", () => {
      const host = cb.dataset.host || "";
      if (cb.checked) selectedNodeHosts.add(host);
      else selectedNodeHosts.delete(host);
      updateNodeSelectionUI(visibleHosts);
    });
  });
  updateNodeSelectionUI(visibleHosts);
  tbody.querySelectorAll(".btn-lock").forEach((btn) => {
    btn.addEventListener("click", () => {
      if (btn.dataset.locked === "true") {
        unlockRouteGroup(lockTargetGroupID, btn.dataset.host);
      } else {
        lockNodeToRouteGroup(btn.dataset.host, lockTargetGroupID);
      }
    });
  });
  tbody.querySelectorAll(".btn-node-blacklist").forEach((btn) => {
    btn.addEventListener("click", () => blacklistNodeHost(btn.dataset.host, btn));
  });
  tbody.querySelectorAll(".btn-node-restore").forEach((btn) => {
    btn.addEventListener("click", () => restoreSingleBlacklistNode(btn.dataset.host, btn));
  });
  if (focusedHost) {
    const targetBtn = tbody.querySelector(`.btn-lock[data-host="${CSS.escape(focusedHost)}"]`);
    if (targetBtn) targetBtn.focus();
  }
}

function clearNodeFilters() {
  filterText = "";
  filterCountry = "";
  filterSource = "";
  filterAttr = "";
  filterBlacklist = "";
  $("node-filter").value = "";
  $("filter-country").value = "";
  $("filter-source").value = "";
  $("filter-attr").value = "";
  if ($("filter-blacklist")) $("filter-blacklist").value = "";
  renderTable(true);
}

$("btn-clear-node-filters").addEventListener("click", clearNodeFilters);

document.querySelectorAll("#node-table thead th[data-sort]").forEach((th) => {
  th.addEventListener("click", () => {
    const key = th.dataset.sort;
    if (!key) return;
    if (sortKey === key) sortDir = -sortDir;
    else { sortKey = key; sortDir = 1; }
    syncSortHeaderUI();
    renderTable(true);
  });
});

function syncSortHeaderUI() {
  document.querySelectorAll("#node-table thead th[data-sort]").forEach((t) => {
    const active = t.dataset.sort === sortKey;
    t.setAttribute("aria-sort", active ? (sortDir > 0 ? "ascending" : "descending") : "none");
    const hint = t.querySelector(".sort-hint");
    if (hint) hint.textContent = active ? (sortDir > 0 ? "↑" : "↓") : "";
  });
  const mob = $("node-sort-mobile");
  if (mob) {
    const val = `${sortKey}:${sortDir}`;
    if (Array.from(mob.options).some((o) => o.value === val)) mob.value = val;
  }
}

$("node-sort-mobile").addEventListener("change", (e) => {
  const [k, d] = String(e.target.value || "latency:1").split(":");
  sortKey = k || "latency";
  sortDir = Number(d) === -1 ? -1 : 1;
  syncSortHeaderUI();
  renderTable(true);
});

$("node-filter").addEventListener("input", (e) => {
  filterText = e.target.value;
  renderTable();
});
["filter-country", "filter-source", "filter-attr", "filter-blacklist"].forEach((id) => {
  const el = $(id);
  if (!el) return;
  el.addEventListener("change", (e) => {
    if (id === "filter-country") filterCountry = e.target.value;
    if (id === "filter-source") filterSource = e.target.value;
    if (id === "filter-attr") filterAttr = e.target.value;
    if (id === "filter-blacklist") filterBlacklist = e.target.value;
    renderTable();
  });
});


/* ---- quick route mode (per-group draft-safe, synced with activeGroupID) ---- */
let routeCfg = { mode: "auto", country: "", node: "" };
let routeDraftDirty = false;
let routeDraftMode = "auto";
let routeDraftCountries = new Set();
let routeDraftNode = "";
const routeDraftsByGroup = new Map();

function saveCurrentRouteDraft() {
  if (!routeDraftDirty) {
    routeDraftsByGroup.delete(activeGroupID);
    return;
  }
  routeDraftsByGroup.set(activeGroupID, {
    mode: routeDraftMode,
    countries: new Set(routeDraftCountries),
    node: routeDraftNode,
  });
}

function restoreRouteDraftForGroup(groupID) {
  const saved = routeDraftsByGroup.get(groupID);
  if (saved) {
    const grp = groupByID(groupID);
    if (grp) routeCfg = { mode: grp.mode || "auto", country: grp.country || "", node: grp.node || "" };
    routeDraftDirty = true;
    routeDraftMode = saved.mode;
    routeDraftCountries = new Set(saved.countries);
    routeDraftNode = saved.node;
    renderRoute();
  } else {
    routeDraftDirty = false;
    syncQuickRouteFromGroup(true);
  }
}

function setFormMessage(el, text, isErr) {
  if (!el) return;
  el.textContent = text || "";
  el.classList.toggle("err", Boolean(isErr));
  if (isErr && text) el.setAttribute("role", "alert");
  else el.removeAttribute("role");
}

function recomputeRouteDraftDirty() {
  const savedMode = routeCfg.mode || "auto";
  if (routeDraftMode !== savedMode) {
    routeDraftDirty = true;
    return;
  }
  if (routeDraftMode === "country") {
    const savedSet = new Set((routeCfg.country || "").split(",").map((x) => x.trim().toUpperCase()).filter(Boolean));
    routeDraftDirty = savedSet.size !== routeDraftCountries.size ||
      Array.from(routeDraftCountries).some((c) => !savedSet.has(c));
    return;
  }
  if (routeDraftMode === "fixed") {
    routeDraftDirty = (routeDraftNode || "") !== (routeCfg.node || "");
    return;
  }
  routeDraftDirty = false;
}

function syncRouteApplyButtonStyle() {
  recomputeRouteDraftDirty();
  const btn = $("btn-route-apply");
  if (btn) {
    btn.hidden = !routeDraftDirty && !routeApplying;
    if (!routeApplying) btn.disabled = !routeDraftDirty;
  }
  const resetBtn = $("btn-route-reset");
  if (resetBtn) resetBtn.hidden = !routeDraftDirty;
}

function applyChipSelection() {
  document.querySelectorAll("#route-country-list .cc-chip").forEach((chip) => {
    const sel = routeDraftCountries.has(chip.dataset.code);
    chip.classList.toggle("selected", sel);
    chip.setAttribute("aria-pressed", String(sel));
  });
}

function syncQuickRouteFromGroup(force) {
  const grp = groupByID(activeGroupID);
  if (grp) {
    routeCfg = { mode: grp.mode || "auto", country: grp.country || "", node: grp.node || "" };
  }
  if (force || !routeDraftDirty) {
    routeDraftMode = routeCfg.mode || "auto";
    routeDraftCountries = new Set((routeCfg.country || "").split(",").map((x) => x.trim().toUpperCase()).filter(Boolean));
    routeDraftNode = routeCfg.node || "";
    renderRoute();
  } else {
    updateRouteStatusLabel();
  }
}

function updateRouteStatusLabel() {
  const detail = routeCfg.mode === "country"
    ? " · " + (routeCfg.country ? routeCfg.country.split(",").map((c) => countryRegionName(c)).join(" / ") : window.ConduitI18n.t("route.none"))
    : routeCfg.mode === "fixed" ? " · " + routeCfg.node : "";
  const label = routeCfg.mode === "auto" ? window.ConduitI18n.t("route.autoDetail") : window.ConduitI18n.t(`route.${routeCfg.mode}`);
  $("route-status").textContent = label + detail;
}

function renderRoute() {
  document.querySelectorAll("#route-seg .seg-btn").forEach((b) => {
    const active = b.dataset.mode === routeDraftMode;
    b.classList.toggle("active", active);
    b.setAttribute("aria-checked", String(active));
    b.setAttribute("tabindex", active ? "0" : "-1");
  });
  const countryWrap = $("route-country-wrap");
  const nodeWrap = $("route-node-wrap");
  if (countryWrap) countryWrap.hidden = routeDraftMode !== "country";
  if (nodeWrap) nodeWrap.hidden = routeDraftMode !== "fixed";
  applyChipSelection();
  if (document.activeElement !== $("route-node")) {
    $("route-node").value = routeDraftNode || "";
  }
  syncRouteApplyButtonStyle();
  updateRouteStatusLabel();
}

function loadRoute() {
  if (sessionExpired) return;
  apiFetch("./api/route")
    .then((r) => (r.ok ? r.json() : null))
    .then((cfg) => {
      if (!cfg) return;
      if (activeGroupID === "default") {
        routeCfg = cfg;
        if (!routeDraftDirty) {
          routeDraftMode = cfg.mode || "auto";
          routeDraftCountries = new Set((cfg.country || "").split(",").map((x) => x.trim().toUpperCase()).filter(Boolean));
          routeDraftNode = cfg.node || "";
          renderRoute();
        } else {
          updateRouteStatusLabel();
        }
      }
    })
    .catch(() => {});
}

const routeMutationSeqByGroup = new Map();

function routePolicySig(mode, country, node) {
  return `${String(mode || "auto").toLowerCase()}|${String(country || "").toUpperCase()}|${String(node || "")}`;
}

function currentGroupPolicySig(groupID) {
  const grp = groupByID(groupID);
  if (grp) return routePolicySig(grp.mode, grp.country, grp.node);
  return routePolicySig(routeCfg.mode, routeCfg.country, routeCfg.node);
}

function bumpRouteMutationSeq(groupID) {
  const next = (routeMutationSeqByGroup.get(groupID) || 0) + 1;
  routeMutationSeqByGroup.set(groupID, next);
  return next;
}

function createValidatedRouteUndo(targetID, expectedSeq, appliedSig, prevPolicy) {
  return async () => {
    if ((routeMutationSeqByGroup.get(targetID) || 0) !== expectedSeq || currentGroupPolicySig(targetID) !== appliedSig) {
      showToast(window.ConduitI18n.t("action.undoExpired"), "warn");
      return;
    }
    const reverted = await applyRouteToGroup(targetID, prevPolicy.mode, prevPolicy.country, prevPolicy.node, false);
    if (reverted) showToast(window.ConduitI18n.t("action.undone"), "ok");
  };
}

async function lockNodeToRouteGroup(host, groupID) {
  const targetID = groupID || "default";
  const grp = groupByID(targetID);
  const prev = grp ? { mode: grp.mode || "auto", country: grp.country || "", node: grp.node || "" } : { ...routeCfg };
  const groupName = grp ? (grp.name || grp.id) : window.ConduitI18n.t("groups.defaultName");
  const ok = await applyRouteToGroup(targetID, "fixed", "", host);
  if (ok) {
    const seq = routeMutationSeqByGroup.get(targetID) || 0;
    const appliedSig = routePolicySig("fixed", "", host);
    showToast(
      window.ConduitI18n.t("nodes.lockedToGroup", { host, group: groupName }),
      "ok",
      window.ConduitI18n.t("action.undo"),
      createValidatedRouteUndo(targetID, seq, appliedSig, prev)
    );
  }
}

async function unlockRouteGroup(groupID, prevHost) {
  const targetID = groupID || "default";
  const prev = { mode: "fixed", country: "", node: prevHost };
  const ok = await applyRouteToGroup(targetID, "auto", "", "");
  if (ok) {
    const seq = routeMutationSeqByGroup.get(targetID) || 0;
    const appliedSig = routePolicySig("auto", "", "");
    showToast(
      window.ConduitI18n.t("action.applied"),
      "ok",
      window.ConduitI18n.t("action.undo"),
      createValidatedRouteUndo(targetID, seq, appliedSig, prev)
    );
  }
}

let routeApplying = false;
let routeMsgTimer = null;

async function applyRouteToGroup(groupID, mode, country, node, withUndo = false) {
  const targetID = groupID || "default";
  const isDefault = targetID === "default";
  const grpBefore = groupByID(targetID);
  const prevPolicy = grpBefore
    ? { mode: grpBefore.mode || "auto", country: grpBefore.country || "", node: grpBefore.node || "" }
    : { ...routeCfg };
  const msg = $("route-msg");
  const applyBtn = $("btn-route-apply");
  clearTimeout(routeMsgTimer);
  routeApplying = true;
  if (applyBtn) applyBtn.disabled = true;
  setFormMessage(msg, window.ConduitI18n.t("action.applying"), false);
  const url = isDefault ? "./api/route" : `./api/route-groups/${encodeURIComponent(targetID)}`;
  // Only submit routing policy fields; backend PatchRouteGroup preserves
  // concurrent edits to name/enabled from other sessions.
  const body = { mode, country, node };
  try {
    const res = await apiFetch(url, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok || data.error) {
      const errTxt = apiErrorText(data, "errors.route_group_invalid");
      setFormMessage(msg, errTxt, true);
      showToast(errTxt, "err");
      return false;
    }
    const seq = bumpRouteMutationSeq(targetID);
    routeDraftsByGroup.delete(targetID);
    if (targetID === activeGroupID) {
      routeDraftDirty = false;
    }
    setFormMessage(msg, window.ConduitI18n.t("action.applied"), false);
    await loadRouteGroups();
    if (isDefault) loadRoute();
    // Re-check activeGroupID AFTER async reload so switching groups mid-flight
    // never overwrites the newly viewed group's unsaved draft.
    if (targetID === activeGroupID) {
      routeDraftDirty = false;
      syncQuickRouteFromGroup(true);
    }
    renderTable(true);
    if (withUndo) {
      const appliedSig = routePolicySig(mode, country, node);
      showToast(
        window.ConduitI18n.t("action.applied"),
        "ok",
        window.ConduitI18n.t("action.undo"),
        createValidatedRouteUndo(targetID, seq, appliedSig, prevPolicy)
      );
    }
    return true;
  } catch (_) {
    const errTxt = window.ConduitI18n.t("errors.network");
    setFormMessage(msg, errTxt, true);
    showToast(errTxt, "err");
    return false;
  } finally {
    routeApplying = false;
    syncRouteApplyButtonStyle();
    clearTimeout(routeMsgTimer);
    routeMsgTimer = setTimeout(() => { setFormMessage(msg, "", false); }, 2800);
  }
}

function setRoute(mode, country, node) {
  const nextCountry = country !== undefined ? country : (mode === "country" ? Array.from(routeDraftCountries).join(",") : "");
  const nextNode = node !== undefined ? node : (mode === "fixed" ? (routeDraftNode || $("route-node").value) : "");
  if (mode === "country" && !nextCountry) {
    setFormMessage($("route-msg"), window.ConduitI18n.t("form.countryRequired"), true);
    return;
  }
  if (mode === "fixed" && !nextNode) {
    setFormMessage($("route-msg"), window.ConduitI18n.t("form.nodeRequired"), true);
    $("route-node").focus();
    return;
  }
  applyRouteToGroup(activeGroupID, mode, nextCountry, nextNode, true);
}

document.querySelectorAll("#route-seg .seg-btn").forEach((btn) => {
  btn.addEventListener("click", () => {
    routeDraftDirty = true;
    routeDraftMode = btn.dataset.mode;
    renderRoute();
  });
  btn.addEventListener("keydown", (e) => {
    const btns = Array.from(document.querySelectorAll("#route-seg .seg-btn"));
    const idx = btns.indexOf(btn);
    let next = null;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") next = btns[(idx + 1) % btns.length];
    else if (e.key === "ArrowLeft" || e.key === "ArrowUp") next = btns[(idx - 1 + btns.length) % btns.length];
    else if (e.key === "Home") next = btns[0];
    else if (e.key === "End") next = btns[btns.length - 1];
    if (next) {
      e.preventDefault();
      routeDraftDirty = true;
      routeDraftMode = next.dataset.mode;
      renderRoute();
      next.focus();
    }
  });
});

$("btn-route-reset").addEventListener("click", () => {
  routeDraftDirty = false;
  routeDraftsByGroup.delete(activeGroupID);
  syncQuickRouteFromGroup(true);
});

$("route-country-filter").addEventListener("input", () => populateRouteSelects(true));
$("route-node-filter").addEventListener("input", () => {
  const nn = $("route-node");
  nn.dataset.sig = "";
  buildSortedNodeOptions(nn, routeDraftDirty ? routeDraftNode : (routeCfg.mode === "fixed" ? routeCfg.node : ""), $("route-node-filter").value);
});

$("route-node").addEventListener("change", (e) => {
  routeDraftDirty = true;
  routeDraftNode = e.target.value;
  syncRouteApplyButtonStyle();
});

$("btn-route-apply").addEventListener("click", () => {
  setRoute(routeDraftMode);
});

/* ---- route groups & multi-protocol proxy ports ---- */
let routeGroups = [];
let inbounds = [];
let editingGroupId = null;
let editingInboundId = null;
let userTouchedAccessScope = false;
let shareInboundId = null;
let onGroupCreatedCallback = null;
let groupFormDirty = false;
let inboundFormDirty = false;

const SHARE_HOST_STORAGE_KEY = "conduit-share-host";

// isValidShareHostSyntax mirrors backend inbound.ValidateShareHost: strips an
// optional :port and accepts only valid IPv4/IPv6 literals or RFC 1123 hostnames.
function isValidShareHostSyntax(host) {
  let s = String(host || "").trim();
  if (!s || s.length > 255) return false;
  if (/[\x00-\x20\x7f/?#@\\]/.test(s)) return false;
  if (s.startsWith("[")) {
    const end = s.indexOf("]");
    if (end <= 1) return false;
    const rest = s.slice(end + 1);
    if (rest && !/^:\d{1,5}$/.test(rest)) return false;
    s = s.slice(1, end);
    return /^[0-9a-fA-F:]+$/.test(s) && s.includes(":");
  }
  const colonIdx = s.lastIndexOf(":");
  if (colonIdx > -1) {
    const firstColon = s.indexOf(":");
    if (firstColon === colonIdx) {
      const portPart = s.slice(colonIdx + 1);
      if (!/^\d{1,5}$/.test(portPart)) return false;
      s = s.slice(0, colonIdx);
    } else {
      return /^[0-9a-fA-F:]+$/.test(s);
    }
  }
  if (!s || s.length > 253) return false;
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(s)) {
    return s.split(".").every((octet) => Number(octet) >= 0 && Number(octet) <= 255);
  }
  const clean = s.endsWith(".") ? s.slice(0, -1) : s;
  if (!clean) return false;
  const labels = clean.split(".");
  return labels.every((label) => label.length >= 1 && label.length <= 63 && /^[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?$/.test(label));
}

function safeShareHostQuery(host) {
  const s = String(host || "").trim();
  return isValidShareHostSyntax(s) ? `?host=${encodeURIComponent(s)}` : "";
}

let sharePublicHost = (() => {
  try {
    const stored = (localStorage.getItem(SHARE_HOST_STORAGE_KEY) || "").trim();
    if (stored) {
      if (isValidShareHostSyntax(stored)) return stored;
      localStorage.removeItem(SHARE_HOST_STORAGE_KEY);
    }
    return window.location.hostname || "";
  } catch (_) {
    return window.location.hostname || "";
  }
})();

function saveSharePublicHost(host) {
  const clean = String(host || "").trim();
  if (clean && !isValidShareHostSyntax(clean)) return;
  if (sharePublicHost !== clean) {
    sharePublicHost = clean;
    // Invalidate cached share_uris across inbounds so Copy URI never serves a stale host.
    for (const item of inbounds) {
      delete item.share_uris;
      delete item._shareHost;
    }
    renderInbounds();
  }
  try {
    if (clean) localStorage.setItem(SHARE_HOST_STORAGE_KEY, clean);
    else localStorage.removeItem(SHARE_HOST_STORAGE_KEY);
  } catch (_) {}
}

// isLoopbackListen reports whether a listener bind address is loopback-only
// (127.x, ::1, localhost). Wildcard 0.0.0.0 / :: is NOT loopback.
function isLoopbackListen(host) {
  const clean = String(host || "").trim().replace(/^\[|\]$/g, "").toLowerCase();
  if (!clean) return true;
  return clean === "localhost" || clean === "::1" || clean.startsWith("127.");
}

// isInvalidShareHost reports whether a share host cannot be reached from
// external devices (empty, loopback, wildcard 0.0.0.0/::, or contains URI-unsafe chars).
function isInvalidShareHost(host) {
  let clean = String(host || "").trim();
  if (!clean) return true;
  if (/[\s/?#@\\]/.test(clean)) return true;
  // Strip optional :port for IPv6 [addr]:port or host:port.
  const v6Port = clean.match(/^\[([^\]]+)\](?::\d+)?$/);
  if (v6Port) {
    clean = v6Port[1];
  } else {
    const colonCount = (clean.match(/:/g) || []).length;
    if (colonCount === 1) {
      clean = clean.slice(0, clean.lastIndexOf(":"));
    }
  }
  clean = clean.replace(/^\[|\]$/g, "").toLowerCase();
  if (!clean || clean === "0.0.0.0" || clean === "::") return true;
  return isLoopbackListen(clean);
}

function generateUUIDv4() {
  if (window.crypto && typeof window.crypto.randomUUID === "function") {
    return window.crypto.randomUUID();
  }
  const bytes = new Uint8Array(16);
  window.crypto.getRandomValues(bytes);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

function generateStrongPassword(len = 24) {
  const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789";
  const bytes = new Uint8Array(len);
  window.crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => alphabet[b % alphabet.length]).join("");
}

function apiErrorText(res, fallbackKey) {
  if (res && res.code) {
    const key = `errors.${res.code}`;
    const localized = window.ConduitI18n.t(key);
    if (localized !== key) return localized;
  }
  if (res && res.error) return res.error;
  return window.ConduitI18n.t(fallbackKey || "errors.unknown");
}

function makeSwitchButton(checked, ariaLabel, onToggle) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "switch-btn";
  btn.setAttribute("role", "switch");
  btn.setAttribute("aria-checked", String(Boolean(checked)));
  btn.setAttribute("aria-label", ariaLabel);
  btn.addEventListener("click", async () => {
    const nextVal = btn.getAttribute("aria-checked") !== "true";
    btn.disabled = true;
    btn.setAttribute("aria-busy", "true");
    try {
      await onToggle(nextVal);
    } finally {
      btn.disabled = false;
      btn.removeAttribute("aria-busy");
    }
  });
  return btn;
}

function formatGroupPolicy(g) {
  if (!g) return "—";
  if (g.mode === "country") {
    const list = (g.country || "").split(",").map((c) => c.trim()).filter(Boolean);
    const names = list.map((c) => countryRegionName(c)).join(" / ");
    return `${window.ConduitI18n.t("route.country")} · ${names || window.ConduitI18n.t("route.none")}`;
  }
  if (g.mode === "fixed") {
    return `${window.ConduitI18n.t("route.fixed")} · ${g.node || "—"}`;
  }
  return window.ConduitI18n.t("route.auto");
}

function groupByID(id) {
  return routeGroups.find((g) => g.id === id) || null;
}

function boundPortCount(groupID) {
  return inbounds.filter((item) => item.route_group_id === groupID).length;
}

let inboundsHydrating = false;

function mergeInboundSummaries(summaries) {
  if (!Array.isArray(summaries)) return;
  const byID = new Map(inbounds.map((item) => [item.id, item]));
  let changed = inbounds.length !== summaries.length;
  let hasNew = false;
  const next = summaries.map((rawSum) => {
    // Normalize omitempty fields so cleared error/transport/tls overwrite stale cached values.
    const sum = Object.assign({}, rawSum, {
      transport: rawSum.transport || "",
      tls: Boolean(rawSum.tls),
      error: rawSum.error || "",
    });
    const existing = byID.get(sum.id);
    if (!existing) {
      changed = true;
      hasNew = true;
      return Object.assign({ _summaryOnly: true }, sum);
    }
    const prevTransport = existing.transport || "";
    const prevTLS = Boolean(existing.tls);
    const prevError = existing.error || "";
    const configChanged =
      existing.name !== sum.name ||
      existing.protocol !== sum.protocol ||
      existing.listen !== sum.listen ||
      existing.port !== sum.port ||
      prevTransport !== sum.transport ||
      prevTLS !== sum.tls;
    if (
      configChanged ||
      existing.status !== sum.status ||
      prevError !== sum.error ||
      existing.enabled !== sum.enabled ||
      existing.route_group_id !== sum.route_group_id
    ) {
      changed = true;
    }
    const merged = Object.assign({}, existing, sum);
    if (configChanged) {
      delete merged.share_uris;
      delete merged._shareHost;
    }
    return merged;
  });
  if (changed) {
    inbounds = next;
    renderInbounds();
    renderRouteGroups();
    if ($("inbound-dialog")?.open) updateInboundLiveHints();
  }
  if (hasNew && !inboundsHydrating) {
    inboundsHydrating = true;
    loadInbounds().finally(() => {
      inboundsHydrating = false;
    });
  }
}

function renderRouteGroups(forceRebuild = false) {
  const tbody = document.querySelector("#groups-table tbody");
  if (!tbody) return;
  const activeCount = routeGroups.filter((g) => g.enabled).length;
  $("groups-summary").textContent = window.ConduitI18n.t("groups.summary", {
    active: activeCount,
    total: routeGroups.length,
  });

  if (routeGroups.length === 0) {
    tbody.replaceChildren();
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 7;
    td.className = "empty-note";
    td.textContent = window.ConduitI18n.t("groups.empty");
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }

  // Patch rows in place when the group ID order matches to preserve keyboard focus.
  const existingRows = Array.from(tbody.querySelectorAll("tr[data-group-id]"));
  const canPatch = !forceRebuild && existingRows.length === routeGroups.length &&
    existingRows.every((tr, idx) => tr.dataset.groupId === routeGroups[idx].id);

  if (canPatch) {
    routeGroups.forEach((g, idx) => patchRouteGroupRow(existingRows[idx], g));
    return;
  }

  tbody.replaceChildren();
  for (const g of routeGroups) {
    const tr = document.createElement("tr");
    tr.dataset.groupId = g.id;
    buildRouteGroupRow(tr, g);
    tbody.appendChild(tr);
  }
}

function formatGroupState(g) {
  if (!g.enabled) {
    return { cls: "", text: window.ConduitI18n.t("groups.disabled") };
  }
  const knownStates = ["idle", "fetching", "connecting", "connected", "drifting"];
  const text = knownStates.includes(g.state)
    ? window.ConduitI18n.t(`status.${g.state}`)
    : String(g.state || "idle").toUpperCase();
  let cls = "";
  if (g.state === "connected") cls = "st-ok";
  else if (g.state === "connecting" || g.state === "fetching") cls = "st-warn";
  else if (g.state === "drifting") cls = "st-err";
  return { cls, text };
}

function patchRouteGroupRow(tr, g) {
  const isActive = g.id === activeGroupID;
  tr.classList.toggle("is-active-group", isActive);
  const displayName = g.name || g.id;
  const selectBtn = tr.querySelector(".rg-select-btn");
  if (selectBtn) {
    selectBtn.setAttribute("aria-current", isActive ? "true" : "false");
    selectBtn.setAttribute("aria-label", window.ConduitI18n.t("groups.selectGroupLabel", { name: displayName }));
  }
  const activeDot = tr.querySelector(".rg-active-dot");
  if (activeDot) activeDot.hidden = !isActive;
  const viewBadge = tr.querySelector(".rg-viewing-badge");
  if (viewBadge) {
    viewBadge.hidden = !(isActive && routeGroups.length > 1);
    viewBadge.textContent = window.ConduitI18n.t("groups.activeBadge");
  }
  const titleEl = tr.querySelector(".rg-title-text");
  if (titleEl) titleEl.textContent = displayName;
  if (selectBtn) selectBtn.title = `${displayName} (${g.id})`;

  const policyTd = tr.querySelector(".rg-policy-td");
  if (policyTd) {
    const policyText = formatGroupPolicy(g);
    const pBtn = policyTd.querySelector(".rg-policy-btn");
    if (pBtn) {
      pBtn.textContent = policyText;
      pBtn.title = `${policyText} · ${window.ConduitI18n.t("groups.quickEditTitle")}`;
    } else {
      policyTd.textContent = policyText;
      policyTd.title = policyText;
    }
  }

  const stWrap = tr.querySelector(".rg-state-wrap");
  const stText = tr.querySelector(".rg-state-text");
  if (stWrap && stText) {
    const st = formatGroupState(g);
    stWrap.className = "status-inline rg-state-wrap" + (st.cls ? " " + st.cls : "");
    stText.textContent = st.text;
    stWrap.title = g.detail || "";
  }

  const nodeTd = tr.querySelector(".rg-node-td");
  if (nodeTd) {
    const cn = g.current_node;
    if (cn) {
      const summary = `${cn.host_name} (${cn.country_short || "??"} · ${cn.ip || "—"})`;
      nodeTd.textContent = summary;
      nodeTd.title = summary;
    } else {
      nodeTd.textContent = "—";
      nodeTd.title = "";
    }
  }

  const portsCount = boundPortCount(g.id);
  const portsTd = tr.querySelector(".rg-ports-td");
  if (portsTd) renderBoundPortsCell(portsTd, g.id, portsCount);

  const sw = tr.querySelector(".switch-btn");
  if (sw) {
    sw.setAttribute("aria-checked", String(Boolean(g.enabled)));
    sw.setAttribute("aria-label", window.ConduitI18n.t("action.toggleLabel", { name: displayName }));
  }

  const editBtn = tr.querySelector(".rg-edit-btn");
  if (editBtn) {
    editBtn.setAttribute("aria-label", window.ConduitI18n.t("action.editLabel", { name: displayName }));
  }

  const delBtn = tr.querySelector(".rg-del-btn");
  if (delBtn) {
    delBtn.setAttribute("aria-label", window.ConduitI18n.t("action.deleteLabel", { name: displayName }));
    if (g.id === "default") {
      delBtn.hidden = true;
      delBtn.disabled = true;
      delBtn.title = window.ConduitI18n.t("groups.protectedHint");
    } else if (portsCount > 0) {
      delBtn.hidden = false;
      delBtn.disabled = true;
      delBtn.title = window.ConduitI18n.t("groups.inUseHint");
    } else {
      delBtn.hidden = false;
      delBtn.disabled = false;
      delBtn.title = "";
    }
  }
}

function buildRouteGroupRow(tr, g) {
  const isActive = g.id === activeGroupID;
  tr.classList.toggle("is-active-group", isActive);
  tr.addEventListener("click", (e) => {
    if (e.target.closest("button, a, input, select")) return;
    setActiveGroupID(g.id);
  });
  const displayName = g.name || g.id;
  const nameTd = document.createElement("td");
  nameTd.className = "cell-primary";
  const titleWrap = document.createElement("div");
  titleWrap.className = "item-title";
  const selectBtn = document.createElement("button");
  selectBtn.type = "button";
  selectBtn.className = "rg-select-btn";
  selectBtn.setAttribute("aria-current", isActive ? "true" : "false");
  selectBtn.setAttribute("aria-label", window.ConduitI18n.t("groups.selectGroupLabel", { name: displayName }));
  selectBtn.addEventListener("click", () => setActiveGroupID(g.id));
  const activeDot = document.createElement("span");
  activeDot.className = "rg-active-dot";
  activeDot.setAttribute("aria-hidden", "true");
  activeDot.hidden = !isActive;
  const titleSpan = document.createElement("span");
  titleSpan.className = "rg-title-text";
  titleSpan.textContent = displayName;
  selectBtn.append(activeDot, titleSpan);
  if (g.id === "default") {
    const badge = document.createElement("span");
    badge.className = "item-badge";
    badge.textContent = window.ConduitI18n.t("groups.defaultBadge");
    selectBtn.appendChild(badge);
  }
  const viewBadge = document.createElement("span");
  viewBadge.className = "rg-viewing-badge";
  viewBadge.textContent = window.ConduitI18n.t("groups.activeBadge");
  viewBadge.hidden = !(isActive && routeGroups.length > 1);
  selectBtn.appendChild(viewBadge);
  selectBtn.title = `${displayName} (${g.id})`;
  titleWrap.append(selectBtn);
  nameTd.appendChild(titleWrap);
  tr.appendChild(nameTd);

  const policyTd = document.createElement("td");
  policyTd.className = "rg-policy-td";
  policyTd.dataset.label = window.ConduitI18n.t("groups.policy");
  const policyText = formatGroupPolicy(g);
  const policyBtn = document.createElement("button");
  policyBtn.type = "button";
  policyBtn.className = "rg-policy-btn";
  policyBtn.textContent = policyText;
  policyBtn.title = `${policyText} · ${window.ConduitI18n.t("groups.quickEditTitle")}`;
  policyBtn.addEventListener("click", () => openQuickRouteDrawerFor(g.id));
  policyTd.appendChild(policyBtn);
  tr.appendChild(policyTd);

  const stateTd = document.createElement("td");
  stateTd.dataset.label = window.ConduitI18n.t("groups.state");
  const st = formatGroupState(g);
  const stWrap = document.createElement("span");
  stWrap.className = "status-inline rg-state-wrap" + (st.cls ? " " + st.cls : "");
  const stDot = document.createElement("span");
  stDot.className = "sdot";
  const stText = document.createElement("span");
  stText.className = "rg-state-text";
  stText.textContent = st.text;
  stWrap.append(stDot, stText);
  if (g.detail) stWrap.title = g.detail;
  stateTd.appendChild(stWrap);
  tr.appendChild(stateTd);

  const nodeTd = document.createElement("td");
  nodeTd.className = "host-cell rg-node-td";
  nodeTd.dataset.label = window.ConduitI18n.t("groups.node");
  const cn = g.current_node;
  if (cn) {
    const summary = `${cn.host_name} (${cn.country_short || "??"} · ${cn.ip || "—"})`;
    nodeTd.textContent = summary;
    nodeTd.title = summary;
  } else {
    nodeTd.textContent = "—";
  }
  tr.appendChild(nodeTd);

  const portsCount = boundPortCount(g.id);
  const portsTd = document.createElement("td");
  portsTd.className = "num rg-ports-td";
  portsTd.dataset.label = window.ConduitI18n.t("groups.ports");
  renderBoundPortsCell(portsTd, g.id, portsCount);
  tr.appendChild(portsTd);

  const switchTd = document.createElement("td");
  switchTd.dataset.label = window.ConduitI18n.t("groups.enabled");
  switchTd.appendChild(makeSwitchButton(g.enabled, window.ConduitI18n.t("action.toggleLabel", { name: displayName }), async (nextEnabled) => {
    const latest = groupByID(g.id) || g;
    try {
      const res = await apiFetch(`./api/route-groups/${encodeURIComponent(g.id)}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled: nextEnabled }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        showToast(apiErrorText(body, "errors.route_group_invalid"), "err");
        return;
      }
      await loadRouteGroups();
      const toastMsg = window.ConduitI18n.t(nextEnabled ? "groups.enabledToast" : "groups.disabledToast", { name: latest.name || latest.id });
      if (!nextEnabled) {
        showToast(toastMsg, "ok", window.ConduitI18n.t("action.undo"), async () => {
          const r = await apiFetch(`./api/route-groups/${encodeURIComponent(g.id)}`, {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ enabled: true }),
          });
          if (r.ok) {
            await loadRouteGroups();
            showToast(window.ConduitI18n.t("action.undone"), "ok");
          }
        });
      } else {
        showToast(toastMsg, "ok");
      }
    } catch (_) {
      showToast(window.ConduitI18n.t("errors.network"), "err");
    }
  }));
  tr.appendChild(switchTd);

  const actTd = document.createElement("td");
  actTd.className = "act-col-wide";
  const acts = document.createElement("div");
  acts.className = "row-actions";

  const editBtn = document.createElement("button");
  editBtn.type = "button";
  editBtn.className = "btn btn-ghost btn-xs rg-edit-btn";
  editBtn.textContent = window.ConduitI18n.t("action.edit");
  editBtn.setAttribute("aria-label", window.ConduitI18n.t("action.editLabel", { name: displayName }));
  editBtn.addEventListener("click", () => {
    const latest = groupByID(g.id) || g;
    openGroupDialog(latest);
  });
  acts.appendChild(editBtn);

  const delBtn = document.createElement("button");
  delBtn.type = "button";
  delBtn.className = "btn btn-ghost btn-xs btn-danger-ghost rg-del-btn";
  delBtn.textContent = window.ConduitI18n.t("action.delete");
  delBtn.setAttribute("aria-label", window.ConduitI18n.t("action.deleteLabel", { name: displayName }));
  delBtn.addEventListener("click", async () => {
    const latest = groupByID(g.id) || g;
    const confirmed = await openConfirmDialog({
      title: window.ConduitI18n.t("groups.confirmDelete", { name: latest.name || latest.id }),
      body: window.ConduitI18n.t("groups.deleteWarning", { name: latest.name || latest.id }),
      detail: `${latest.id} · ${formatGroupPolicy(latest)}`,
      confirmLabel: window.ConduitI18n.t("action.delete"),
      danger: true,
    });
    if (!confirmed) return;
    delBtn.disabled = true;
    try {
      const res = await apiFetch(`./api/route-groups/${encodeURIComponent(g.id)}`, { method: "DELETE" });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        showToast(apiErrorText(body, "errors.route_group_in_use"), "err");
        return;
      }
      await loadRouteGroups();
      showToast(window.ConduitI18n.t("groups.deletedToast", { name: latest.name || latest.id }), "ok");
    } catch (_) {
      showToast(window.ConduitI18n.t("errors.network"), "err");
    } finally {
      delBtn.disabled = false;
    }
  });
  if (g.id === "default") {
    delBtn.hidden = true;
    delBtn.disabled = true;
    delBtn.title = window.ConduitI18n.t("groups.protectedHint");
  } else if (portsCount > 0) {
    delBtn.disabled = true;
    delBtn.title = window.ConduitI18n.t("groups.inUseHint");
  }
  acts.appendChild(delBtn);
  actTd.appendChild(acts);
  tr.appendChild(actTd);
}

function protocolBadge(inb) {
  const wrap = document.createElement("span");
  wrap.className = "proto-badge";
  const tag = document.createElement("span");
  tag.className = `proto-tag proto-${inb.protocol}`;
  const labelMap = {
    mixed: "proto.shortMixed",
    vless: "proto.shortVLESS",
    vmess: "proto.shortVMess",
    hysteria2: "proto.shortHysteria2",
  };
  tag.textContent = window.ConduitI18n.t(labelMap[inb.protocol] || inb.protocol);
  wrap.appendChild(tag);

  const metaParts = [];
  if (inb.protocol === "vless" || inb.protocol === "vmess") {
    metaParts.push((inb.transport || "tcp").toUpperCase());
    if (inb.tls) metaParts.push("TLS");
  } else if (inb.protocol === "hysteria2") {
    metaParts.push("UDP");
    if (inb.obfs_password) metaParts.push("OBFS");
  }
  if (metaParts.length > 0) {
    const meta = document.createElement("span");
    meta.className = "proto-meta";
    meta.textContent = metaParts.join("·");
    wrap.appendChild(meta);
  }
  return wrap;
}

function inboundStatusInfo(item, grp) {
  if (item.status === "listening") {
    if (grp && !grp.enabled) {
      return { cls: "st-warn", text: window.ConduitI18n.t("inbounds.statusListening"), detailCls: "status-warn-detail", detail: window.ConduitI18n.t("inbounds.groupDisabled") };
    }
    if (grp && grp.state && grp.state !== "connected") {
      return { cls: "st-warn", text: window.ConduitI18n.t("inbounds.statusListening"), detailCls: "status-warn-detail", detail: window.ConduitI18n.t("inbounds.tunnelDisconnected") };
    }
    return { cls: "st-ok", text: window.ConduitI18n.t("inbounds.statusListening"), detailCls: "", detail: "" };
  }
  if (item.status === "error") {
    return { cls: "st-err", text: window.ConduitI18n.t("inbounds.statusError"), detailCls: "status-error-detail", detail: item.error || "" };
  }
  return { cls: "", text: window.ConduitI18n.t("inbounds.statusStopped"), detailCls: "", detail: "" };
}

function canQuickCopyInbound(item) {
  if (!item || item.status !== "listening") return false;
  // Local loopback listeners (e.g. default 127.0.0.1 HTTP+SOCKS5) can always
  // copy their local address directly; external listeners require a non-loopback share host.
  if (isLoopbackListen(item.listen)) return true;
  const host = sharePublicHost || window.location.hostname || "";
  return !isInvalidShareHost(host);
}

async function copyPrimaryShareURI(id, triggerBtn) {
  if (triggerBtn) triggerBtn.disabled = true;
  try {
    let item = inbounds.find((x) => x.id === id);
    if (!canQuickCopyInbound(item)) {
      openShareDialog(id);
      return;
    }
    const targetHost = isLoopbackListen(item.listen)
      ? (item.listen || "127.0.0.1")
      : (sharePublicHost || window.location.hostname || "");
    // Always fetch the latest detail before quick copy so credential rotations
    // made in another session are never served from stale client cache.
    const query = safeShareHostQuery(targetHost);
    const res = await apiFetch(`./api/inbounds/${encodeURIComponent(id)}${query}`);
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      showToast(apiErrorText(body, "share.loadFailed"), "err");
      return;
    }
    item = await res.json();
    item._shareHost = targetHost;
    const idx = inbounds.findIndex((x) => x.id === id);
    if (idx >= 0) inbounds[idx] = item;
    const entries = Object.entries(item.share_uris || {});
    if (entries.length === 0) {
      openShareDialog(id);
      return;
    }
    const [scheme, first] = entries[0];
    await copyText(first);
    if (item.protocol === "mixed") {
      showToast(window.ConduitI18n.t("inbounds.copyMixedToast", { scheme: scheme.toUpperCase() }), "ok");
    } else {
      showToast(window.ConduitI18n.t("share.copied"), "ok");
    }
  } catch (_) {
    showToast(window.ConduitI18n.t("share.copyFailed"), "err");
  } finally {
    if (triggerBtn) triggerBtn.disabled = false;
  }
}

function patchInboundRow(tr, item) {
  const displayName = item.name || item.id;
  const addr = `${item.listen || "127.0.0.1"}:${item.port}`;
  const grp = groupByID(item.route_group_id);
  tr.dataset.routeGroupId = item.route_group_id || "default";
  const defaultName = window.ConduitI18n.t("groups.defaultName");
  const grpName = grp ? (grp.name || grp.id) : (item.route_group_id === "default" ? defaultName : (item.route_group_id || defaultName));

  const nameEl = tr.querySelector(".inb-name");
  if (nameEl) {
    nameEl.textContent = displayName;
    nameEl.title = `${displayName} (${item.id})`;
  }

  const protoTd = tr.querySelector(".inb-proto-td");
  if (protoTd) {
    protoTd.replaceChildren(protocolBadge(item));
  }

  const listenTd = tr.querySelector(".inb-listen-td");
  if (listenTd) {
    listenTd.textContent = addr;
    listenTd.title = addr;
  }

  const groupTd = tr.querySelector(".inb-group-td");
  if (groupTd) {
    groupTd.textContent = grpName;
    groupTd.title = grp ? `${grpName} (${formatGroupPolicy(grp)})` : grpName;
  }

  const stStack = tr.querySelector(".inb-status-stack");
  if (stStack) {
    const info = inboundStatusInfo(item, grp);
    const stWrap = stStack.querySelector(".status-inline");
    const stText = stStack.querySelector(".inb-status-text");
    if (stWrap) {
      stWrap.className = "status-inline" + (info.cls ? " " + info.cls : "");
      stWrap.title = info.detail || "";
    }
    if (stText) stText.textContent = info.text;
    let detailEl = stStack.querySelector(".inb-status-detail");
    if (info.detail) {
      if (!detailEl) {
        detailEl = document.createElement("span");
        stStack.appendChild(detailEl);
      }
      detailEl.className = `inb-status-detail ${info.detailCls}`;
      detailEl.textContent = info.detail;
    } else if (detailEl) {
      detailEl.remove();
    }
  }

  const sw = tr.querySelector(".switch-btn");
  if (sw) {
    sw.setAttribute("aria-checked", String(Boolean(item.enabled)));
    sw.setAttribute("aria-label", window.ConduitI18n.t("action.toggleLabel", { name: displayName }));
  }
  const copyBtn = tr.querySelector(".inb-copy-btn");
  if (copyBtn) {
    const canCopy = canQuickCopyInbound(item);
    copyBtn.disabled = false;
    copyBtn.title = canCopy ? "" : window.ConduitI18n.t("inbounds.copyDisabledHint");
    copyBtn.setAttribute("aria-label", window.ConduitI18n.t("inbounds.copyPrimaryLabel", { name: displayName }));
  }
  const shareBtn = tr.querySelector(".inb-share-btn");
  if (shareBtn) shareBtn.setAttribute("aria-label", window.ConduitI18n.t("action.shareLabel", { name: displayName }));
  const editBtn = tr.querySelector(".inb-edit-btn");
  if (editBtn) editBtn.setAttribute("aria-label", window.ConduitI18n.t("action.editLabel", { name: displayName }));
  const delBtn = tr.querySelector(".inb-del-btn");
  if (delBtn) delBtn.setAttribute("aria-label", window.ConduitI18n.t("action.deleteLabel", { name: displayName }));
}

function buildInboundRow(tr, item) {
  const displayName = item.name || item.id;
  const addr = `${item.listen || "127.0.0.1"}:${item.port}`;
  tr.dataset.routeGroupId = item.route_group_id || "default";

  const nameTd = document.createElement("td");
  nameTd.className = "cell-primary";
  const titleWrap = document.createElement("div");
  titleWrap.className = "item-title";
  const nameEl = document.createElement("strong");
  nameEl.className = "inb-name";
  nameEl.textContent = displayName;
  nameEl.title = `${displayName} (${item.id})`;
  titleWrap.append(nameEl);
  nameTd.appendChild(titleWrap);
  tr.appendChild(nameTd);

  const protoTd = document.createElement("td");
  protoTd.className = "inb-proto-td";
  protoTd.dataset.label = window.ConduitI18n.t("inbounds.protocol");
  protoTd.appendChild(protocolBadge(item));
  tr.appendChild(protoTd);

  const listenTd = document.createElement("td");
  listenTd.className = "host-cell inb-listen-td";
  listenTd.dataset.label = window.ConduitI18n.t("inbounds.listen");
  listenTd.textContent = addr;
  listenTd.title = addr;
  tr.appendChild(listenTd);

  const groupTd = document.createElement("td");
  groupTd.className = "inb-group-td";
  groupTd.dataset.label = window.ConduitI18n.t("inbounds.group");
  const grp = groupByID(item.route_group_id);
  const defaultName = window.ConduitI18n.t("groups.defaultName");
  const grpName = grp ? (grp.name || grp.id) : (item.route_group_id === "default" ? defaultName : (item.route_group_id || defaultName));
  groupTd.textContent = grpName;
  groupTd.title = grp ? `${grpName} (${formatGroupPolicy(grp)})` : grpName;
  tr.appendChild(groupTd);

  const statusTd = document.createElement("td");
  statusTd.dataset.label = window.ConduitI18n.t("inbounds.status");
  const stStack = document.createElement("div");
  stStack.className = "status-cell-stack inb-status-stack";
  const info = inboundStatusInfo(item, grp);
  const stWrap = document.createElement("span");
  stWrap.className = "status-inline" + (info.cls ? " " + info.cls : "");
  if (info.detail) stWrap.title = info.detail;
  const dot = document.createElement("span");
  dot.className = "sdot";
  const stText = document.createElement("span");
  stText.className = "inb-status-text";
  stText.textContent = info.text;
  stWrap.append(dot, stText);
  stStack.appendChild(stWrap);
  if (info.detail) {
    const detailEl = document.createElement("span");
    detailEl.className = `inb-status-detail ${info.detailCls}`;
    detailEl.textContent = info.detail;
    stStack.appendChild(detailEl);
  }
  statusTd.appendChild(stStack);
  tr.appendChild(statusTd);

  const switchTd = document.createElement("td");
  switchTd.dataset.label = window.ConduitI18n.t("inbounds.enabled");
  switchTd.appendChild(makeSwitchButton(item.enabled, window.ConduitI18n.t("action.toggleLabel", { name: displayName }), async (nextEnabled) => {
    const latest = inbounds.find((x) => x.id === item.id) || item;
    try {
      const res = await apiFetch(`./api/inbounds/${encodeURIComponent(item.id)}/toggle`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled: nextEnabled }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        showToast(apiErrorText(body, "errors.inbound_invalid"), "err");
        return;
      }
      await loadInbounds();
      const toastMsg = window.ConduitI18n.t(nextEnabled ? "inbounds.enabledToast" : "inbounds.disabledToast", { name: latest.name || latest.id });
      if (!nextEnabled) {
        showToast(toastMsg, "ok", window.ConduitI18n.t("action.undo"), async () => {
          const r = await apiFetch(`./api/inbounds/${encodeURIComponent(item.id)}/toggle`, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ enabled: true }),
          });
          if (r.ok) {
            await loadInbounds();
            showToast(window.ConduitI18n.t("action.undone"), "ok");
          }
        });
      } else {
        showToast(toastMsg, "ok");
      }
    } catch (_) {
      showToast(window.ConduitI18n.t("errors.network"), "err");
    }
  }));
  tr.appendChild(switchTd);

  const actTd = document.createElement("td");
  actTd.className = "act-col-wide";
  const acts = document.createElement("div");
  acts.className = "row-actions";

  const copyBtn = document.createElement("button");
  copyBtn.type = "button";
  copyBtn.className = "btn btn-ghost btn-with-icon btn-xs inb-copy-btn";
  const copySvg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  copySvg.setAttribute("viewBox", "0 0 24 24");
  copySvg.setAttribute("fill", "none");
  copySvg.setAttribute("stroke", "currentColor");
  copySvg.setAttribute("stroke-width", "2");
  copySvg.setAttribute("stroke-linecap", "round");
  copySvg.setAttribute("stroke-linejoin", "round");
  copySvg.setAttribute("aria-hidden", "true");
  const rect = document.createElementNS("http://www.w3.org/2000/svg", "rect");
  rect.setAttribute("x", "9");
  rect.setAttribute("y", "9");
  rect.setAttribute("width", "13");
  rect.setAttribute("height", "13");
  rect.setAttribute("rx", "2");
  const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
  path.setAttribute("d", "M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1");
  copySvg.append(rect, path);
  const copyLbl = document.createElement("span");
  copyLbl.textContent = window.ConduitI18n.t("action.copyShort");
  copyBtn.append(copySvg, copyLbl);
  const canCopy = canQuickCopyInbound(item);
  copyBtn.title = canCopy ? window.ConduitI18n.t("inbounds.copyPrimary") : window.ConduitI18n.t("inbounds.copyDisabledHint");
  copyBtn.setAttribute("aria-label", window.ConduitI18n.t("inbounds.copyPrimaryLabel", { name: displayName }));
  copyBtn.addEventListener("click", () => copyPrimaryShareURI(item.id, copyBtn));
  acts.appendChild(copyBtn);

  const shareBtn = document.createElement("button");
  shareBtn.type = "button";
  shareBtn.className = "btn btn-ghost btn-xs inb-share-btn";
  shareBtn.textContent = window.ConduitI18n.t("action.share");
  shareBtn.setAttribute("aria-label", window.ConduitI18n.t("action.shareLabel", { name: displayName }));
  shareBtn.addEventListener("click", () => openShareDialog(item.id));
  acts.appendChild(shareBtn);

  const editBtn = document.createElement("button");
  editBtn.type = "button";
  editBtn.className = "btn btn-ghost btn-xs inb-edit-btn";
  editBtn.textContent = window.ConduitI18n.t("action.edit");
  editBtn.setAttribute("aria-label", window.ConduitI18n.t("action.editLabel", { name: displayName }));
  editBtn.addEventListener("click", () => editInboundByID(item.id, editBtn));
  acts.appendChild(editBtn);

  const delBtn = document.createElement("button");
  delBtn.type = "button";
  delBtn.className = "btn btn-ghost btn-xs btn-danger-ghost inb-del-btn";
  delBtn.textContent = window.ConduitI18n.t("action.delete");
  delBtn.setAttribute("aria-label", window.ConduitI18n.t("action.deleteLabel", { name: displayName }));
  delBtn.addEventListener("click", async () => {
    const latest = inbounds.find((x) => x.id === item.id) || item;
    const latestName = latest.name || latest.id;
    const latestAddr = `${latest.listen || "127.0.0.1"}:${latest.port}`;
    const latestGrp = groupByID(latest.route_group_id);
    const latestGrpName = latestGrp ? (latestGrp.name || latestGrp.id) : (latest.route_group_id || defaultName);
    const confirmed = await openConfirmDialog({
      title: window.ConduitI18n.t("inbounds.confirmDelete", { name: latestName, port: latest.port }),
      body: window.ConduitI18n.t("inbounds.deleteWarning", { name: latestName, addr: latestAddr }),
      detail: `${latest.protocol.toUpperCase()} · ${latestAddr} · ${latestGrpName}`,
      confirmLabel: window.ConduitI18n.t("action.delete"),
      danger: true,
    });
    if (!confirmed) return;
    delBtn.disabled = true;
    try {
      const res = await apiFetch(`./api/inbounds/${encodeURIComponent(item.id)}`, { method: "DELETE" });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) {
        showToast(apiErrorText(body, "errors.inbound_invalid"), "err");
        return;
      }
      await Promise.all([loadInbounds(), loadRouteGroups()]);
      showToast(window.ConduitI18n.t("inbounds.deletedToast", { name: latestName }), "ok");
    } catch (_) {
      showToast(window.ConduitI18n.t("errors.network"), "err");
    } finally {
      delBtn.disabled = false;
    }
  });
  acts.appendChild(delBtn);

  actTd.appendChild(acts);
  tr.appendChild(actTd);
}

function renderInbounds(forceRebuild = false) {
  const tbody = document.querySelector("#inbounds-table tbody");
  if (!tbody) return;
  const activeCount = inbounds.filter((item) => item.status === "listening").length;
  $("inbounds-summary").textContent = window.ConduitI18n.t("inbounds.summary", {
    active: activeCount,
    total: inbounds.length,
  });

  if (inbounds.length === 0) {
    tbody.replaceChildren();
    const tr = document.createElement("tr");
    const td = document.createElement("td");
    td.colSpan = 7;
    td.className = "empty-note";
    const wrap = document.createElement("div");
    wrap.className = "empty-state-row";
    const msg = document.createElement("span");
    msg.textContent = window.ConduitI18n.t("inbounds.empty");
    const addBtn = document.createElement("button");
    addBtn.type = "button";
    addBtn.className = "btn btn-xs";
    addBtn.textContent = window.ConduitI18n.t("inbounds.add");
    addBtn.addEventListener("click", () => openInboundDialog(null));
    wrap.append(msg, addBtn);
    td.appendChild(wrap);
    tr.appendChild(td);
    tbody.appendChild(tr);
    return;
  }

  // Patch existing inbound rows in place when IDs match so polling never steals focus.
  const existingRows = Array.from(tbody.querySelectorAll("tr[data-inbound-id]"));
  const canPatch = !forceRebuild && existingRows.length === inbounds.length &&
    existingRows.every((tr, idx) => tr.dataset.inboundId === inbounds[idx].id);
  if (canPatch) {
    inbounds.forEach((item, idx) => patchInboundRow(existingRows[idx], item));
    return;
  }

  tbody.replaceChildren();
  for (const item of inbounds) {
    const tr = document.createElement("tr");
    tr.dataset.inboundId = item.id;
    buildInboundRow(tr, item);
    tbody.appendChild(tr);
  }
}

async function loadRouteGroups() {
  if (sessionExpired) return;
  try {
    const res = await apiFetch("./api/route-groups");
    if (!res.ok) return;
    routeGroups = await res.json();
    routeGroupsSignature = routeGroupsStructuralSig(routeGroups);
    syncGroupSelectors();
    renderRouteGroups();
    renderInbounds();
    syncQuickRouteFromGroup(false);
    if (lastState) setPill(computeGatewayHealthState(lastState));
  } catch (_) {}
}

function highlightBoundPortsForGroup(groupID) {
  const rows = Array.from(document.querySelectorAll(`#inbounds-table tbody tr[data-route-group-id="${CSS.escape(groupID)}"]`));
  if (rows.length === 0) return;
  rows[0].scrollIntoView({ behavior: "smooth", block: "nearest" });
  rows.forEach((r) => {
    r.classList.remove("bound-flash");
    void r.offsetWidth;
    r.classList.add("bound-flash");
  });
}

function renderBoundPortsCell(portsTd, groupID, portsCount) {
  portsTd.replaceChildren();
  if (portsCount <= 0) {
    portsTd.textContent = "0";
    portsTd.title = "";
    return;
  }
  const boundNames = inbounds
    .filter((it) => (it.route_group_id || "default") === groupID)
    .map((it) => `${it.name || it.id} (:${it.port})`);
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "rg-bound-btn mono";
  btn.textContent = String(portsCount);
  btn.title = window.ConduitI18n.t("groups.boundPortsTitle", { ports: boundNames.join(", ") });
  btn.addEventListener("click", () => highlightBoundPortsForGroup(groupID));
  portsTd.appendChild(btn);
}

function setQuickRouteDrawerOpen(open) {
  const drawer = $("quick-route-drawer");
  const toggle = $("btn-quick-route-toggle");
  if (!drawer) return;
  drawer.hidden = !open;
  if (toggle) toggle.setAttribute("aria-expanded", String(open));
  if (open) {
    syncQuickRouteFromGroup(false);
    syncRouteApplyButtonStyle();
  }
}

function openQuickRouteDrawerFor(groupID) {
  if (groupID && groupID !== activeGroupID) setActiveGroupID(groupID);
  setQuickRouteDrawerOpen(true);
  $("quick-route-drawer")?.scrollIntoView({ behavior: "smooth", block: "nearest" });
}

const quickToggleBtn = $("btn-quick-route-toggle");
if (quickToggleBtn) {
  quickToggleBtn.addEventListener("click", () => {
    const drawer = $("quick-route-drawer");
    if (drawer) setQuickRouteDrawerOpen(drawer.hidden);
  });
}
const quickCloseBtn = $("btn-quick-route-close");
if (quickCloseBtn) quickCloseBtn.addEventListener("click", () => setQuickRouteDrawerOpen(false));

let inboundsFetchPromise = null;
async function loadInbounds() {
  if (sessionExpired) return;
  if (inboundsFetchPromise) return inboundsFetchPromise;
  inboundsFetchPromise = (async () => {
    try {
      const res = await apiFetch("./api/inbounds");
      if (!res.ok) return;
      inbounds = await res.json();
      renderInbounds();
      renderRouteGroups();
      if ($("inbound-dialog")?.open) updateInboundLiveHints();
      if (lastState) {
        setPill(computeGatewayHealthState(lastState));
        const activeCount = inbounds.filter((item) => item.status === "listening").length;
        $("c-proxy").textContent = `${activeCount} / ${inbounds.length}`;
        $("c-proxy-sub").textContent = window.ConduitI18n.t("card.proxyMultiSub", {
          active: activeCount,
          groups: routeGroups.length || 1,
        });
      }
    } catch (_) {}
  })().finally(() => { inboundsFetchPromise = null; });
  return inboundsFetchPromise;
}

/* ---- route group dialog ---- */
function syncGroupFormVisibility() {
  const mode = $("gf-mode").value;
  $("gf-country-wrap").hidden = mode !== "country";
  $("gf-node-wrap").hidden = mode !== "fixed";
}

function syncGroupCountryChipsFromInput() {
  const selected = new Set($("gf-country").value.split(",").map((x) => x.trim().toUpperCase()).filter(Boolean));
  document.querySelectorAll("#gf-country-chips .cc-chip").forEach((chip) => {
    const isSel = selected.has(chip.dataset.code);
    chip.classList.toggle("selected", isSel);
    chip.setAttribute("aria-pressed", String(isSel));
  });
}

function populateGroupFormOptions(selectedCountryCSV, selectedNode) {
  const selected = new Set(String(selectedCountryCSV || "").split(",").map((c) => c.trim().toUpperCase()).filter(Boolean));
  const countryFilter = $("gf-country-filter") ? $("gf-country-filter").value : "";
  const nodeFilter = $("gf-node-filter") ? $("gf-node-filter").value : "";
  renderSharedCountryChips($("gf-country-chips"), selected, (cc, chip) => {
    groupFormDirty = true;
    const current = new Set($("gf-country").value.split(",").map((x) => x.trim().toUpperCase()).filter(Boolean));
    if (current.has(cc)) current.delete(cc);
    else current.add(cc);
    $("gf-country").value = Array.from(current).join(",");
    const isSel = current.has(cc);
    chip.classList.toggle("selected", isSel);
    chip.setAttribute("aria-pressed", String(isSel));
  }, countryFilter);
  const gfNode = $("gf-node");
  if (gfNode) gfNode.dataset.sig = "";
  buildSortedNodeOptions(gfNode, selectedNode || "", nodeFilter);
}

function openGroupDialog(group = null, onCreated = null) {
  editingGroupId = group ? group.id : null;
  onGroupCreatedCallback = onCreated;
  groupFormDirty = false;
  $("group-dialog-title").textContent = window.ConduitI18n.t(group ? "groups.editTitle" : "groups.createTitle");
  $("gf-name").value = group ? (group.name || "") : "";
  $("gf-id").value = group ? group.id : "";
  $("gf-id").disabled = Boolean(group);
  $("gf-id").setCustomValidity("");
  $("gf-mode").value = group ? (group.mode || "auto") : "country";
  $("gf-enabled").checked = group ? Boolean(group.enabled) : true;
  $("gf-country").value = group ? (group.country || "") : "";
  if ($("gf-country-filter")) $("gf-country-filter").value = "";
  if ($("gf-node-filter")) $("gf-node-filter").value = "";
  $("gf-advanced").open = false;
  populateGroupFormOptions(group ? group.country : "", group ? group.node : "");
  syncGroupFormVisibility();
  setFormMessage($("group-form-msg"), "", false);
  $("group-dialog").showModal();
  requestAnimationFrame(() => $("gf-name")?.focus());
}

const closeGroupDialog = wireDialogClose($("group-dialog"), () => groupFormDirty, () => { groupFormDirty = false; });
$("btn-group-add").addEventListener("click", () => openGroupDialog(null));
$("btn-group-close").addEventListener("click", closeGroupDialog);
$("btn-group-cancel").addEventListener("click", closeGroupDialog);
$("gf-mode").addEventListener("change", () => { groupFormDirty = true; syncGroupFormVisibility(); });
$("gf-country").addEventListener("input", () => { groupFormDirty = true; syncGroupCountryChipsFromInput(); });
$("gf-country-filter").addEventListener("input", () => populateGroupFormOptions($("gf-country").value, $("gf-node").value));
$("gf-node-filter").addEventListener("input", () => {
  const sel = $("gf-node");
  sel.dataset.sig = "";
  buildSortedNodeOptions(sel, sel.value, $("gf-node-filter").value);
});
$("group-form").addEventListener("invalid", (e) => {
  const details = e.target && e.target.closest ? e.target.closest("details") : null;
  if (details && !details.open) details.open = true;
}, true);
$("gf-id").addEventListener("input", () => {
  groupFormDirty = true;
  const val = $("gf-id").value.trim();
  if (val && !/^[a-z0-9][a-z0-9-]*$/.test(val)) {
    $("gf-id").setCustomValidity(window.ConduitI18n.t("form.idPatternErr"));
  } else {
    $("gf-id").setCustomValidity("");
  }
});
$("group-form").addEventListener("input", () => { groupFormDirty = true; });
$("group-form").addEventListener("change", () => { groupFormDirty = true; });

$("group-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const msg = $("group-form-msg");
  const saveBtn = $("btn-group-save");
  const mode = $("gf-mode").value;
  const country = mode === "country" ? $("gf-country").value.trim() : "";
  const node = mode === "fixed" ? $("gf-node").value.trim() : "";
  ["gf-name", "gf-country", "gf-node"].forEach((id) => {
    const el = $(id);
    if (el) { el.removeAttribute("aria-invalid"); el.classList.remove("input-error"); }
  });
  if (!$("gf-name").value.trim()) {
    $("gf-name").setAttribute("aria-invalid", "true");
    $("gf-name").classList.add("input-error");
    $("gf-name").focus();
    return;
  }

  if (mode === "country" && !country) {
    setFormMessage(msg, window.ConduitI18n.t("form.countryRequired"), true);
    $("gf-country").setAttribute("aria-invalid", "true");
    $("gf-country").classList.add("input-error");
    $("gf-country").focus();
    return;
  }
  if (mode === "fixed" && !node) {
    setFormMessage(msg, window.ConduitI18n.t("form.nodeRequired"), true);
    $("gf-node").setAttribute("aria-invalid", "true");
    $("gf-node").classList.add("input-error");
    $("gf-node").focus();
    return;
  }

  setFormMessage(msg, window.ConduitI18n.t("action.saving"), false);
  saveBtn.disabled = true;

  const payload = {
    name: $("gf-name").value.trim(),
    mode,
    country,
    node,
    enabled: $("gf-enabled").checked,
  };
  if (!editingGroupId && $("gf-id").value.trim()) {
    payload.id = $("gf-id").value.trim();
  }

  const isEdit = Boolean(editingGroupId);
  const url = isEdit ? `./api/route-groups/${encodeURIComponent(editingGroupId)}` : "./api/route-groups";
  const method = isEdit ? "PUT" : "POST";
  try {
    const res = await apiFetch(url, {
      method,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      setFormMessage(msg, apiErrorText(body, "errors.route_group_invalid"), true);
      return;
    }
    groupFormDirty = false;
    routeDraftsByGroup.delete(editingGroupId || body.id);
    if (editingGroupId === activeGroupID) routeDraftDirty = false;
    $("group-dialog").close();
    await loadRouteGroups();
    if (editingGroupId === "default") loadRoute();
    if (editingGroupId === activeGroupID) syncQuickRouteFromGroup(true);
    showToast(window.ConduitI18n.t(isEdit ? "groups.updatedToast" : "groups.createdToast", { name: body.name || payload.name || body.id }), "ok");
    if (onGroupCreatedCallback && body && body.id) {
      const cb = onGroupCreatedCallback;
      onGroupCreatedCallback = null;
      cb(body.id);
    }
  } catch (_) {
    setFormMessage(msg, window.ConduitI18n.t("errors.network"), true);
  } finally {
    saveBtn.disabled = false;
  }
});

/* ---- inbound port dialog ---- */
const DEFAULT_PROTO_PORTS = { mixed: 7928, vless: 8443, vmess: 10086, hysteria2: 7929 };

function protoNetLayer(proto) {
  return proto === "hysteria2" ? "udp" : "tcp";
}

function nextAvailablePort(proto) {
  const base = DEFAULT_PROTO_PORTS[proto] || 8443;
  const wantNet = protoNetLayer(proto);
  const used = new Set();
  for (const item of inbounds) {
    if (protoNetLayer(item.protocol) === wantNet) used.add(Number(item.port));
  }
  if (wantNet === "tcp" && lastState && lastState.ui_port) {
    used.add(Number(lastState.ui_port));
  }
  let p = base;
  while (used.has(p) && p < 65535) p++;
  return p;
}

function updateInboundLiveHints() {
  const proto = $("if-protocol").value;
  const port = Number($("if-port").value);
  const listen = $("if-listen").value.trim();

  // Protocol & runtime environment notice
  const note = $("if-proto-note");
  if (note) {
    if (networkMode === "host" && proto !== "mixed") {
      note.hidden = false;
      note.textContent = window.ConduitI18n.t("inbounds.hostSingboxNote");
    } else if (proto === "hysteria2") {
      note.hidden = false;
      note.textContent = window.ConduitI18n.t("inbounds.hy2UdpNote", { port: port || DEFAULT_PROTO_PORTS.hysteria2 });
    } else {
      note.hidden = true;
      note.textContent = "";
    }
  }

  // Real-time port conflict hint + native validity sync
  const portHint = $("if-port-hint");
  const portInput = $("if-port");
  if (portHint && portInput) {
    const wantNet = protoNetLayer(proto);
    const conflict = port > 0
      ? inbounds.find((item) => item.id !== editingInboundId && Number(item.port) === port && protoNetLayer(item.protocol) === wantNet)
      : null;
    if (wantNet === "tcp" && lastState && Number(lastState.ui_port) === port) {
      const msg = window.ConduitI18n.t("inbounds.uiPortConflictHint", { port });
      portHint.hidden = false;
      portHint.className = "field-hint err";
      portHint.textContent = msg;
      portInput.setCustomValidity(msg);
    } else if (conflict) {
      const msg = window.ConduitI18n.t("inbounds.portConflictHint", {
        port,
        net: wantNet.toUpperCase(),
        other: conflict.name || conflict.id,
      });
      portHint.hidden = false;
      portHint.className = "field-hint err";
      portHint.textContent = msg;
      portInput.setCustomValidity(msg);
    } else {
      portHint.hidden = true;
      portHint.textContent = "";
      portInput.setCustomValidity("");
    }
  }

  // Protocol concise usage guide
  const guideEl = $("if-proto-guide");
  if (guideEl) {
    const guideKeys = {
      mixed: "proto.guideMixed",
      vless: "proto.guideVLESS",
      vmess: "proto.guideVMess",
      hysteria2: "proto.guideHysteria2",
    };
    guideEl.textContent = window.ConduitI18n.t(guideKeys[proto] || "proto.guideVLESS");
  }

  // Show credential rotation warnings only when editing and the field was cleared.
  const uuidHint = $("if-uuid-hint");
  if (uuidHint) {
    const uuidCleared = Boolean(editingInboundId) && !$("if-uuid").value.trim();
    uuidHint.className = uuidCleared ? "field-hint warn" : "field-hint";
  }
  const hy2Hint = $("if-hy2-pass-hint");
  if (hy2Hint) {
    const hy2Cleared = Boolean(editingInboundId) && !$("if-hy2-pass").value.trim();
    hy2Hint.hidden = !hy2Cleared;
  }

  // Real-time non-loopback mixed password requirement hint + dynamic subtitle
  const passHint = $("if-mixed-pass-hint");
  const subEl = $("inbound-dialog-subtitle");
  const needsMixedAuth = proto === "mixed" && !isLoopbackListen(listen);
  if (subEl) {
    subEl.textContent = window.ConduitI18n.t(needsMixedAuth ? "inbounds.mixedSubtitle" : "inbounds.subtitle");
  }
  if (passHint) {
    if (needsMixedAuth) {
      const len = Array.from($("if-mixed-pass").value).length;
      passHint.hidden = false;
      passHint.className = len >= 16 && $("if-username").value.trim() ? "field-hint" : "field-hint warn";
      passHint.textContent = window.ConduitI18n.t("inbounds.mixedPassWarn", { len });
    } else {
      passHint.hidden = true;
      passHint.textContent = "";
    }
  }
}

function syncInboundFormVisibility() {
  const proto = $("if-protocol").value;
  const transport = $("if-transport").value;
  const isMixed = proto === "mixed";
  const isV2 = proto === "vless" || proto === "vmess";
  const isHY2 = proto === "hysteria2";

  $("if-mixed-fields").hidden = !isMixed;
  $("if-v2-fields").hidden = !isV2;
  $("if-hy2-fields").hidden = !isHY2;
  $("if-uuid-wrap").hidden = !isV2;
  $("if-hy2-adv").hidden = !isHY2;

  if (proto === "vless") {
    $("if-tls").checked = true;
    $("if-tls").disabled = true;
    $("if-tls-label").textContent = window.ConduitI18n.t("inbounds.tlsRequired");
  } else if (proto === "vmess") {
    $("if-tls").disabled = false;
    $("if-tls-label").textContent = window.ConduitI18n.t("inbounds.tlsLabel");
  }

  const showWS = isV2 && transport === "ws";
  $("if-ws-core").hidden = !showWS;
  $("if-ws-adv").hidden = !showWS;
  const showTLS = proto === "vless" || proto === "hysteria2" || (proto === "vmess" && $("if-tls").checked);
  $("if-tls-meta").hidden = !showTLS;
  updateInboundLiveHints();
}

function populateInboundGroupSelect(selectedGroupID) {
  const select = $("if-group");
  select.replaceChildren();
  const list = routeGroups.length > 0
    ? routeGroups
    : [{ id: "default", name: window.ConduitI18n.t("groups.defaultName"), mode: "auto" }];
  for (const g of list) {
    const opt = document.createElement("option");
    opt.value = g.id;
    opt.textContent = `${g.name || g.id} · ${formatGroupPolicy(g)}`;
    select.appendChild(opt);
  }
  select.value = selectedGroupID || "default";
}

async function editInboundByID(id, triggerBtn = null) {
  const cached = inbounds.find((item) => item.id === id) || null;
  if (triggerBtn) triggerBtn.disabled = true;
  try {
    const res = await apiFetch(`./api/inbounds/${encodeURIComponent(id)}`);
    if (res.ok) {
      const full = await res.json();
      const idx = inbounds.findIndex((item) => item.id === id);
      if (idx >= 0) inbounds[idx] = full;
      openInboundDialog(full);
      return;
    }
    if (res.status === 404) {
      showToast(window.ConduitI18n.t("errors.inbound_not_found"), "err");
      await loadInbounds();
      return;
    }
    const body = await res.json().catch(() => ({}));
    showToast(apiErrorText(body, "inbounds.loadFailed"), "err");
  } catch (_) {
    if (cached && !cached._summaryOnly) {
      openInboundDialog(cached);
    } else {
      showToast(window.ConduitI18n.t("inbounds.loadFailed"), "err");
    }
  } finally {
    if (triggerBtn) triggerBtn.disabled = false;
  }
}

function syncAccessScopeFromListen() {
  const scope = $("if-access-scope");
  if (!scope) return;
  const listen = $("if-listen").value.trim();
  if (listen === "127.0.0.1" || listen === "::1" || listen === "localhost") scope.value = "local";
  else if (listen === "0.0.0.0" || listen === "::") scope.value = "public";
  else scope.value = "custom";
}

function openInboundDialog(inb = null) {
  editingInboundId = inb ? inb.id : null;
  inboundFormDirty = false;
  userTouchedAccessScope = Boolean(inb);
  $("inbound-dialog-title").textContent = window.ConduitI18n.t(inb ? "inbounds.editTitle" : "inbounds.createTitle");
  $("if-name").value = inb ? (inb.name || "") : "";
  $("if-id").value = inb ? inb.id : "";
  $("if-id").disabled = Boolean(inb);
  $("if-id").setCustomValidity("");
  const proto = inb ? inb.protocol : "vless";
  $("if-protocol").value = proto;
  $("if-listen").value = inb ? (inb.listen || "0.0.0.0") : "0.0.0.0";
  syncAccessScopeFromListen();
  $("if-port").value = inb ? String(inb.port) : String(nextAvailablePort(proto));
  $("if-enabled").checked = inb ? Boolean(inb.enabled) : true;
  populateInboundGroupSelect(inb ? inb.route_group_id : activeGroupID);

  $("if-username").value = inb ? (inb.username || "") : "";
  $("if-mixed-pass").value = inb && inb.protocol === "mixed" ? (inb.password || "") : "";
  $("if-transport").value = inb && inb.transport ? inb.transport : "ws";
  $("if-tls").checked = inb ? Boolean(inb.tls) : true;
  $("if-ws-path").value = inb && inb.ws_path ? inb.ws_path : "/ws";
  $("if-ws-host").value = inb ? (inb.ws_host || "") : "";
  $("if-uuid").value = inb ? (inb.uuid || "") : "";
  $("if-hy2-pass").value = inb && inb.protocol === "hysteria2" ? (inb.password || "") : "";
  $("if-hy2-obfs").value = inb ? (inb.obfs_password || "") : "";
  $("if-sni").value = inb ? (inb.server_name || "") : "";
  $("if-cert").value = inb ? (inb.tls_cert_path || "") : "";
  $("if-key").value = inb ? (inb.tls_key_path || "") : "";

  const hy2Hint = $("if-hy2-pass-hint");
  if (hy2Hint) hy2Hint.hidden = true;

  const hasCustomAdvanced = Boolean(
    inb && (
      inb.ws_host || inb.obfs_password || inb.tls_cert_path || inb.tls_key_path ||
      (inb.server_name && inb.server_name !== "conduitvpn.local") ||
      ($("if-access-scope") && $("if-access-scope").value === "custom")
    )
  );
  $("if-advanced").open = hasCustomAdvanced;

  syncInboundFormVisibility();
  setFormMessage($("inbound-form-msg"), "", false);
  $("inbound-dialog").showModal();
  requestAnimationFrame(() => $("if-name")?.focus());
}

const closeInboundDialog = wireDialogClose($("inbound-dialog"), () => inboundFormDirty, () => { inboundFormDirty = false; });
$("btn-inbound-add").addEventListener("click", () => openInboundDialog(null));
$("btn-inbound-close").addEventListener("click", closeInboundDialog);
$("btn-inbound-cancel").addEventListener("click", closeInboundDialog);
$("btn-inbound-new-group").addEventListener("click", () => {
  openGroupDialog(null, (newGroupID) => {
    populateInboundGroupSelect(newGroupID);
    inboundFormDirty = true;
  });
});

$("if-access-scope").addEventListener("change", () => {
  inboundFormDirty = true;
  userTouchedAccessScope = true;
  const v = $("if-access-scope").value;
  if (v === "local") $("if-listen").value = "127.0.0.1";
  else if (v === "public") $("if-listen").value = "0.0.0.0";
  else if (v === "custom") {
    $("if-advanced").open = true;
    $("if-listen").focus();
  }
  updateInboundLiveHints();
});

$("inbound-form").addEventListener("invalid", (e) => {
  const details = e.target && e.target.closest ? e.target.closest("details") : null;
  if (details && !details.open) details.open = true;
}, true);

$("btn-gen-uuid").addEventListener("click", () => {
  $("if-uuid").value = generateUUIDv4();
  inboundFormDirty = true;
  updateInboundLiveHints();
});
$("btn-gen-mixed-pass").addEventListener("click", () => {
  $("if-mixed-pass").value = generateStrongPassword(24);
  inboundFormDirty = true;
  updateInboundLiveHints();
});
$("btn-gen-hy2-pass").addEventListener("click", () => {
  $("if-hy2-pass").value = generateStrongPassword(24);
  inboundFormDirty = true;
  updateInboundLiveHints();
});

$("if-protocol").addEventListener("change", () => {
  inboundFormDirty = true;
  const proto = $("if-protocol").value;
  if (!editingInboundId) {
    $("if-port").value = String(nextAvailablePort(proto));
    if (!userTouchedAccessScope) {
      if (proto === "mixed") {
        $("if-listen").value = "127.0.0.1";
      } else if ($("if-listen").value === "127.0.0.1") {
        $("if-listen").value = "0.0.0.0";
      }
      syncAccessScopeFromListen();
    }
    if (proto === "vmess") {
      $("if-tls").checked = false;
      $("if-transport").value = "tcp";
    } else if (proto === "vless") {
      $("if-tls").checked = true;
      $("if-transport").value = "ws";
    }
  }
  syncInboundFormVisibility();
});
$("if-transport").addEventListener("change", () => { inboundFormDirty = true; syncInboundFormVisibility(); });
$("if-tls").addEventListener("change", () => { inboundFormDirty = true; syncInboundFormVisibility(); });
$("if-listen").addEventListener("input", () => { inboundFormDirty = true; userTouchedAccessScope = true; syncAccessScopeFromListen(); updateInboundLiveHints(); });
["if-port", "if-username", "if-mixed-pass", "if-uuid", "if-hy2-pass"].forEach((id) => {
  $(id).addEventListener("input", () => { inboundFormDirty = true; updateInboundLiveHints(); });
});
$("if-id").addEventListener("input", () => {
  inboundFormDirty = true;
  const val = $("if-id").value.trim();
  if (val && !/^[a-z0-9][a-z0-9-]*$/.test(val)) {
    $("if-id").setCustomValidity(window.ConduitI18n.t("form.idPatternErr"));
  } else {
    $("if-id").setCustomValidity("");
  }
});
$("inbound-form").addEventListener("input", () => { inboundFormDirty = true; });
$("inbound-form").addEventListener("change", () => { inboundFormDirty = true; });

$("inbound-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const msg = $("inbound-form-msg");
  const saveBtn = $("btn-inbound-save");
  const proto = $("if-protocol").value;
  const listen = $("if-listen").value.trim();

  updateInboundLiveHints();
  ["if-port", "if-username", "if-mixed-pass"].forEach((id) => {
    const el = $(id);
    if (el) { el.removeAttribute("aria-invalid"); el.classList.remove("input-error"); }
  });
  if (!$("if-port").checkValidity()) {
    setFormMessage(msg, $("if-port").validationMessage, true);
    $("if-port").setAttribute("aria-invalid", "true");
    $("if-port").classList.add("input-error");
    $("if-port").focus();
    return;
  }
  if (proto === "mixed" && !isLoopbackListen(listen)) {
    const u = $("if-username").value.trim();
    const pLen = Array.from($("if-mixed-pass").value).length;
    if (!u || pLen < 16) {
      setFormMessage(msg, window.ConduitI18n.t("inbounds.mixedAuthRequired"), true);
      const badEl = !u ? $("if-username") : $("if-mixed-pass");
      badEl.setAttribute("aria-invalid", "true");
      badEl.classList.add("input-error");
      badEl.focus();
      return;
    }
  }

  setFormMessage(msg, window.ConduitI18n.t("action.saving"), false);
  saveBtn.disabled = true;

  const payload = {
    name: $("if-name").value.trim(),
    protocol: proto,
    enabled: $("if-enabled").checked,
    listen,
    port: Number($("if-port").value),
    route_group_id: $("if-group").value || "default",
  };
  if (!editingInboundId && $("if-id").value.trim()) {
    payload.id = $("if-id").value.trim();
  }
  if (proto === "mixed") {
    payload.username = $("if-username").value.trim();
    payload.password = $("if-mixed-pass").value;
  } else if (proto === "vless" || proto === "vmess") {
    payload.transport = $("if-transport").value;
    payload.tls = proto === "vless" ? true : $("if-tls").checked;
    payload.uuid = $("if-uuid").value.trim();
    if (payload.transport === "ws") {
      payload.ws_path = $("if-ws-path").value.trim();
      payload.ws_host = $("if-ws-host").value.trim();
    }
    if (payload.tls) {
      payload.server_name = $("if-sni").value.trim();
      payload.tls_cert_path = $("if-cert").value.trim();
      payload.tls_key_path = $("if-key").value.trim();
    }
  } else if (proto === "hysteria2") {
    payload.password = $("if-hy2-pass").value;
    payload.obfs_password = $("if-hy2-obfs").value;
    payload.tls = true;
    payload.server_name = $("if-sni").value.trim();
    payload.tls_cert_path = $("if-cert").value.trim();
    payload.tls_key_path = $("if-key").value.trim();
  }

  const isEdit = Boolean(editingInboundId);
  const url = isEdit
    ? `./api/inbounds/${encodeURIComponent(editingInboundId)}`
    : "./api/inbounds";
  const method = isEdit ? "PUT" : "POST";
  try {
    const res = await apiFetch(url, {
      method,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      setFormMessage(msg, apiErrorText(body, "errors.inbound_invalid"), true);
      return;
    }
    inboundFormDirty = false;
    $("inbound-dialog").close();
    await Promise.all([loadInbounds(), loadRouteGroups()]);
    const savedName = body.name || payload.name || body.id;
    showToast(window.ConduitI18n.t(isEdit ? "inbounds.updatedToast" : "inbounds.createdToast", { name: savedName }), "ok");
    if (!isEdit && body && body.id) {
      openShareDialog(body.id);
    }
  } catch (_) {
    setFormMessage(msg, window.ConduitI18n.t("errors.network"), true);
  } finally {
    saveBtn.disabled = false;
  }
});

/* ---- share links dialog ---- */
async function copyText(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    await navigator.clipboard.writeText(text);
    return;
  }
  // Mount inside the active top-layer <dialog> (if any) so modal inertness
  // does not block selection/execCommand("copy") on plain HTTP pages.
  const prevFocus = document.activeElement;
  const hostContainer = getActiveOpenDialog() || document.body;
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.setAttribute("readonly", "");
  ta.style.position = "fixed";
  ta.style.opacity = "0";
  hostContainer.appendChild(ta);
  ta.select();
  const ok = document.execCommand("copy");
  hostContainer.removeChild(ta);
  if (prevFocus && typeof prevFocus.focus === "function") {
    try { prevFocus.focus({ preventScroll: true }); } catch (_) {}
  }
  if (!ok) throw new Error("copy failed");
}

let renderedShareHost = "";
let renderedShareItem = null;

function updateShareLoopbackWarning() {
  // Evaluate warning against the actually rendered share links; skip redundant host warning
  // when the listener itself is loopback-only (covered by #share-listen-warn).
  const warn = $("share-host-warn");
  const listenIsLoopback = renderedShareItem && isLoopbackListen(renderedShareItem.listen);
  if (warn) warn.hidden = listenIsLoopback || !isInvalidShareHost(renderedShareHost);
}

function syncShareStaleState() {
  const inputHost = $("share-host-input").value.trim();
  const isStale = Boolean(renderedShareItem) && !isLoopbackListen(renderedShareItem.listen) && inputHost !== renderedShareHost;
  const staleNote = $("share-stale-note");
  if (staleNote) staleNote.hidden = !isStale;
  const refreshBtn = $("btn-share-refresh");
  if (refreshBtn) refreshBtn.classList.toggle("btn-ghost", !isStale);
  const qrWrap = $("share-qr-wrap");
  if (qrWrap && renderedShareItem) {
    const canShowQR = !isStale && !isLoopbackListen(renderedShareItem.listen) && !isInvalidShareHost(renderedShareHost);
    qrWrap.querySelectorAll(".share-qr-card").forEach((card) => { card.hidden = !canShowQR; });
    qrWrap.classList.toggle("qr-muted", !canShowQR);
    if (isStale) qrWrap.hidden = true;
    else if (qrWrap.children.length > 0) qrWrap.hidden = false;
  }
  document.querySelectorAll("#share-uri-list .share-uri-item").forEach((box) => {
    box.classList.toggle("is-stale", isStale);
  });
  document.querySelectorAll("#share-uri-list .share-uri-copy-btn, #share-uri-list .share-uri-box").forEach((el) => {
    el.disabled = isStale;
  });
}

function renderShareDialog(item, hostUsed) {
  renderedShareItem = item;
  renderedShareHost = hostUsed;
  const listenIsLoopback = isLoopbackListen(item.listen);
  const hostRow = $("share-host-row");
  if (hostRow) hostRow.hidden = listenIsLoopback;
  updateShareLoopbackWarning();
  $("share-subtitle").textContent = `${item.name || item.id} · ${item.protocol.toUpperCase()} · :${item.port}`;
  const listenWarn = $("share-listen-warn");
  const listenWarnText = $("share-listen-warn-text");
  if (listenWarn) {
    const addr = `${item.listen || "127.0.0.1"}:${item.port}`;
    if (listenIsLoopback) {
      listenWarn.hidden = false;
      if (listenWarnText) listenWarnText.textContent = window.ConduitI18n.t("share.listenLoopbackWarn", { addr });
    } else {
      listenWarn.hidden = true;
      if (listenWarnText) listenWarnText.textContent = "";
    }
  }
  const selfSignedNote = $("share-selfsigned-note");
  if (selfSignedNote) {
    const usesSelfSigned = Boolean(item.tls && !item.tls_cert_path && !item.tls_key_path);
    selfSignedNote.hidden = !usesSelfSigned;
  }

  const qrWrap = $("share-qr-wrap");
  const uriWrap = $("share-uri-list");
  uriWrap.replaceChildren();
  const hostIsInvalid = isInvalidShareHost(renderedShareHost);
  if (qrWrap) {
    qrWrap.replaceChildren();
    qrWrap.classList.toggle("qr-muted", listenIsLoopback || hostIsInvalid);
    qrWrap.hidden = true;
  }

  const uris = item.share_uris || {};
  let anyQRTooLong = false;
  const uriEntries = Object.entries(uris);
  for (let idx = 0; idx < uriEntries.length; idx++) {
    const [scheme, uri] = uriEntries[idx];
    // Only render scannable QR codes when both listener and share host are externally reachable.
    if (!listenIsLoopback && !hostIsInvalid && qrWrap && window.ConduitQR && typeof window.ConduitQR.renderSVG === "function") {
      const svg = window.ConduitQR.renderSVG(uri, window.ConduitI18n.t("share.qrLabel", { scheme: scheme.toUpperCase() }));
      if (svg) {
        const card = document.createElement("div");
        card.className = "share-qr-card";
        const cap = document.createElement("span");
        cap.className = "share-qr-caption";
        cap.textContent = scheme.toUpperCase();
        card.append(svg, cap);
        qrWrap.appendChild(card);
        qrWrap.hidden = false;
      } else {
        anyQRTooLong = true;
      }
    }

    const box = document.createElement("div");
    box.className = "share-uri-item";
    const head = document.createElement("div");
    head.className = "share-uri-head";
    const label = document.createElement("strong");
    label.textContent = scheme.toUpperCase();
    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.className = idx === 0 ? "btn btn-xs share-uri-copy-btn" : "btn btn-ghost btn-xs share-uri-copy-btn";
    copyBtn.textContent = window.ConduitI18n.t("action.copy");
    copyBtn.addEventListener("click", async () => {
      try {
        await copyText(uri);
        copyBtn.textContent = window.ConduitI18n.t("action.copied");
        setFormMessage($("share-msg"), window.ConduitI18n.t("share.copied"), false);
        setTimeout(() => { copyBtn.textContent = window.ConduitI18n.t("action.copy"); }, 1500);
      } catch (_) {
        setFormMessage($("share-msg"), window.ConduitI18n.t("share.copyFailed"), true);
      }
    });
    head.append(label, copyBtn);

    const input = document.createElement("input");
    input.type = "text";
    input.readOnly = true;
    input.className = "share-uri-box";
    input.setAttribute("aria-label", window.ConduitI18n.t("share.uriInputLabel", { scheme: scheme.toUpperCase() }));
    input.value = uri;
    input.addEventListener("focus", () => input.select());

    box.append(head, input);
    uriWrap.appendChild(box);
  }
  if (qrWrap) {
    if (anyQRTooLong) {
      const note = document.createElement("div");
      note.className = "share-qr-note";
      note.textContent = window.ConduitI18n.t("share.qrTooLong");
      qrWrap.appendChild(note);
      qrWrap.hidden = false;
    }
  }

  const meta = $("share-meta");
  meta.replaceChildren();
  const defaultName = window.ConduitI18n.t("groups.defaultName");
  const grp = groupByID(item.route_group_id);
  const rows = [
    { k: window.ConduitI18n.t("share.metaProtocol"), v: item.protocol.toUpperCase(), copyable: false },
    { k: window.ConduitI18n.t("share.metaGroup"), v: grp ? (grp.name || grp.id) : (item.route_group_id === "default" ? defaultName : (item.route_group_id || defaultName)), copyable: false },
  ];
  if (item.transport) {
    const trLabel = item.transport.toUpperCase() + (item.ws_path ? ` (${item.ws_path})` : "") + (item.tls ? " + TLS" : "");
    rows.push({ k: window.ConduitI18n.t("share.metaTransport"), v: trLabel, copyable: false });
  }
  if (item.uuid) rows.push({ k: window.ConduitI18n.t("share.metaUUID"), v: item.uuid, copyable: true });
  if (item.username) rows.push({ k: window.ConduitI18n.t("share.metaUser"), v: item.username, copyable: true });
  if (item.password) rows.push({ k: window.ConduitI18n.t("share.metaPassword"), v: item.password, copyable: true });
  if (item.obfs_password) rows.push({ k: window.ConduitI18n.t("share.metaObfs"), v: item.obfs_password, copyable: true });
  if (item.server_name) rows.push({ k: window.ConduitI18n.t("share.metaSNI"), v: item.server_name, copyable: true });

  for (const r of rows) {
    const row = document.createElement("div");
    const kEl = document.createElement("span");
    kEl.textContent = r.k;
    const vEl = document.createElement("strong");
    vEl.className = "mono";
    vEl.textContent = r.v;
    row.append(kEl, vEl);
    if (r.copyable) {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "btn btn-ghost btn-xs";
      btn.textContent = window.ConduitI18n.t("action.copy");
      btn.setAttribute("aria-label", `${window.ConduitI18n.t("action.copy")} ${r.k}`);
      btn.addEventListener("click", async () => {
        try {
          await copyText(r.v);
          btn.textContent = window.ConduitI18n.t("action.copied");
          setFormMessage($("share-msg"), window.ConduitI18n.t("share.copied"), false);
          setTimeout(() => { btn.textContent = window.ConduitI18n.t("action.copy"); }, 1500);
        } catch (_) {
          setFormMessage($("share-msg"), window.ConduitI18n.t("share.copyFailed"), true);
        }
      });
      row.appendChild(btn);
    } else {
      row.appendChild(document.createElement("span"));
    }
    meta.appendChild(row);
  }
}

let shareFetchSeq = 0;

async function fetchAndRenderShare(id, notifyUpdate = false) {
  const seq = ++shareFetchSeq;
  const rawHost = $("share-host-input").value.trim();
  const effectiveHost = rawHost || window.location.hostname || "";
  if (!rawHost && effectiveHost) $("share-host-input").value = effectiveHost;

  const refreshBtn = $("btn-share-refresh");
  const retryBtn = $("btn-share-retry");
  const uriWrap = $("share-uri-list");
  const meta = $("share-meta");
  if (refreshBtn) refreshBtn.disabled = true;
  if (retryBtn) retryBtn.hidden = true;

  if ($("share-qr-wrap")) {
    $("share-qr-wrap").replaceChildren();
    $("share-qr-wrap").hidden = true;
  }
  if ($("share-selfsigned-note")) $("share-selfsigned-note").hidden = true;
  // Clear stale credentials from any previously viewed inbound before fetching.
  uriWrap.replaceChildren();
  const loading = document.createElement("div");
  loading.className = "share-loading";
  loading.textContent = window.ConduitI18n.t("share.loading");
  uriWrap.appendChild(loading);
  meta.replaceChildren();
  setFormMessage($("share-msg"), "", false);

  try {
    const query = effectiveHost ? `?host=${encodeURIComponent(effectiveHost)}` : "";
    const res = await apiFetch(`./api/inbounds/${encodeURIComponent(id)}${query}`);
    const body = await res.json().catch(() => ({}));
    if (seq !== shareFetchSeq || shareInboundId !== id || !$("share-dialog").open) return;
    if (!res.ok) {
      uriWrap.replaceChildren();
      setFormMessage($("share-msg"), apiErrorText(body, "share.loadFailed"), true);
      if (retryBtn) retryBtn.hidden = false;
      return;
    }
    // Persist the share host only after the server has accepted it so an
    // invalid input never poisons localStorage or subsequent API calls.
    saveSharePublicHost(rawHost);
    renderShareDialog(body, effectiveHost);
    syncShareStaleState();
    if (notifyUpdate) {
      setFormMessage($("share-msg"), window.ConduitI18n.t("share.updated", { host: effectiveHost }), false);
    }
  } catch (_) {
    if (seq !== shareFetchSeq || shareInboundId !== id || !$("share-dialog").open) return;
    uriWrap.replaceChildren();
    setFormMessage($("share-msg"), window.ConduitI18n.t("share.loadFailed"), true);
    if (retryBtn) retryBtn.hidden = false;
  } finally {
    if (seq === shareFetchSeq && refreshBtn) refreshBtn.disabled = false;
  }
}

async function openShareDialog(id) {
  shareInboundId = id;
  renderedShareItem = null;
  renderedShareHost = sharePublicHost || window.location.hostname || "";
  $("share-subtitle").textContent = "—";
  $("share-uri-list").replaceChildren();
  $("share-meta").replaceChildren();
  if ($("share-listen-warn")) $("share-listen-warn").hidden = true;
  if ($("share-stale-note")) $("share-stale-note").hidden = true;
  if ($("btn-share-refresh")) $("btn-share-refresh").classList.add("btn-ghost");
  setFormMessage($("share-msg"), "", false);
  $("share-host-input").value = renderedShareHost;
  updateShareLoopbackWarning();
  const dialog = $("share-dialog");
  if (!dialog.open) dialog.showModal();
  await fetchAndRenderShare(id, false);
  // Avoid popping mobile virtual keyboard when host is already valid; focus first copy action instead.
  requestAnimationFrame(() => {
    if (isInvalidShareHost(renderedShareHost) && !(renderedShareItem && isLoopbackListen(renderedShareItem.listen))) {
      $("share-host-input")?.focus();
    } else {
      (document.querySelector("#share-uri-list .share-uri-copy-btn") || $("btn-share-done"))?.focus();
    }
  });
}

const closeShareDialog = wireDialogClose($("share-dialog"), null, null);
$("share-dialog").addEventListener("close", () => {
  shareFetchSeq++;
  shareInboundId = null;
  renderedShareItem = null;
});
$("btn-share-close").addEventListener("click", closeShareDialog);
$("btn-share-done").addEventListener("click", closeShareDialog);
$("btn-share-refresh").addEventListener("click", () => {
  if (shareInboundId) fetchAndRenderShare(shareInboundId, true);
});
$("btn-share-retry").addEventListener("click", () => {
  if (shareInboundId) fetchAndRenderShare(shareInboundId, false);
});
if ($("btn-share-edit-inbound")) {
  $("btn-share-edit-inbound").addEventListener("click", () => {
    const id = shareInboundId;
    if (!id) return;
    $("share-dialog").close();
    editInboundByID(id);
  });
}
$("share-host-input").addEventListener("input", syncShareStaleState);
$("share-host-input").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && shareInboundId) {
    e.preventDefault();
    fetchAndRenderShare(shareInboundId, true);
  }
});

/* ---- real-time latency chart (per-group cached series) ---- */
const CHART_POINTS = 60; // ~2min at 2s state cadence
const latSeriesByGroup = new Map();
const latLastSampleAt = new Map();

function currentLatSeries() {
  let series = latSeriesByGroup.get(activeGroupID);
  if (!series) {
    series = [];
    latSeriesByGroup.set(activeGroupID, series);
  }
  return series;
}

function renderLatencySummaryAndChart() {
  const series = currentLatSeries();
  const vals = series.filter((x) => x != null);
  const last = vals[vals.length - 1];
  const maxVal = vals.length ? Math.max(...vals) : null;
  drawChart();
  const summary = last != null
    ? window.ConduitI18n.t("latency.current", { last, max: maxVal, count: vals.length })
    : (series.length ? window.ConduitI18n.t("latency.waiting") : window.ConduitI18n.t("latency.empty"));
  $("lat-summary").textContent = summary;
  const cv = $("lat-chart");
  if (cv) cv.setAttribute("aria-label", `${window.ConduitI18n.t("latency.section")}: ${summary}`);
}

function pushLatency(ms, groupID = activeGroupID) {
  const gid = groupID || "default";
  const now = Date.now();
  const prevTs = latLastSampleAt.get(gid) || 0;
  if (now - prevTs < 1200) return;
  latLastSampleAt.set(gid, now);

  let series = latSeriesByGroup.get(gid);
  if (!series) {
    series = [];
    latSeriesByGroup.set(gid, series);
  }
  const v = (ms && ms > 0) ? ms : null;
  series.push(v);
  if (series.length > CHART_POINTS) series.shift();
  if (gid === activeGroupID) renderLatencySummaryAndChart();
}

function cssVar(name) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

function drawChart() {
  const cv = $("lat-chart");
  if (!cv) return;
  const dpr = window.devicePixelRatio || 1;
  const w = cv.clientWidth, h = cv.clientHeight;
  if (w === 0) return;
  cv.width = w * dpr;
  cv.height = h * dpr;
  const ctx = cv.getContext("2d");
  ctx.scale(dpr, dpr);
  ctx.clearRect(0, 0, w, h);

  const pad = { top: 18, right: 8, bottom: 16, left: 8 };
  const plotW = w - pad.left - pad.right;
  const plotH = h - pad.top - pad.bottom;
  if (plotW <= 0 || plotH <= 0) return;

  const series = currentLatSeries();
  const vals = series.filter((x) => x != null);
  const rawMax = Math.max(100, ...vals, 1) * 1.15;
  const step = rawMax <= 200 ? 50 : 100;
  const max = Math.ceil(rawMax / step) * step;
  const border = cssVar("--border") || "#1e1e24";
  const accent = cssVar("--accent") || "#0066ff";
  const text2 = cssVar("--text-3") || "#8e8e9c";

  // grid + labels
  ctx.font = "11px ui-monospace, monospace";
  ctx.textBaseline = "bottom";
  ctx.fillStyle = text2;
  ctx.strokeStyle = border;
  ctx.lineWidth = 1;
  for (let g = 0; g <= 2; g++) {
    const y = pad.top + (g / 2) * plotH;
    ctx.beginPath();
    ctx.moveTo(pad.left, y);
    ctx.lineTo(w - pad.right, y);
    ctx.stroke();
    const label = Math.round(max * (1 - g / 2));
    ctx.fillText(`${label}ms`, pad.left + 2, y - 3);
  }

  // baseline at latest non-null value
  const latestSample = series.length ? series[series.length - 1] : null;
  if (latestSample != null && vals.length >= 2) {
    const y = pad.top + plotH - (latestSample / max) * plotH;
    ctx.setLineDash([3, 3]);
    ctx.strokeStyle = accent;
    ctx.globalAlpha = 0.4;
    ctx.beginPath();
    ctx.moveTo(pad.left, y);
    ctx.lineTo(w - pad.right, y);
    ctx.stroke();
    ctx.setLineDash([]);
    ctx.globalAlpha = 1;
  }

  // series line (right-aligned so latest sample always anchors to "Now")
  const offset = CHART_POINTS - series.length;
  ctx.strokeStyle = accent;
  ctx.lineWidth = 1.6;
  ctx.lineJoin = "round";
  ctx.beginPath();
  let started = false;
  for (let i = 0; i < series.length; i++) {
    const v = series[i];
    if (v == null) { started = false; continue; }
    const x = pad.left + ((offset + i) / (CHART_POINTS - 1)) * plotW;
    const y = pad.top + plotH - (v / max) * plotH;
    if (!started) { ctx.moveTo(x, y); started = true; }
    else ctx.lineTo(x, y);
  }
  ctx.stroke();

  // Draw end-point dot only when the most recent sample is live (non-null)
  if (latestSample != null) {
    const x = pad.left + plotW;
    const y = pad.top + plotH - (latestSample / max) * plotH;
    ctx.fillStyle = accent;
    ctx.beginPath();
    ctx.arc(x, y, 2.5, 0, Math.PI * 2);
    ctx.fill();
  }

  // Empty-state message & X-axis span labels
  ctx.font = "11px ui-monospace, monospace";
  ctx.fillStyle = text2;
  ctx.textBaseline = "bottom";
  if (vals.length === 0) {
    ctx.textAlign = "center";
    ctx.fillText(window.ConduitI18n.t("latency.empty"), pad.left + plotW / 2, pad.top + plotH / 2 + 4);
    ctx.textAlign = "left";
  }
  ctx.textAlign = "left";
  ctx.fillText(window.ConduitI18n.t("latency.windowStart"), pad.left + 2, h - 1);
  ctx.textAlign = "right";
  ctx.fillText(window.ConduitI18n.t("latency.now"), w - pad.right - 2, h - 1);
  ctx.textAlign = "left";
}

if (typeof ResizeObserver === "function" && $("lat-chart")) {
  let chartResizeRAF = 0;
  new ResizeObserver(() => {
    cancelAnimationFrame(chartResizeRAF);
    chartResizeRAF = requestAnimationFrame(drawChart);
  }).observe($("lat-chart"));
}

/* ---- logs ---- */


let logLevel = "all";
let logSearch = "";
let follow = true;
let lastLogs = [];

const LEVELS = { debug: 1, info: 2, warn: 3, error: 4 };
function formatLogTime(timestamp) {
  const time = new Date(timestamp);
  if (Number.isNaN(time.getTime())) return "";
  return new Intl.DateTimeFormat(window.ConduitI18n.locale(), {
    year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
  }).format(time);
}

function logMatchesFilters(entry) {
  const lvl = entry.lvl || "info";
  if (logLevel !== "all" && (LEVELS[lvl] || 0) < (LEVELS[logLevel] || 0)) return false;
  if (!logSearch) return true;
  const kv = Object.entries(entry)
    .filter(([k]) => k !== "ts")
    .map(([k, v]) => `${k}=${v}`)
    .join(" ")
    .toLowerCase();
  return kv.includes(logSearch);
}

function appendLog(entry) {
  const view = $("log-view");
  const emptyNote = view.querySelector(".empty-note");
  if (emptyNote) emptyNote.remove();
  const atBottom = view.scrollHeight - view.scrollTop - view.clientHeight < 24;
  const lvl = entry.lvl || "info";
  const line = document.createElement("span");
  line.className = `log-line lvl-${lvl}`;
  const ts = formatLogTime(entry.ts);
  const kv = Object.entries(entry)
    .filter(([k]) => k !== "ts" && k !== "lvl" && k !== "msg")
    .map(([k, v]) => `${k}=${v}`)
    .join(" ");
  const time = document.createElement("span");
  time.className = "t";
  time.textContent = ts;
  line.appendChild(time);
  line.append(` [${lvl.toUpperCase()}] ${entry.msg || ""}${kv ? " " + kv : ""}`);
  view.appendChild(line);
  if (view.childNodes.length > 800) view.removeChild(view.firstChild);
  if (follow && atBottom) view.scrollTop = view.scrollHeight;
}

function renderLogs(list) {
  lastLogs = Array.isArray(list) ? list.slice(-800) : [];
  const view = $("log-view");
  view.replaceChildren();
  const visible = lastLogs.filter(logMatchesFilters);
  if (visible.length === 0) {
    const hasLogFilter = logLevel !== "all" || Boolean(logSearch);
    const wrap = document.createElement("div");
    wrap.className = "empty-state-row empty-note";
    const empty = document.createElement("span");
    empty.textContent = window.ConduitI18n.t(hasLogFilter && lastLogs.length > 0 ? "logs.filterEmpty" : "logs.empty");
    wrap.appendChild(empty);
    if (hasLogFilter) {
      const clr = document.createElement("button");
      clr.type = "button";
      clr.className = "btn btn-ghost btn-xs";
      clr.textContent = window.ConduitI18n.t("logs.clearFilters");
      clr.addEventListener("click", () => {
        logLevel = "all";
        logSearch = "";
        $("log-search").value = "";
        document.querySelectorAll("#log-chips .chip").forEach((c) => {
          const isAll = c.dataset.level === "all";
          c.classList.toggle("active", isAll);
          c.setAttribute("aria-pressed", String(isAll));
        });
        renderLogs(lastLogs);
      });
      wrap.appendChild(clr);
    }
    view.appendChild(wrap);
    return;
  }
  for (const e of visible) appendLog(e);
  if (follow) view.scrollTop = view.scrollHeight;
}

function loadLogs() {
  if (sessionExpired) return;
  apiFetch("./api/logs?n=200")
    .then((r) => (r.ok ? r.json() : null))
    .then((list) => { if (Array.isArray(list)) renderLogs(list); })
    .catch(() => {});
}

document.querySelectorAll("#log-chips .chip").forEach((chip) => {
  chip.addEventListener("click", () => {
    document.querySelectorAll("#log-chips .chip").forEach((c) => {
      const active = c === chip;
      c.classList.toggle("active", active);
      c.setAttribute("aria-pressed", String(active));
    });
    logLevel = chip.dataset.level;
    renderLogs(lastLogs);
  });
});

$("log-search").addEventListener("input", (e) => {
  logSearch = e.target.value.trim().toLowerCase();
  renderLogs(lastLogs);
});

$("btn-clear-log").addEventListener("click", () => {
  lastLogs = [];
  renderLogs([]);
  showToast(window.ConduitI18n.t("logs.clearedToast"), "ok", window.ConduitI18n.t("logs.reload"), () => loadLogs());
});

const copyLogBtn = $("btn-copy-log");
if (copyLogBtn) {
  copyLogBtn.addEventListener("click", async () => {
    const visible = lastLogs.filter(logMatchesFilters);
    if (visible.length === 0) {
      showToast(window.ConduitI18n.t("logs.copyEmpty"), "warn");
      return;
    }
    const lines = visible.map((e) => {
      const ts = e.ts ? String(e.ts) : "";
      const lvl = e.lvl ? String(e.lvl).toUpperCase() : "INFO";
      const extras = Object.entries(e).filter(([k]) => !["ts", "lvl", "msg"].includes(k)).map(([k, v]) => `${k}=${v}`).join(" ");
      return [ts, lvl, e.msg || "", extras].filter(Boolean).join(" ");
    }).join("\n");
    try {
      await copyText(lines);
      showToast(window.ConduitI18n.t("logs.copiedToast", { count: visible.length }), "ok");
    } catch (_) {
      showToast(window.ConduitI18n.t("share.copyFailed"), "err");
    }
  });
}

function openHelpDialog() {
  const dlg = $("help-dialog");
  if (!dlg || dlg.open) return;
  const search = $("help-search");
  if (search) { search.value = ""; filterHelpDialog(""); }
  dlg.showModal();
}
function filterHelpDialog(query) {
  const q = (query || "").trim().toLowerCase();
  document.querySelectorAll("#help-dialog .help-list li").forEach((li) => {
    li.hidden = Boolean(q && !li.textContent.toLowerCase().includes(q));
  });
}
if ($("btn-help")) $("btn-help").addEventListener("click", openHelpDialog);
if ($("btn-help-top")) $("btn-help-top").addEventListener("click", openHelpDialog);
if ($("help-search")) $("help-search").addEventListener("input", (e) => filterHelpDialog(e.target.value));
if ($("btn-help-close")) $("btn-help-close").addEventListener("click", () => $("help-dialog")?.close());
if ($("btn-help-done")) $("btn-help-done").addEventListener("click", () => $("help-dialog")?.close());

if ($("node-select-all")) {
  $("node-select-all").addEventListener("change", (e) => {
    const checked = e.target.checked;
    document.querySelectorAll("#node-table tbody .node-row-cb").forEach((cb) => {
      const host = cb.dataset.host || "";
      if (checked) selectedNodeHosts.add(host);
      else selectedNodeHosts.delete(host);
    });
    renderTable(true);
  });
}
if ($("btn-nodes-batch-clear")) {
  $("btn-nodes-batch-clear").addEventListener("click", () => {
    selectedNodeHosts.clear();
    renderTable(true);
  });
}
if ($("btn-nodes-batch-blacklist")) {
  $("btn-nodes-batch-blacklist").addEventListener("click", async () => {
    const nodeByHost = new Map(nodes.map((n) => [n.host_name, n]));
    const hosts = Array.from(selectedNodeHosts).filter((h) => !nodeByHost.get(h)?.blacklist);
    if (hosts.length === 0) return;
    const liveHits = hosts.filter((h) => routeGroups.some((g) => g.enabled && g.current_node && g.current_node.host_name === h));
    if (liveHits.length > 0) {
      const ok = await openConfirmDialog({
        title: window.ConduitI18n.t("blacklist.confirmTitle", { host: liveHits.join(", ") }),
        body: window.ConduitI18n.t("blacklist.confirmBody"),
        detail: liveHits.join(", "),
        confirmLabel: window.ConduitI18n.t("action.blacklistNode"),
        danger: true,
      });
      if (!ok) return;
    }
    const btn = $("btn-nodes-batch-blacklist");
    btn.disabled = true;
    let done = 0;
    for (const host of hosts) {
      try {
        const r = await apiFetch("./api/blacklist", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ host, reason: "manual" }),
        });
        if (r.ok) { done++; selectedNodeHosts.delete(host); }
      } catch (_) {}
    }
    await Promise.all([
      loadRouteGroups(),
      loadNodes(),
      apiFetch("./api/state").then((r) => r.ok ? r.json() : null).then((snap) => { if (snap) renderState(snap); }),
    ]);
    renderTable(true);
    if (done > 0) showToast(window.ConduitI18n.t("nodes.blacklistedBatchToast", { count: done }), "ok");
    btn.disabled = false;
  });
}
if ($("btn-nodes-batch-restore")) {
  $("btn-nodes-batch-restore").addEventListener("click", async () => {
    const nodeByHost = new Map(nodes.map((n) => [n.host_name, n]));
    const hosts = Array.from(selectedNodeHosts).filter((h) => Boolean(nodeByHost.get(h)?.blacklist));
    if (hosts.length === 0) return;
    const btn = $("btn-nodes-batch-restore");
    btn.disabled = true;
    let done = 0;
    let failed = 0;
    let lastErrBody = null;
    try {
      for (const host of hosts) {
        try {
          const r = await apiFetch("./api/actions/restore-blacklist-node", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ host }),
          });
          if (r.ok) {
            done++;
            selectedNodeHosts.delete(host);
          } else {
            failed++;
            lastErrBody = await r.json().catch(() => null);
          }
        } catch (_) {
          failed++;
        }
      }
      await Promise.all([
        loadNodes(),
        loadRouteGroups(),
        apiFetch("./api/state").then((r) => r.ok ? r.json() : null).then((snap) => { if (snap) renderState(snap); }),
      ]);
      renderTable(true);
      if (done > 0 && failed === 0) {
        showToast(window.ConduitI18n.t("blacklist.restoredBatchToast", { count: done }), "ok");
      } else if (done > 0 && failed > 0) {
        showToast(window.ConduitI18n.t("blacklist.restoredPartialToast", { done, failed }), "err");
      } else if (failed > 0) {
        showToast(lastErrBody ? apiErrorText(lastErrBody, "blacklist.restoreFailed") : window.ConduitI18n.t("blacklist.restoreFailed"), "err");
      }
    } finally {
      btn.disabled = false;
    }
  });
}

["gf-name", "gf-country", "gf-node", "if-port", "if-username", "if-mixed-pass"].forEach((id) => {
  const el = $(id);
  if (el) el.addEventListener("input", () => { el.removeAttribute("aria-invalid"); el.classList.remove("input-error"); });
});

document.querySelectorAll("details.advanced-section").forEach((det) => {
  det.addEventListener("toggle", () => {
    if (det.open) det.scrollIntoView({ behavior: "smooth", block: "nearest" });
  });
});

$("btn-scroll").addEventListener("click", () => {
  follow = !follow;
  $("btn-scroll").classList.toggle("active", follow);
  $("btn-scroll").setAttribute("aria-pressed", String(follow));
  if (follow) {
    const view = $("log-view");
    view.scrollTop = view.scrollHeight;
  }
});

$("log-view").addEventListener("scroll", () => {
  const view = $("log-view");
  follow = view.scrollHeight - view.scrollTop - view.clientHeight < 24;
  $("btn-scroll").classList.toggle("active", follow);
  $("btn-scroll").setAttribute("aria-pressed", String(follow));
});

/* ---- actions & keyboard shortcuts ---- */
$("btn-refresh").addEventListener("click", async () => {
  const btn = $("btn-refresh");
  btn.disabled = true;
  btn.textContent = window.ConduitI18n.t("action.refreshing");
  try {
    const res = await apiFetch("./api/actions/update-nodes", { method: "POST" });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      showToast(apiErrorText(body, "action.refreshFailed"), "err");
    } else {
      showToast(window.ConduitI18n.t("action.refreshStarted"), "ok");
    }
  } catch (_) {
    showToast(window.ConduitI18n.t("errors.network"), "err");
  } finally {
    btn.disabled = false;
    btn.textContent = window.ConduitI18n.t("action.refresh");
  }
});

// Modifier-based shortcuts using physical e.code + '/' search focus
document.addEventListener("keydown", (e) => {
  if (e.metaKey || e.ctrlKey) return;
  if (document.querySelector("dialog[open]")) return;
  if (e.target && e.target.closest && e.target.closest("input, textarea, select, [contenteditable]")) return;
  if (!e.altKey && e.key === "/") {
    e.preventDefault();
    if (activeViewTab === "logs") {
      $("log-search")?.focus();
    } else {
      if (activeViewTab !== "nodes") setActiveViewTab("nodes", false);
      requestAnimationFrame(() => $("node-filter")?.focus());
    }
    return;
  }
  if (!e.altKey && e.key === "?") {
    e.preventDefault();
    openHelpDialog();
    return;
  }
  if (!e.altKey) return;
  if (e.code === "Digit1") { e.preventDefault(); setActiveViewTab("gateway", true); }
  else if (e.code === "Digit2") { e.preventDefault(); setActiveViewTab("nodes", true); }
  else if (e.code === "Digit3") { e.preventDefault(); setActiveViewTab("logs", true); }
  else if ((e.code === "BracketLeft" || e.code === "BracketRight") && routeGroups.length > 1) {
    e.preventDefault();
    const idx = routeGroups.findIndex((g) => g.id === activeGroupID);
    const step = e.code === "BracketRight" ? 1 : -1;
    const next = routeGroups[(idx + step + routeGroups.length) % routeGroups.length];
    if (next) setActiveGroupID(next.id);
  }
  else if (e.code === "KeyR") {
    e.preventDefault();
    $("btn-refresh").click();
  } else if (e.code === "KeyZ") {
    const undoBtns = document.querySelectorAll("#toast-region .toast-action");
    const undoBtn = undoBtns[undoBtns.length - 1];
    if (undoBtn) {
      e.preventDefault();
      undoBtn.click();
    }
  }
});

/* ---- SSE ---- */
function recordAllGroupLatencies(snap) {
  if (snap && Array.isArray(snap.route_groups) && snap.route_groups.length > 0) {
    for (const g of snap.route_groups) {
      pushLatency(g.current_node ? g.current_node.latency_ms : null, g.id);
    }
    return;
  }
  const cn = snap ? snap.current_node : null;
  pushLatency(cn ? cn.latency_ms : null, activeGroupID);
}

function connectStream() {
  if (sessionExpired) return;
  const es = new EventSource("./api/logs/stream");
  activeEventSource = es;
  es.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      if (msg.type === "log") {
        lastLogs.push(msg.payload);
        if (lastLogs.length > 800) lastLogs.shift();
        if (logMatchesFilters(msg.payload)) appendLog(msg.payload);
      } else if (msg.type === "state") {
        renderState(msg.payload);
        recordAllGroupLatencies(msg.payload);
      }
    } catch (_) {}
  };
  es.onerror = () => {
    es.close();
    if (activeEventSource === es) activeEventSource = null;
    if (!sessionExpired) {
      markGatewayFailure();
      setTimeout(connectStream, 3000);
    }
  };
}

// Backdrop close for blacklist dialog
wireDialogClose($("blacklist-dialog"), null, null);

/* ---- boot ---- */
document.addEventListener("conduit-theme-change", drawChart);
document.addEventListener("conduit-language-change", () => {
  routeGroupsSignature = "";
  lastRouteCountriesSig = "";
  lastNodeTableSig = "";
  if (lastState) renderState(lastState, { fromNetwork: false });
  updateConnectionBanner();
  populateNodeFilters();
  renderTable(true);
  populateRouteSelects(true);
  renderRoute();
  renderRouteGroups(true);
  renderInbounds(true);
  renderBlacklistManager();
  renderLogs(lastLogs);
  if (sourceStatus && $("sources-dialog").open) renderSourceStatus(sourceStatus);
  if (shareInboundId && $("share-dialog").open) fetchAndRenderShare(shareInboundId, false);
  renderLatencySummaryAndChart();
});
window.ConduitTheme.initControls();

async function pollStateOnce() {
  if (sessionExpired) return;
  let snap;
  try {
    const res = await apiFetch("./api/state");
    if (!res.ok) {
      if (res.status !== 401) markGatewayFailure();
      return;
    }
    snap = await res.json();
  } catch (_) {
    markGatewayFailure();
    return;
  }
  try {
    renderState(snap);
    recordAllGroupLatencies(snap);
    if ((snap.purity_pending || 0) > 0) loadNodes();
  } catch (err) {
    console.error("renderState failed:", err);
  }
}

function seedTableLoadingSkeleton(tableSelector, colSpan) {
  const tbody = document.querySelector(`${tableSelector} tbody`);
  if (!tbody || tbody.children.length > 0) return;
  const tr = document.createElement("tr");
  const td = document.createElement("td");
  td.colSpan = colSpan;
  td.className = "empty-note";
  const bar = document.createElement("span");
  bar.className = "skeleton-bar";
  bar.setAttribute("aria-hidden", "true");
  const sr = document.createElement("span");
  sr.className = "sr-only";
  sr.textContent = window.ConduitI18n.t("loading.state");
  td.append(bar, sr);
  tr.appendChild(td);
  tbody.appendChild(tr);
}

seedTableLoadingSkeleton("#groups-table", 7);
seedTableLoadingSkeleton("#inbounds-table", 7);
seedTableLoadingSkeleton("#node-table", 11);

pollStateOnce();

// uptime ticker (pauses when offline or session expired)
setInterval(() => {
  if (sessionExpired || gatewayOffline || !lastState) return;
  $("c-uptime").textContent = fmtUptime(Date.now() / 1000 - bootTs);
}, 1000);

// state poller: keeps status + latency chart dense even when proxies
// throttle the SSE stream (e.g. Cloudflare buffering), pausing when tab is hidden.
setInterval(() => {
  if (document.visibilityState === "hidden") return;
  pollStateOnce();
}, 3000);
setInterval(() => {
  if (document.visibilityState === "hidden") return;
  if (activeViewTab === "nodes" || routeDraftMode !== "auto" || $("group-dialog")?.open) {
    loadNodes();
  }
}, 5000);
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") {
    pollStateOnce();
    if (activeViewTab === "nodes") loadNodes();
  }
});

loadNodes();
loadLogs();
loadRoute();
loadRouteGroups();
loadInbounds();
connectStream();
