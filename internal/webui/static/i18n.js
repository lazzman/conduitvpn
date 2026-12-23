/* Shared localization for the login and management pages. */
"use strict";

(() => {
  const storageKey = "conduit-language";
  const supported = ["zh-CN", "zh-TW", "en"];
  const messages = {
    en: {
      "page.gateway": "ConduitVPN · Gateway", "page.login": "ConduitVPN · Sign in",
      "language.select": "Select language", "language.menu": "Open language menu",
      "theme.menu": "Open theme menu", "theme.system": "Theme: System", "theme.dark": "Theme: Dark", "theme.light": "Theme: Light",
      "gateway.status": "Gateway status", "action.refresh": "Update nodes", "action.refreshTitle": "Fetch and benchmark nodes now", "action.refreshing": "Updating...", "action.apply": "Apply", "action.applying": "Applying...", "action.applied": "Applied", "action.failed": "Request failed",
      "status.idle": "IDLE", "status.fetching": "FETCHING", "status.connecting": "CONNECTING", "status.connected": "CONNECTED", "status.drifting": "DRIFTING",
      "card.node": "Current node", "card.egress": "Tunnel egress", "card.proxy": "Proxy port", "card.uptime": "Uptime", "card.proxySub": "HTTP + SOCKS5 · Single port", "card.switching": "Connecting {target}, then switching from {current}", "blacklist.count": "{count} node(s) blacklisted",
      "blacklist.open": "Manage blacklist", "route.section": "Routing mode", "route.autoDetail": "Smart automatic configuration", "route.auto": "Smart", "route.country": "Fixed country / region", "route.fixed": "Fixed IP", "route.none": "None selected", "route.selectNode": "Select a node...",
      "latency.section": "Live latency", "latency.current": "Current {last}ms · Peak {max}ms · Samples {count}", "latency.waiting": "Waiting for samples...", "latency.empty": "No data",
      "nodes.section": "Nodes", "nodes.filter": "Filter...", "nodes.empty": "No nodes. Use Update nodes in the top right to fetch them.", "nodes.latency": "Latency", "nodes.country": "Country / region", "nodes.host": "Host", "nodes.ip": "IP", "nodes.protocol": "Protocol", "nodes.score": "Score", "nodes.ping": "Ping", "nodes.actions": "Actions", "nodes.lock": "Lock", "nodes.lockTitle": "Lock this node (Fixed IP mode)", "nodes.source": "Source", "nodes.attrs": "Attributes", "nodes.postal": "Postal", "nodes.filterAll": "All", "nodes.filterCountry": "Country", "nodes.filterSource": "Source", "nodes.filterAttr": "Attribute", "nodes.sourceIsp": "Residential", "nodes.sourceHosting": "Datacenter", "nodes.sourceBusiness": "Business", "nodes.sourceEducation": "Education", "nodes.attrVpn": "VPN", "nodes.attrProxy": "Proxy", "nodes.attrTor": "Tor", "nodes.attrRelay": "Relay", "nodes.attrHosting": "Hosting", "nodes.attrMobile": "Mobile", "nodes.attrAnycast": "Anycast", "nodes.attrAnonymous": "Anonymous", "nodes.attrSatellite": "Satellite", "nodes.purityPending": "Checking...", "nodes.purityError": "Lookup failed",
      "logs.section": "Logs", "logs.all": "All", "logs.warn": "Warnings", "logs.error": "Errors", "logs.follow": "Follow", "logs.followTitle": "Auto-scroll", "logs.clear": "Clear", "logs.empty": "No logs",
      "blacklist.title": "Blacklist management", "blacklist.close": "Close blacklist management", "blacklist.test": "Test all", "blacklist.testing": "Testing...", "blacklist.restore": "Restore available nodes", "blacklist.host": "Host", "blacklist.node": "Node", "blacklist.reason": "Blacklist reason", "blacklist.time": "Blacklisted at", "blacklist.result": "Verification result", "blacklist.empty": "No blacklisted nodes", "blacklist.progressRunning": "Verifying {completed} / {total}", "blacklist.progressDone": "Completed {completed} / {total}", "blacklist.notTested": "Not tested", "blacklist.nodeMissing": "Not in the current node pool", "blacklist.pending": "Pending", "blacklist.running": "Verifying...", "blacklist.passed": "Available", "blacklist.failed": "Unavailable", "blacklist.skipped": "Cannot verify", "blacklist.unknown": "Not tested",
      "login.title": "Management console", "login.subtitle": "Enter your administrator credentials to continue", "login.username": "Username", "login.password": "Password", "login.submit": "Sign in", "login.demoHint": "Demo account: admin <span>Password: demo</span>",
      "errors.unauthorized": "Your session has expired. Please sign in again.", "errors.method_not_allowed": "This action is not allowed.", "errors.rate_limited": "Too many attempts. Please try again later.", "errors.invalid_json": "Invalid request data.", "errors.auth_not_initialized": "Authentication is not configured.", "errors.login_failed": "Sign-in failed.", "errors.session_capacity": "The session limit has been reached.", "errors.route_invalid": "The routing configuration is invalid.", "errors.blacklist_test_running": "Blacklist verification is already running.", "errors.too_many_log_streams": "Too many log streams are open.", "errors.verification_failed": "Verification failed.", "errors.node_not_found": "The node is not in the current node pool.", "errors.internal_error": "An internal error occurred.", "errors.unknown": "The request could not be completed.", "errors.network": "Network error. Please try again.",
      "uptime.days": "{days}d {hours}h", "uptime.hours": "{hours}h {minutes}m", "uptime.minutes": "{minutes}m {seconds}s",
    },
    "zh-CN": {
      "page.gateway": "ConduitVPN · 网关", "page.login": "ConduitVPN · 登录", "language.select": "选择语言", "language.menu": "打开语言菜单", "theme.menu": "打开主题菜单", "theme.system": "主题：跟随系统", "theme.dark": "主题：深色", "theme.light": "主题：浅色", "gateway.status": "网关状态", "action.refresh": "更新节点", "action.refreshTitle": "立即拉取并测速", "action.refreshing": "更新中…", "action.apply": "应用", "action.applying": "应用中…", "action.applied": "已应用", "action.failed": "请求失败", "status.idle": "空闲", "status.fetching": "拉取中", "status.connecting": "连接中", "status.connected": "已连接", "status.drifting": "漂移中", "card.node": "当前节点", "card.egress": "隧道出口", "card.proxy": "代理端口", "card.uptime": "运行时长", "card.proxySub": "HTTP + SOCKS5 · 单端口", "card.switching": "正在连接 {target}，成功后再从 {current} 切过去", "blacklist.count": "已拉黑 {count} 个节点", "blacklist.open": "管理黑名单", "route.section": "路由模式", "route.autoDetail": "智能自动配置", "route.auto": "智能", "route.country": "固定国家地区", "route.fixed": "固定 IP", "route.none": "未选择", "route.selectNode": "选择节点…", "latency.section": "实时延迟", "latency.current": "当前 {last}ms · 峰值 {max}ms · 采样 {count}", "latency.waiting": "等待采样…", "latency.empty": "暂无数据", "nodes.section": "节点", "nodes.filter": "过滤…", "nodes.empty": "暂无节点 — 点击右上角“更新节点”拉取", "nodes.latency": "延迟", "nodes.country": "国家地区", "nodes.host": "主机", "nodes.ip": "IP", "nodes.protocol": "协议", "nodes.score": "分数", "nodes.ping": "Ping", "nodes.actions": "操作", "nodes.lock": "锁定", "nodes.lockTitle": "锁定此节点（固定 IP 模式）", "nodes.source": "来源", "nodes.attrs": "属性", "nodes.postal": "邮编", "nodes.filterAll": "全部", "nodes.filterCountry": "国家", "nodes.filterSource": "来源", "nodes.filterAttr": "属性", "nodes.sourceIsp": "家宽", "nodes.sourceHosting": "机房", "nodes.sourceBusiness": "企业", "nodes.sourceEducation": "教育", "nodes.attrVpn": "VPN", "nodes.attrProxy": "代理", "nodes.attrTor": "Tor", "nodes.attrRelay": "中继", "nodes.attrHosting": "机房", "nodes.attrMobile": "移动", "nodes.attrAnycast": "Anycast", "nodes.attrAnonymous": "匿名", "nodes.attrSatellite": "卫星", "nodes.purityPending": "检测中...", "nodes.purityError": "检测失败", "logs.section": "日志", "logs.all": "全部", "logs.warn": "警告", "logs.error": "错误", "logs.follow": "跟随", "logs.followTitle": "自动滚动", "logs.clear": "清空", "logs.empty": "暂无日志", "blacklist.title": "黑名单管理", "blacklist.close": "关闭黑名单管理", "blacklist.test": "批量测试", "blacklist.testing": "测试中…", "blacklist.restore": "恢复可用节点", "blacklist.host": "主机", "blacklist.node": "节点", "blacklist.reason": "拉黑原因", "blacklist.time": "拉黑时间", "blacklist.result": "验证结果", "blacklist.empty": "暂无拉黑节点", "blacklist.progressRunning": "验证中 {completed} / {total}", "blacklist.progressDone": "已完成 {completed} / {total}", "blacklist.notTested": "尚未测试", "blacklist.nodeMissing": "当前节点池未找到", "blacklist.pending": "等待测试", "blacklist.running": "验证中…", "blacklist.passed": "可用", "blacklist.failed": "不可用", "blacklist.skipped": "无法验证", "blacklist.unknown": "未测试", "login.title": "管理后台", "login.subtitle": "请输入您的管理账号和安全密码以继续", "login.username": "用户名", "login.password": "密码", "login.submit": "登 录", "login.demoHint": "演示账号：admin · 密码：demo", "errors.unauthorized": "登录会话已过期，请重新登录。", "errors.method_not_allowed": "不允许此操作。", "errors.rate_limited": "尝试次数过多，请稍后重试。", "errors.invalid_json": "请求数据无效。", "errors.auth_not_initialized": "认证尚未配置。", "errors.login_failed": "登录失败。", "errors.session_capacity": "会话数量已达到上限。", "errors.route_invalid": "路由配置无效。", "errors.blacklist_test_running": "黑名单验证正在进行。", "errors.too_many_log_streams": "日志流连接过多。", "errors.verification_failed": "验证失败。", "errors.node_not_found": "当前节点池未找到该节点。", "errors.internal_error": "发生内部错误。", "errors.unknown": "请求无法完成。", "errors.network": "网络错误，请重试。", "uptime.days": "{days}天 {hours}小时", "uptime.hours": "{hours}小时 {minutes}分钟", "uptime.minutes": "{minutes}分 {seconds}秒",
    },
    "zh-TW": {
      "page.gateway": "ConduitVPN · 閘道", "page.login": "ConduitVPN · 登入", "language.select": "選擇語言", "language.menu": "開啟語言選單", "theme.menu": "開啟主題選單", "theme.system": "主題：跟隨系統", "theme.dark": "主題：深色", "theme.light": "主題：淺色", "gateway.status": "閘道狀態", "action.refresh": "更新節點", "action.refreshTitle": "立即擷取並測試節點", "action.refreshing": "更新中…", "action.apply": "套用", "action.applying": "套用中…", "action.applied": "已套用", "action.failed": "請求失敗", "status.idle": "閒置", "status.fetching": "擷取中", "status.connecting": "連線中", "status.connected": "已連線", "status.drifting": "漂移中", "card.node": "目前節點", "card.egress": "隧道出口", "card.proxy": "代理連接埠", "card.uptime": "運行時間", "card.proxySub": "HTTP + SOCKS5 · 單一連接埠", "card.switching": "正在連線 {target}，成功後再從 {current} 切過去", "blacklist.count": "已封鎖 {count} 個節點", "blacklist.open": "管理黑名單", "route.section": "路由模式", "route.autoDetail": "智慧自動設定", "route.auto": "智慧", "route.country": "固定國家／地區", "route.fixed": "固定 IP", "route.none": "未選擇", "route.selectNode": "選擇節點…", "latency.section": "即時延遲", "latency.current": "目前 {last}ms · 峰值 {max}ms · 採樣 {count}", "latency.waiting": "等待採樣…", "latency.empty": "暫無資料", "nodes.section": "節點", "nodes.filter": "篩選…", "nodes.empty": "暫無節點 — 點擊右上角「更新節點」擷取", "nodes.latency": "延遲", "nodes.country": "國家／地區", "nodes.host": "主機", "nodes.ip": "IP", "nodes.protocol": "協議", "nodes.score": "分數", "nodes.ping": "Ping", "nodes.actions": "操作", "nodes.lock": "鎖定", "nodes.lockTitle": "鎖定此節點（固定 IP 模式）", "nodes.source": "來源", "nodes.attrs": "屬性", "nodes.postal": "郵編", "nodes.filterAll": "全部", "nodes.filterCountry": "國家", "nodes.filterSource": "來源", "nodes.filterAttr": "屬性", "nodes.sourceIsp": "家寬", "nodes.sourceHosting": "機房", "nodes.sourceBusiness": "企業", "nodes.sourceEducation": "教育", "nodes.attrVpn": "VPN", "nodes.attrProxy": "代理", "nodes.attrTor": "Tor", "nodes.attrRelay": "中繼", "nodes.attrHosting": "機房", "nodes.attrMobile": "移動", "nodes.attrAnycast": "Anycast", "nodes.attrAnonymous": "匿名", "nodes.attrSatellite": "衛星", "nodes.purityPending": "檢測中...", "nodes.purityError": "檢測失敗", "logs.section": "日誌", "logs.all": "全部", "logs.warn": "警告", "logs.error": "錯誤", "logs.follow": "跟隨", "logs.followTitle": "自動捲動", "logs.clear": "清除", "logs.empty": "暫無日誌", "blacklist.title": "黑名單管理", "blacklist.close": "關閉黑名單管理", "blacklist.test": "批次測試", "blacklist.testing": "測試中…", "blacklist.restore": "恢復可用節點", "blacklist.host": "主機", "blacklist.node": "節點", "blacklist.reason": "封鎖原因", "blacklist.time": "封鎖時間", "blacklist.result": "驗證結果", "blacklist.empty": "暫無黑名單節點", "blacklist.progressRunning": "驗證中 {completed} / {total}", "blacklist.progressDone": "已完成 {completed} / {total}", "blacklist.notTested": "尚未測試", "blacklist.nodeMissing": "目前節點集區中找不到", "blacklist.pending": "等待測試", "blacklist.running": "驗證中…", "blacklist.passed": "可用", "blacklist.failed": "不可用", "blacklist.skipped": "無法驗證", "blacklist.unknown": "未測試", "login.title": "管理後台", "login.subtitle": "請輸入您的管理帳號與安全密碼以繼續", "login.username": "使用者名稱", "login.password": "密碼", "login.submit": "登 入", "login.demoHint": "示範帳號：admin · 密碼：demo", "errors.unauthorized": "登入工作階段已過期，請重新登入。", "errors.method_not_allowed": "不允許此操作。", "errors.rate_limited": "嘗試次數過多，請稍後再試。", "errors.invalid_json": "請求資料無效。", "errors.auth_not_initialized": "驗證尚未設定。", "errors.login_failed": "登入失敗。", "errors.session_capacity": "工作階段數量已達上限。", "errors.route_invalid": "路由設定無效。", "errors.blacklist_test_running": "黑名單驗證正在進行。", "errors.too_many_log_streams": "日誌串流連線過多。", "errors.verification_failed": "驗證失敗。", "errors.node_not_found": "目前節點集區中找不到該節點。", "errors.internal_error": "發生內部錯誤。", "errors.unknown": "無法完成請求。", "errors.network": "網路錯誤，請重試。", "uptime.days": "{days}天 {hours}小時", "uptime.hours": "{hours}小時 {minutes}分鐘", "uptime.minutes": "{minutes}分 {seconds}秒",
    },
  };
  const sourceMessages = {
    en: {
      "sources.open": "Configure VPNGate mirrors", "sources.title": "VPNGate sources", "sources.subtitle": "All configured sources are fetched, deduplicated by IP, and merged with live historical nodes.", "sources.official": "Official source", "sources.mirrors": "Mirror URLs", "sources.authHint": "For HTTP Basic Auth, use https://<password>@host/... or https://<user>:<password>@host/... . Saved credentials are not shown again.", "sources.current": "Active sources", "sources.lastAttempt": "Last attempt", "sources.lastSuccess": "Last success", "sources.save": "Save and refresh", "sources.cancel": "Cancel", "sources.close": "Close source settings", "sources.placeholder": "https://<password>@mirror.example", "sources.noURL": "No valid HTTP(S) URL found.", "sources.saved": "Saved; refresh requested.", "sources.saveFailed": "Could not save sources.", "sources.refreshing": "Refreshing sources...", "sources.none": "No successful source yet", "sources.attempt": "{url}: {result}", "sources.ok": "OK", "sources.failed": "Failed", "sources.filtered": "Ignored {count} invalid item(s).",
    },
    "zh-CN": {
      "sources.open": "配置 VPNGate 镜像", "sources.title": "VPNGate 节点源", "sources.subtitle": "并发拉取所有节点源并按 IP 去重聚合，同时增量保留存活的历史节点。", "sources.official": "官方源", "sources.mirrors": "镜像地址", "sources.authHint": "需认证时可使用 https://<密码>@host/... 或 https://<用户名>:<密码>@host/...；保存后不会回显凭据。", "sources.current": "当前有效源", "sources.lastAttempt": "最近尝试", "sources.lastSuccess": "最近成功", "sources.save": "保存并刷新", "sources.cancel": "取消", "sources.close": "关闭节点源设置", "sources.placeholder": "https://<密码>@mirror.example", "sources.noURL": "未识别到有效的 HTTP(S) 地址。", "sources.saved": "已保存，已请求刷新。", "sources.saveFailed": "节点源保存失败。", "sources.refreshing": "正在刷新节点源…", "sources.none": "尚无成功来源", "sources.attempt": "{url}：{result}", "sources.ok": "成功", "sources.failed": "失败", "sources.filtered": "已忽略 {count} 个无效内容。",
    },
    "zh-TW": {
      "sources.open": "設定 VPNGate 鏡像", "sources.title": "VPNGate 節點來源", "sources.subtitle": "併發擷取所有節點來源並按 IP 去重彙整，同時增量保留存活的歷史節點。", "sources.official": "官方來源", "sources.mirrors": "鏡像網址", "sources.authHint": "需要驗證時可使用 https://<密碼>@host/... 或 https://<使用者名稱>:<密碼>@host/...；儲存後不會再次顯示憑據。", "sources.current": "目前有效來源", "sources.lastAttempt": "最近嘗試", "sources.lastSuccess": "最近成功", "sources.save": "儲存並刷新", "sources.cancel": "取消", "sources.close": "關閉節點來源設定", "sources.placeholder": "https://<密碼>@mirror.example", "sources.noURL": "找不到有效的 HTTP(S) 網址。", "sources.saved": "已儲存，已要求刷新。", "sources.saveFailed": "節點來源儲存失敗。", "sources.refreshing": "正在刷新節點來源…", "sources.none": "尚無成功來源", "sources.attempt": "{url}：{result}", "sources.ok": "成功", "sources.failed": "失敗", "sources.filtered": "已忽略 {count} 個無效內容。",
    },
  };
  Object.assign(messages.en, sourceMessages.en);
  Object.assign(messages["zh-CN"], sourceMessages["zh-CN"]);
  Object.assign(messages["zh-TW"], sourceMessages["zh-TW"]);
  const multiPortMessages = {
    en: {
      "action.close": "Close", "action.save": "Save", "action.saving": "Saving...", "action.edit": "Edit", "action.delete": "Delete", "action.share": "Share", "action.copy": "Copy", "action.copied": "Copied",
      "card.proxyMultiSub": "{active} active · {groups} route group(s)",
      "inbounds.section": "Proxy ports", "inbounds.add": "Add port", "inbounds.createTitle": "New proxy port", "inbounds.editTitle": "Edit proxy port",
      "inbounds.subtitle": "Bind a protocol port to any route group. Leave UUID or password empty to auto-generate.",
      "inbounds.name": "Name", "inbounds.protocol": "Protocol", "inbounds.listen": "Address", "inbounds.group": "Route group", "inbounds.status": "Status", "inbounds.enabled": "Switch",
      "inbounds.empty": "No proxy ports configured yet. Click Add port to create one.",
      "inbounds.summary": "{active} / {total} listening",
      "inbounds.fieldName": "Name", "inbounds.namePlaceholder": "JP VLESS", "inbounds.fieldListen": "Listen address", "inbounds.fieldPort": "Port",
      "inbounds.enabledLabel": "Start listening immediately", "inbounds.mixedPassHint": "Required (16+ chars) for 0.0.0.0",
      "inbounds.fieldTransport": "Transport", "inbounds.tlsLabel": "Enable TLS encryption", "inbounds.tlsRequired": "TLS is required for VLESS",
      "inbounds.fieldWSPath": "WebSocket path", "inbounds.fieldWSHost": "WebSocket Host (optional)",
      "inbounds.autoGenHint": "Leave empty to auto-generate", "inbounds.autoGenPassHint": "Leave empty to auto-generate (16+ chars)",
      "inbounds.fieldObfs": "Salamander obfs password (optional)", "inbounds.fieldSNI": "TLS SNI / Server name",
      "inbounds.fieldCert": "Custom TLS cert path (optional)", "inbounds.fieldKey": "Custom TLS key path (optional)", "inbounds.selfSignedHint": "Auto self-signed when empty",
      "inbounds.statusListening": "Listening", "inbounds.statusStopped": "Stopped", "inbounds.statusError": "Error",
      "inbounds.confirmDelete": "Delete proxy port \"{name}\" ({port})?",
      "proto.mixed": "HTTP + SOCKS5 (Mixed)", "proto.vless": "VLESS (TLS / WS)", "proto.vmess": "VMess (TCP / WS)", "proto.hysteria2": "Hysteria2 (UDP)",
      "proto.shortMixed": "HTTP+SOCKS5", "proto.shortVLESS": "VLESS", "proto.shortVMess": "VMess", "proto.shortHysteria2": "HY2",
      "groups.section": "Route groups", "groups.add": "Add route group", "groups.createTitle": "New route group", "groups.editTitle": "Edit route group",
      "groups.subtitle": "Each route group runs its own VPN tunnel and can be shared by multiple proxy ports.",
      "groups.name": "Group", "groups.policy": "Routing policy", "groups.state": "Tunnel state", "groups.node": "Active node", "groups.ports": "Bound ports", "groups.enabled": "Switch",
      "groups.defaultBadge": "Default", "groups.summary": "{active} / {total} active", "groups.empty": "No route groups configured.",
      "groups.fieldName": "Name", "groups.namePlaceholder": "Japan", "groups.fieldID": "ID (optional)", "groups.fieldMode": "Routing mode",
      "groups.enabledLabel": "Enable this route group tunnel", "groups.fieldCountry": "Country / region codes (comma-separated)", "groups.fieldNode": "Locked node",
      "groups.protectedHint": "Default route group cannot be deleted", "groups.inUseHint": "Unbind all proxy ports before deleting",
      "groups.confirmDelete": "Delete route group \"{name}\"?", "groups.disabled": "Disabled",
      "share.title": "Client connection & share links", "share.hostLabel": "Public server host / domain", "share.updateHost": "Update links",
      "share.copied": "Copied to clipboard", "share.copyFailed": "Copy failed; select and copy manually",
      "share.metaProtocol": "Protocol", "share.metaGroup": "Route group", "share.metaUUID": "UUID", "share.metaPassword": "Password", "share.metaUser": "Username", "share.metaTransport": "Transport", "share.metaSNI": "SNI", "share.metaObfs": "Salamander Obfs",
      "errors.route_group_not_found": "Route group not found.", "errors.route_group_exists": "Route group ID already exists.",
      "errors.route_group_in_use": "Route group is still bound to proxy ports.", "errors.route_group_protected": "Default route group cannot be deleted.",
      "errors.route_group_limit": "Route group limit reached.", "errors.route_group_invalid": "Invalid route group settings.",
      "errors.inbound_not_found": "Proxy port not found.", "errors.inbound_exists": "Proxy port ID already exists.",
      "errors.port_conflict": "Port conflicts with another listener or Web UI.", "errors.inbound_limit": "Proxy port limit reached.",
      "errors.inbound_invalid": "Invalid proxy port configuration.", "errors.inbounds_unavailable": "Inbound manager is unavailable.",
      "errors.invalid_host": "Invalid public host or domain.",
      "errors.sources_invalid": "Invalid VPNGate mirror source list.", "errors.sources_too_large": "Mirror source list exceeds the size or count limit.",
      "tabs.nav": "Workspace views", "tabs.gateway": "Routes & Ports", "tabs.nodes": "Nodes & Latency", "tabs.logs": "Logs",
      "card.inspectGroup": "Inspect route group", "route.quickTarget": "Quick routing",
      "nodes.lockTarget": "Lock to", "nodes.lockedToGroup": "Locked {host} to route group \"{group}\"",
      "form.advanced": "Advanced options", "form.idHint": "Lowercase letters, digits, and hyphens only (auto-generated when empty).",
      "form.idPatternErr": "ID must start with a lowercase letter or digit and contain only lowercase letters, digits, or hyphens.",
      "form.countryRequired": "Select or enter at least one country / region code.",
      "form.nodeRequired": "Select a node to lock.",
      "form.discardTitle": "Discard unsaved changes?", "form.discardBody": "Your edits in this form have not been saved yet.", "form.discardBtn": "Discard",
      "confirm.title": "Confirm action",
      "action.generate": "Generate", "action.retry": "Retry",
      "action.refreshStarted": "Background node refresh started.", "action.refreshFailed": "Failed to trigger node refresh.",
      "action.toggleLabel": "Toggle {name}", "action.editLabel": "Edit {name}", "action.deleteLabel": "Delete {name}",
      "action.shareLabel": "Share {name}", "action.lockLabel": "Lock node {host}",
      "inbounds.quickAddGroup": "+ New group", "inbounds.portConflictHint": "Port {port} ({net}) is already used by \"{other}\".",
      "inbounds.uiPortConflictHint": "Port {port} is reserved by the Web UI.",
      "inbounds.mixedPassWarn": "Non-loopback mixed listener requires username and password (16+ chars, currently {len}).",
      "inbounds.credEmptyHint": "Leaving UUID or password empty on save generates a new random value.",
      "inbounds.tunnelDisconnected": "Tunnel not connected", "inbounds.groupDisabled": "Route group disabled",
      "inbounds.hostSingboxNote": "Host mode requires sing-box installed in PATH for VLESS, VMess, or Hysteria2.",
      "inbounds.hy2UdpNote": "Ensure UDP port {port} is mapped and reachable through Docker / firewall.",
      "inbounds.deleteWarning": "Deleting proxy port \"{name}\" ({addr}) will immediately disconnect active clients and remove its credentials.",
      "inbounds.enabledToast": "Proxy port \"{name}\" enabled.", "inbounds.disabledToast": "Proxy port \"{name}\" disabled.",
      "inbounds.createdToast": "Proxy port \"{name}\" created.", "inbounds.updatedToast": "Proxy port \"{name}\" updated.",
      "inbounds.deletedToast": "Proxy port \"{name}\" deleted.", "inbounds.loadFailed": "Failed to load proxy port details.",
      "groups.defaultName": "Default", "groups.inUseShort": "In use", "groups.protectedShort": "Default",
      "groups.deleteWarning": "Deleting route group \"{name}\" stops its tunnel and removes its routing policy.",
      "groups.enabledToast": "Route group \"{name}\" enabled.", "groups.disabledToast": "Route group \"{name}\" disabled.",
      "groups.createdToast": "Route group \"{name}\" created.", "groups.updatedToast": "Route group \"{name}\" updated.",
      "groups.deletedToast": "Route group \"{name}\" deleted.",
      "share.loading": "Loading connection details…", "share.loadFailed": "Failed to load connection details.",
      "share.updated": "Links updated for {host}.",
      "share.loopbackWarn": "Current host is a local loopback address. Replace it with your server's public IP or domain before importing on another device.",
      "share.listenLoopbackWarn": "This proxy port only listens on a local loopback address ({addr}). External devices cannot reach it until you change Access Scope to Public (0.0.0.0).",
      "conn.expired": "Session expired. Please sign in again to continue managing the gateway.",
      "conn.relogin": "Sign in again",
      "conn.offline": "Connection to gateway lost. Attempting to reconnect…",
      "status.offline": "OFFLINE", "status.degraded": "DEGRADED",
      "blacklist.manageBtn": "Manage", "blacklist.testFailed": "Failed to start blacklist verification.",
      "blacklist.restoreFailed": "Failed to restore nodes from blacklist.", "blacklist.restoredToast": "Restored {count} available node(s).",
      "nodes.clearFilters": "Clear filters", "nodes.latencyHelp": "Gateway-measured TCP/TLS latency", "nodes.pingHelp": "VPNGate-reported ICMP ping",
      "nodes.filterCountries": "Filter countries…", "nodes.filterNodes": "Filter nodes…",
      "logs.searchPlaceholder": "Search logs…",
      "inbounds.accessScope": "Access scope", "inbounds.scopeLocal": "Local only (127.0.0.1)", "inbounds.scopePublic": "Public / LAN (0.0.0.0)", "inbounds.scopeCustom": "Custom address",
      "inbounds.passRotateHint": "Leaving password empty on save generates a new random password and disconnects existing clients.",
      "inbounds.copyPrimary": "Copy URI", "inbounds.copyPrimaryLabel": "Copy connection URI for {name}",
      "inbounds.copyMixedToast": "Copied {scheme} proxy URI to clipboard.",
      "inbounds.mixedSubtitle": "Non-loopback HTTP+SOCKS5 requires a username and a password of at least 16 characters.",
      "inbounds.mixedAuthRequired": "Username and 16+ char password are required for non-loopback HTTP+SOCKS5.",
      "action.dismiss": "Dismiss notification", "action.undo": "Undo", "action.reset": "Reset",
      "action.undone": "Change reverted.",
      "action.undoExpired": "Policy was updated again; undo is no longer valid.",
      "nodes.allCountries": "All countries", "nodes.allSources": "All sources", "nodes.allAttrs": "All attributes",
      "nodes.sortLabel": "Sort nodes",
      "share.qrLabel": "QR code for {scheme}", "share.selfSignedNote": "Using auto-generated self-signed TLS certificate; allowInsecure is included in the share link where supported.",
      "share.uriInputLabel": "{scheme} connection URI",
      "blacklist.loadFailed": "Failed to load blacklist entries.",
      "nodes.currentBadge": "Active", "nodes.lockedBadge": "Locked", "nodes.unlock": "Unlock",
      "nodes.unlockLabel": "Unlock node {host} and return to smart routing",
      "nodes.noCountryMatch": "No matching countries or regions.",
      "groups.selectGroupLabel": "Inspect route group {name}", "groups.activeBadge": "Viewing",
      "inbounds.copyDisabledHint": "Configure a public host & active listener in Share before copying.",
      "share.qrTooLong": "URI exceeds QR capacity; please copy the link below instead.",
      "share.qrUnavailable": "Replace loopback address with a public host before scanning this QR code.",
      "logs.clearedToast": "Log view cleared.", "logs.reload": "Reload",
      "sources.loadFailed": "Failed to load source status.",
      "status.degradedTip": "Gateway degraded: {detail}. Click to inspect.",
      "status.healthyTip": "Gateway status: {state} ({active}/{total} ports listening).",
      "status.pillAria": "Gateway status: {state}. Click to view routes and ports.",
      "sources.short": "Sources",
      "share.hostStaleNote": "Host changed. Click \"Update links\" to regenerate the QR code and URIs.",
      "nodes.filterEmpty": "No nodes match the current filters.",
      "logs.filterEmpty": "No logs match the current filters.",
      "logs.clearFilters": "Clear filters",
      "loading.state": "Loading…",
      "proto.guideMixed": "Best for local browsers, terminals, and apps supporting HTTP or SOCKS5.",
      "proto.guideVLESS": "Recommended for cross-device clients over TLS / WebSocket.",
      "proto.guideVMess": "Compatible with legacy V2Ray / VMess clients (TCP or WebSocket).",
      "proto.guideHysteria2": "UDP-based protocol suited for high-latency or lossy networks.",
      "latency.windowStart": "-2m", "latency.now": "Now",
      "shortcuts.hint": "Shortcuts: Alt+1/2/3 tabs · Alt+R refresh · / search",
    },
    "zh-CN": {
      "action.close": "关闭", "action.save": "保存", "action.saving": "保存中…", "action.edit": "编辑", "action.delete": "删除", "action.share": "分享", "action.copy": "复制", "action.copied": "已复制",
      "card.proxyMultiSub": "{active} 个监听中 · {groups} 个路由组",
      "inbounds.section": "代理端口", "inbounds.add": "新增端口", "inbounds.createTitle": "新建代理端口", "inbounds.editTitle": "编辑代理端口",
      "inbounds.subtitle": "将多协议代理端口绑定到任意路由组；UUID 或密码留空时自动生成。",
      "inbounds.name": "名称", "inbounds.protocol": "协议", "inbounds.listen": "监听地址", "inbounds.group": "绑定路由组", "inbounds.status": "状态", "inbounds.enabled": "开关",
      "inbounds.empty": "暂无代理端口，点击右上角“新增端口”创建。",
      "inbounds.summary": "{active} / {total} 监听中",
      "inbounds.fieldName": "名称", "inbounds.namePlaceholder": "日本 VLESS", "inbounds.fieldListen": "监听地址", "inbounds.fieldPort": "端口",
      "inbounds.enabledLabel": "保存后立即开启监听", "inbounds.mixedPassHint": "监听 0.0.0.0 时必填（≥16 位）",
      "inbounds.fieldTransport": "传输协议", "inbounds.tlsLabel": "开启 TLS 加密", "inbounds.tlsRequired": "VLESS 必须启用 TLS",
      "inbounds.fieldWSPath": "WebSocket 路径", "inbounds.fieldWSHost": "WebSocket Host（可选）",
      "inbounds.autoGenHint": "留空自动生成 UUID", "inbounds.autoGenPassHint": "留空自动生成强密码（≥16 位）",
      "inbounds.fieldObfs": "Salamander 混淆密码（可选）", "inbounds.fieldSNI": "TLS SNI / 域名",
      "inbounds.fieldCert": "自定义证书路径（可选）", "inbounds.fieldKey": "自定义私钥路径（可选）", "inbounds.selfSignedHint": "留空自动生成自签证书",
      "inbounds.statusListening": "监听中", "inbounds.statusStopped": "已停用", "inbounds.statusError": "异常",
      "inbounds.confirmDelete": "确定删除代理端口“{name}”（{port}）吗？",
      "proto.mixed": "HTTP + SOCKS5（双协议）", "proto.vless": "VLESS（TLS / WS）", "proto.vmess": "VMess（TCP / WS）", "proto.hysteria2": "Hysteria2（UDP）",
      "proto.shortMixed": "HTTP+SOCKS5", "proto.shortVLESS": "VLESS", "proto.shortVMess": "VMess", "proto.shortHysteria2": "HY2",
      "groups.section": "路由组", "groups.add": "新增路由组", "groups.createTitle": "新建路由组", "groups.editTitle": "编辑路由组",
      "groups.subtitle": "每个路由组运行独立 VPN 隧道，可被多个代理端口共享复用。",
      "groups.name": "路由组", "groups.policy": "路由策略", "groups.state": "隧道状态", "groups.node": "当前出口节点", "groups.ports": "绑定端口", "groups.enabled": "开关",
      "groups.defaultBadge": "默认", "groups.summary": "{active} / {total} 已启用", "groups.empty": "暂无路由组。",
      "groups.fieldName": "名称", "groups.namePlaceholder": "日本节点", "groups.fieldID": "标识 ID（可选）", "groups.fieldMode": "路由模式",
      "groups.enabledLabel": "启用此路由组隧道", "groups.fieldCountry": "国家 / 地区代码（逗号分隔）", "groups.fieldNode": "锁定节点",
      "groups.protectedHint": "默认路由组不可删除", "groups.inUseHint": "请先解绑或删除关联的代理端口",
      "groups.confirmDelete": "确定删除路由组“{name}”吗？", "groups.disabled": "已停用",
      "share.title": "客户端连接与分享链接", "share.hostLabel": "对外服务器 IP / 域名", "share.updateHost": "刷新链接",
      "share.copied": "已复制到剪贴板", "share.copyFailed": "复制失败，请手动选中复制",
      "share.metaProtocol": "协议", "share.metaGroup": "路由组", "share.metaUUID": "UUID", "share.metaPassword": "密码", "share.metaUser": "用户名", "share.metaTransport": "传输", "share.metaSNI": "SNI", "share.metaObfs": "混淆密码",
      "errors.route_group_not_found": "未找到该路由组。", "errors.route_group_exists": "路由组 ID 已存在。",
      "errors.route_group_in_use": "该路由组仍被代理端口绑定，无法删除。", "errors.route_group_protected": "默认路由组不可删除。",
      "errors.route_group_limit": "路由组数量已达上限。", "errors.route_group_invalid": "路由组配置无效。",
      "errors.inbound_not_found": "未找到该代理端口。", "errors.inbound_exists": "代理端口 ID 已存在。",
      "errors.port_conflict": "端口与其他入站或管理端口冲突。", "errors.inbound_limit": "代理端口数量已达上限。",
      "errors.inbound_invalid": "代理端口配置无效。", "errors.inbounds_unavailable": "入站管理服务不可用。",
      "errors.invalid_host": "对外主机或域名格式无效。",
      "errors.sources_invalid": "VPNGate 镜像源配置无效。", "errors.sources_too_large": "镜像源文本或数量超过上限。",
      "tabs.nav": "工作区视图", "tabs.gateway": "入口与路由", "tabs.nodes": "节点与延迟", "tabs.logs": "日志",
      "card.inspectGroup": "查看路由组", "route.quickTarget": "快捷切换",
      "nodes.lockTarget": "锁定至", "nodes.lockedToGroup": "已将节点 {host} 锁定到路由组“{group}”",
      "form.advanced": "高级配置", "form.idHint": "仅限小写字母、数字和连字符（留空自动生成）。",
      "form.idPatternErr": "标识 ID 需以小写字母或数字开头，且仅包含小写字母、数字或连字符。",
      "form.countryRequired": "请至少选择或输入一个国家 / 地区代码。",
      "form.nodeRequired": "请选择一个要锁定的节点。",
      "form.discardTitle": "放弃未保存的修改？", "form.discardBody": "当前表单中有尚未保存的改动，关闭后将会丢失。", "form.discardBtn": "放弃修改",
      "confirm.title": "确认操作",
      "action.generate": "随机生成", "action.retry": "重试",
      "action.refreshStarted": "已触发后台拉取并测速节点。", "action.refreshFailed": "触发节点刷新失败。",
      "action.toggleLabel": "启停 {name}", "action.editLabel": "编辑 {name}", "action.deleteLabel": "删除 {name}",
      "action.shareLabel": "分享 {name}", "action.lockLabel": "锁定节点 {host}",
      "inbounds.quickAddGroup": "+ 新建组", "inbounds.portConflictHint": "端口 {port}（{net}）已被“{other}”占用。",
      "inbounds.uiPortConflictHint": "端口 {port} 已被 Web 管理后台占用。",
      "inbounds.mixedPassWarn": "监听非本机地址时必须填写用户名与至少 16 位密码（当前 {len} 位）。",
      "inbounds.credEmptyHint": "保存时留空 UUID 或密码会重新生成随机凭据。",
      "inbounds.tunnelDisconnected": "上游隧道未连接", "inbounds.groupDisabled": "绑定路由组已停用",
      "inbounds.hostSingboxNote": "host 模式下启用 VLESS / VMess / Hysteria2 需宿主机 PATH 中已安装 sing-box。",
      "inbounds.hy2UdpNote": "请确认 Docker 或防火墙已放行对应 UDP 端口 {port}。",
      "inbounds.deleteWarning": "删除代理端口“{name}”（{addr}）后，现有客户端连接将立即断开且凭据无法恢复。",
      "inbounds.enabledToast": "代理端口“{name}”已开启监听。", "inbounds.disabledToast": "代理端口“{name}”已停用。",
      "inbounds.createdToast": "代理端口“{name}”已创建。", "inbounds.updatedToast": "代理端口“{name}”已更新。",
      "inbounds.deletedToast": "代理端口“{name}”已删除。", "inbounds.loadFailed": "加载代理端口详情失败。",
      "groups.defaultName": "默认", "groups.inUseShort": "已绑定", "groups.protectedShort": "默认组",
      "groups.deleteWarning": "删除路由组“{name}”将停止其对应 VPN 隧道并清除路由策略。",
      "groups.enabledToast": "路由组“{name}”已启用。", "groups.disabledToast": "路由组“{name}”已停用。",
      "groups.createdToast": "路由组“{name}”已创建。", "groups.updatedToast": "路由组“{name}”已更新。",
      "groups.deletedToast": "路由组“{name}”已删除。",
      "share.loading": "正在加载连接配置…", "share.loadFailed": "加载连接配置失败，请重试。",
      "share.updated": "已按主机 {host} 更新分享链接。",
      "share.loopbackWarn": "当前主机为本机回环地址，手机或其他外部设备无法直接连接，请填写服务器公网 IP 或域名。",
      "share.listenLoopbackWarn": "该端口仅监听本机回环地址（{addr}），外部设备无法访问；如需远程连接，请先在编辑中将访问范围改为“对外监听 (0.0.0.0)”。",
      "conn.expired": "登录会话已过期，请重新登录以继续管理网关。",
      "conn.relogin": "重新登录",
      "conn.offline": "与网关连接已断开，正在尝试自动重连…",
      "status.offline": "已离线", "status.degraded": "部分异常",
      "blacklist.manageBtn": "管理", "blacklist.testFailed": "启动黑名单批量验证失败。",
      "blacklist.restoreFailed": "恢复黑名单节点失败。", "blacklist.restoredToast": "已恢复 {count} 个可用节点。",
      "nodes.clearFilters": "清空筛选", "nodes.latencyHelp": "网关实测连接延迟", "nodes.pingHelp": "VPNGate 上报 ICMP 延迟",
      "nodes.filterCountries": "筛选国家 / 地区…", "nodes.filterNodes": "筛选节点…",
      "logs.searchPlaceholder": "搜索日志关键词…",
      "inbounds.accessScope": "访问范围", "inbounds.scopeLocal": "仅本机访问 (127.0.0.1)", "inbounds.scopePublic": "对外 / 局域网监听 (0.0.0.0)", "inbounds.scopeCustom": "自定义监听地址",
      "inbounds.passRotateHint": "编辑时留空密码保存会生成新随机密码，导致现有客户端需要重新导入。",
      "inbounds.copyPrimary": "复制链接", "inbounds.copyPrimaryLabel": "复制 {name} 的连接链接",
      "inbounds.copyMixedToast": "已复制 {scheme} 代理链接到剪贴板。",
      "inbounds.mixedSubtitle": "对外监听 HTTP+SOCKS5 时必须设置用户名和至少 16 位密码。",
      "inbounds.mixedAuthRequired": "对外监听 HTTP+SOCKS5 必须填写用户名及至少 16 位密码。",
      "action.dismiss": "关闭提示", "action.undo": "撤销", "action.reset": "重置",
      "action.undone": "已撤销刚才的变更。",
      "action.undoExpired": "策略已有新变更，该撤销已失效。",
      "nodes.allCountries": "全部国家", "nodes.allSources": "全部来源", "nodes.allAttrs": "全部属性",
      "nodes.sortLabel": "节点排序",
      "share.qrLabel": "{scheme} 连接二维码", "share.selfSignedNote": "当前使用自动生成的自签 TLS 证书；分享链接已按协议附带跳过证书校验参数。",
      "share.uriInputLabel": "{scheme} 连接链接",
      "blacklist.loadFailed": "加载黑名单失败，请重试。",
      "nodes.currentBadge": "当前出口", "nodes.lockedBadge": "已锁定", "nodes.unlock": "解锁",
      "nodes.unlockLabel": "解锁节点 {host} 并切回智能路由",
      "nodes.noCountryMatch": "无匹配的国家 / 地区。",
      "groups.selectGroupLabel": "查看路由组 {name}", "groups.activeBadge": "当前查看",
      "inbounds.copyDisabledHint": "端口未监听或当前为回环地址，请点“分享”配置公网主机。",
      "share.qrTooLong": "链接超过二维码容量，请直接复制下方链接。",
      "share.qrUnavailable": "当前为本机回环地址，请先填写公网主机并刷新后再扫码。",
      "logs.clearedToast": "已清空当前日志视图。", "logs.reload": "重新加载",
      "sources.loadFailed": "加载节点源状态失败。",
      "status.degradedTip": "部分状态异常：{detail}（点击查看）",
      "status.healthyTip": "网关状态：{state}（{active}/{total} 个代理端口监听中）。",
      "status.pillAria": "网关状态：{state}，点击查看入口与路由。",
      "sources.short": "节点源",
      "share.hostStaleNote": "主机地址已修改，请点击“刷新链接”重新生成二维码与连接地址。",
      "nodes.filterEmpty": "当前筛选条件下无匹配节点。",
      "logs.filterEmpty": "当前筛选条件下无匹配日志。",
      "logs.clearFilters": "清空筛选",
      "loading.state": "正在加载…",
      "proto.guideMixed": "适合本机浏览器、终端与支持 HTTP/SOCKS5 的桌面应用。",
      "proto.guideVLESS": "推荐用于跨设备客户端，支持 TLS 与 WebSocket 传输。",
      "proto.guideVMess": "兼容传统 V2Ray / VMess 客户端（支持 TCP 或 WebSocket）。",
      "proto.guideHysteria2": "基于 UDP 的高速协议，适合高延迟或高丢包网络。",
      "latency.windowStart": "2分钟前", "latency.now": "现在",
      "shortcuts.hint": "快捷键：Alt+1/2/3 切视图 · Alt+R 刷新 · / 搜索",
    },
    "zh-TW": {
      "action.close": "關閉", "action.save": "儲存", "action.saving": "儲存中…", "action.edit": "編輯", "action.delete": "刪除", "action.share": "分享", "action.copy": "複製", "action.copied": "已複製",
      "card.proxyMultiSub": "{active} 個監聽中 · {groups} 個路由組",
      "inbounds.section": "代理連接埠", "inbounds.add": "新增連接埠", "inbounds.createTitle": "新建代理連接埠", "inbounds.editTitle": "編輯代理連接埠",
      "inbounds.subtitle": "將多協議代理連接埠綁定到任意路由組；UUID 或密碼留空時自動產生。",
      "inbounds.name": "名稱", "inbounds.protocol": "協議", "inbounds.listen": "監聽位址", "inbounds.group": "綁定路由組", "inbounds.status": "狀態", "inbounds.enabled": "開關",
      "inbounds.empty": "暫無代理連接埠，點擊右上角「新增連接埠」建立。",
      "inbounds.summary": "{active} / {total} 監聽中",
      "inbounds.fieldName": "名稱", "inbounds.namePlaceholder": "日本 VLESS", "inbounds.fieldListen": "監聽位址", "inbounds.fieldPort": "連接埠",
      "inbounds.enabledLabel": "儲存後立即開啟監聽", "inbounds.mixedPassHint": "監聽 0.0.0.0 時必填（≥16 字元）",
      "inbounds.fieldTransport": "傳輸協議", "inbounds.tlsLabel": "開啟 TLS 加密", "inbounds.tlsRequired": "VLESS 必須啟用 TLS",
      "inbounds.fieldWSPath": "WebSocket 路徑", "inbounds.fieldWSHost": "WebSocket Host（可選）",
      "inbounds.autoGenHint": "留空自動產生 UUID", "inbounds.autoGenPassHint": "留空自動產生強密碼（≥16 字元）",
      "inbounds.fieldObfs": "Salamander 混淆密碼（可選）", "inbounds.fieldSNI": "TLS SNI / 網域",
      "inbounds.fieldCert": "自訂憑證路徑（可選）", "inbounds.fieldKey": "自訂私鑰路徑（可選）", "inbounds.selfSignedHint": "留空自動產生自簽憑證",
      "inbounds.statusListening": "監聽中", "inbounds.statusStopped": "已停用", "inbounds.statusError": "異常",
      "inbounds.confirmDelete": "確定刪除代理連接埠「{name}」（{port}）嗎？",
      "proto.mixed": "HTTP + SOCKS5（雙協議）", "proto.vless": "VLESS（TLS / WS）", "proto.vmess": "VMess（TCP / WS）", "proto.hysteria2": "Hysteria2（UDP）",
      "proto.shortMixed": "HTTP+SOCKS5", "proto.shortVLESS": "VLESS", "proto.shortVMess": "VMess", "proto.shortHysteria2": "HY2",
      "groups.section": "路由組", "groups.add": "新增路由組", "groups.createTitle": "新建路由組", "groups.editTitle": "編輯路由組",
      "groups.subtitle": "每個路由組執行獨立 VPN 隧道，可由多個代理連接埠共享複用。",
      "groups.name": "路由組", "groups.policy": "路由策略", "groups.state": "隧道狀態", "groups.node": "目前出口節點", "groups.ports": "綁定連接埠", "groups.enabled": "開關",
      "groups.defaultBadge": "預設", "groups.summary": "{active} / {total} 已啟用", "groups.empty": "暫無路由組。",
      "groups.fieldName": "名稱", "groups.namePlaceholder": "日本節點", "groups.fieldID": "識別 ID（可選）", "groups.fieldMode": "路由模式",
      "groups.enabledLabel": "啟用此路由組隧道", "groups.fieldCountry": "國家 / 地區代碼（逗號分隔）", "groups.fieldNode": "鎖定節點",
      "groups.protectedHint": "預設路由組不可刪除", "groups.inUseHint": "請先解除或刪除關聯的代理連接埠",
      "groups.confirmDelete": "確定刪除路由組「{name}」嗎？", "groups.disabled": "已停用",
      "share.title": "用戶端連線與分享連結", "share.hostLabel": "對外伺服器 IP / 網域", "share.updateHost": "重新整理連結",
      "share.copied": "已複製到剪貼簿", "share.copyFailed": "複製失敗，請手動選取複製",
      "share.metaProtocol": "協議", "share.metaGroup": "路由組", "share.metaUUID": "UUID", "share.metaPassword": "密碼", "share.metaUser": "使用者名稱", "share.metaTransport": "傳輸", "share.metaSNI": "SNI", "share.metaObfs": "混淆密碼",
      "errors.route_group_not_found": "找不到該路由組。", "errors.route_group_exists": "路由組 ID 已存在。",
      "errors.route_group_in_use": "該路由組仍被代理連接埠綁定，無法刪除。", "errors.route_group_protected": "預設路由組不可刪除。",
      "errors.route_group_limit": "路由組數量已達上限。", "errors.route_group_invalid": "路由組設定無效。",
      "errors.inbound_not_found": "找不到該代理連接埠。", "errors.inbound_exists": "代理連接埠 ID 已存在。",
      "errors.port_conflict": "連接埠與其他入站或管理連接埠衝突。", "errors.inbound_limit": "代理連接埠數量已達上限。",
      "errors.inbound_invalid": "代理連接埠設定無效。", "errors.inbounds_unavailable": "入站管理服務不可用。",
      "errors.invalid_host": "對外主機或網域格式無效。",
      "errors.sources_invalid": "VPNGate 鏡像源設定無效。", "errors.sources_too_large": "鏡像源文字或數量超過上限。",
      "tabs.nav": "工作區檢視", "tabs.gateway": "入口與路由", "tabs.nodes": "節點與延遲", "tabs.logs": "日誌",
      "card.inspectGroup": "檢視路由組", "route.quickTarget": "快速切換",
      "nodes.lockTarget": "鎖定至", "nodes.lockedToGroup": "已將節點 {host} 鎖定到路由組「{group}」",
      "form.advanced": "進階設定", "form.idHint": "僅限小寫字母、數字與連字號（留空自動產生）。",
      "form.idPatternErr": "識別 ID 需以小寫字母或數字開頭，且僅包含小寫字母、數字或連字號。",
      "form.countryRequired": "請至少選取或輸入一個國家 / 地區代碼。",
      "form.nodeRequired": "請選取一個要鎖定的節點。",
      "form.discardTitle": "放棄未儲存的修改？", "form.discardBody": "目前表單中有尚未儲存的改動，關閉後將會遺失。", "form.discardBtn": "放棄修改",
      "confirm.title": "確認操作",
      "action.generate": "隨機產生", "action.retry": "重試",
      "action.refreshStarted": "已觸發背景拉取並測速節點。", "action.refreshFailed": "觸發節點重新整理失敗。",
      "action.toggleLabel": "啟停 {name}", "action.editLabel": "編輯 {name}", "action.deleteLabel": "刪除 {name}",
      "action.shareLabel": "分享 {name}", "action.lockLabel": "鎖定節點 {host}",
      "inbounds.quickAddGroup": "+ 新增組", "inbounds.portConflictHint": "連接埠 {port}（{net}）已被「{other}」佔用。",
      "inbounds.uiPortConflictHint": "連接埠 {port} 已被 Web 管理後台佔用。",
      "inbounds.mixedPassWarn": "監聽非本機位址時必須填寫使用者名稱與至少 16 位密碼（目前 {len} 位）。",
      "inbounds.credEmptyHint": "儲存時留空 UUID 或密碼會重新產生隨機憑證。",
      "inbounds.tunnelDisconnected": "上游隧道未連線", "inbounds.groupDisabled": "綁定路由組已停用",
      "inbounds.hostSingboxNote": "host 模式下啟用 VLESS / VMess / Hysteria2 需宿主持續提供 PATH 中的 sing-box。",
      "inbounds.hy2UdpNote": "請確認 Docker 或防火牆已放行對應 UDP 連接埠 {port}。",
      "inbounds.deleteWarning": "刪除代理連接埠「{name}」（{addr}）後，現有用戶端連線將立即中斷且憑證無法復原。",
      "inbounds.enabledToast": "代理連接埠「{name}」已開啟監聽。", "inbounds.disabledToast": "代理連接埠「{name}」已停用。",
      "inbounds.createdToast": "代理連接埠「{name}」已建立。", "inbounds.updatedToast": "代理連接埠「{name}」已更新。",
      "inbounds.deletedToast": "代理連接埠「{name}」已刪除。", "inbounds.loadFailed": "載入代理連接埠詳情失敗。",
      "groups.defaultName": "預設", "groups.inUseShort": "已綁定", "groups.protectedShort": "預設組",
      "groups.deleteWarning": "刪除路由組「{name}」將停止其對應 VPN 隧道並清除路由策略。",
      "groups.enabledToast": "路由組「{name}」已啟用。", "groups.disabledToast": "路由組「{name}」已停用。",
      "groups.createdToast": "路由組「{name}」已建立。", "groups.updatedToast": "路由組「{name}」已更新。",
      "groups.deletedToast": "路由組「{name}」已刪除。",
      "share.loading": "正在載入連線設定…", "share.loadFailed": "載入連線設定失敗，請重試。",
      "share.updated": "已依主機 {host} 更新分享連結。",
      "share.loopbackWarn": "目前主機為本機迴環位址，手機或其他外部裝置無法直接連線，請填寫伺服器公網 IP 或網域。",
      "share.listenLoopbackWarn": "此連接埠僅監聽本機迴環位址（{addr}），外部裝置無法存取；如需遠端連線，請先在編輯中將存取範圍改為「對外監聽 (0.0.0.0)」。",
      "conn.expired": "登入工作階段已過期，請重新登入以繼續管理閘道。",
      "conn.relogin": "重新登入",
      "conn.offline": "與閘道連線已中斷，正在嘗試自動重連…",
      "status.offline": "已離線", "status.degraded": "部分異常",
      "blacklist.manageBtn": "管理", "blacklist.testFailed": "啟動黑名單批次驗證失敗。",
      "blacklist.restoreFailed": "復原黑名單節點失敗。", "blacklist.restoredToast": "已復原 {count} 個可用節點。",
      "nodes.clearFilters": "清除篩選", "nodes.latencyHelp": "閘道實測連線延遲", "nodes.pingHelp": "VPNGate 回報 ICMP 延遲",
      "nodes.filterCountries": "篩選國家 / 地區…", "nodes.filterNodes": "篩選節點…",
      "logs.searchPlaceholder": "搜尋日誌關鍵字…",
      "inbounds.accessScope": "存取範圍", "inbounds.scopeLocal": "僅本機存取 (127.0.0.1)", "inbounds.scopePublic": "對外 / 區網監聽 (0.0.0.0)", "inbounds.scopeCustom": "自訂監聽位址",
      "inbounds.passRotateHint": "編輯時留空密碼儲存會產生新隨機密碼，導致現有用戶端需重新匯入。",
      "inbounds.copyPrimary": "複製連結", "inbounds.copyPrimaryLabel": "複製 {name} 的連線連結",
      "inbounds.copyMixedToast": "已複製 {scheme} 代理連結到剪貼簿。",
      "inbounds.mixedSubtitle": "對外監聽 HTTP+SOCKS5 時必須設定使用者名稱與至少 16 位密碼。",
      "inbounds.mixedAuthRequired": "對外監聽 HTTP+SOCKS5 必須填寫使用者名稱及至少 16 位密碼。",
      "action.dismiss": "關閉提示", "action.undo": "復原", "action.reset": "重設",
      "action.undone": "已復原剛才的變更。",
      "action.undoExpired": "策略已有新變更，該復原已失效。",
      "nodes.allCountries": "全部國家", "nodes.allSources": "全部來源", "nodes.allAttrs": "全部屬性",
      "nodes.sortLabel": "節點排序",
      "share.qrLabel": "{scheme} 連線 QR Code", "share.selfSignedNote": "目前使用自動產生的自簽 TLS 憑證；分享連結已依協議附帶略過憑證驗證參數。",
      "share.uriInputLabel": "{scheme} 連線連結",
      "blacklist.loadFailed": "載入黑名單失敗，請重試。",
      "nodes.currentBadge": "目前出口", "nodes.lockedBadge": "已鎖定", "nodes.unlock": "解鎖",
      "nodes.unlockLabel": "解鎖節點 {host} 並切回智慧路由",
      "nodes.noCountryMatch": "無符合的國家 / 地區。",
      "groups.selectGroupLabel": "檢視路由組 {name}", "groups.activeBadge": "目前檢視",
      "inbounds.copyDisabledHint": "連接埠未監聽或目前為迴環位址，請點「分享」設定公網主機。",
      "share.qrTooLong": "連結超過 QR Code 容量，請直接複製下方連結。",
      "share.qrUnavailable": "目前為本機迴環位址，請先填寫公網主機並重新整理後再掃碼。",
      "logs.clearedToast": "已清空目前日誌檢視。", "logs.reload": "重新載入",
      "sources.loadFailed": "載入節點源狀態失敗。",
      "status.degradedTip": "部分狀態異常：{detail}（點擊檢視）",
      "status.healthyTip": "閘道狀態：{state}（{active}/{total} 個代理連接埠監聽中）。",
      "status.pillAria": "閘道狀態：{state}，點擊檢視入口與路由。",
      "sources.short": "節點源",
      "share.hostStaleNote": "主機位址已修改，請點擊「重新整理連結」重新產生 QR Code 與連線位址。",
      "nodes.filterEmpty": "目前篩選條件下無符合節點。",
      "logs.filterEmpty": "目前篩選條件下無符合日誌。",
      "logs.clearFilters": "清除篩選",
      "loading.state": "正在載入…",
      "proto.guideMixed": "適合本機瀏覽器、終端與支援 HTTP/SOCKS5 的桌面應用。",
      "proto.guideVLESS": "推薦用於跨裝置用戶端，支援 TLS 與 WebSocket 傳輸。",
      "proto.guideVMess": "相容傳統 V2Ray / VMess 用戶端（支援 TCP 或 WebSocket）。",
      "proto.guideHysteria2": "基於 UDP 的高速協議，適合高延遲或高丟包網路。",
      "latency.windowStart": "2分鐘前", "latency.now": "現在",
      "shortcuts.hint": "快捷鍵：Alt+1/2/3 切檢視 · Alt+R 重新整理 · / 搜尋",
    },
  };
  Object.assign(messages.en, multiPortMessages.en);
  Object.assign(messages["zh-CN"], multiPortMessages["zh-CN"]);
  Object.assign(messages["zh-TW"], multiPortMessages["zh-TW"]);
  const languageNames = { "zh-CN": "简体中文", "zh-TW": "繁體中文", en: "English" };
  let language = resolveLanguage();

  function resolveLanguage() {
    const saved = localStorage.getItem(storageKey);
    if (supported.includes(saved)) return saved;
    const candidates = navigator.languages && navigator.languages.length ? navigator.languages : [navigator.language];
    for (const candidate of candidates) {
      const value = String(candidate || "").toLowerCase();
      if (value.startsWith("zh")) return /hant|tw|hk|mo/.test(value) ? "zh-TW" : "zh-CN";
      if (value.startsWith("en")) return "en";
    }
    return "en";
  }

  function t(key, params = {}) {
    const template = messages[language][key] || messages.en[key] || key;
    return template.replace(/<\/?span>/g, "").replace(/\{(\w+)\}/g, (_, name) => String(params[name] ?? ""));
  }

  function applyPage() {
    document.documentElement.lang = language;
    document.querySelectorAll("[data-i18n]").forEach((node) => { node.textContent = t(node.dataset.i18n); });
    document.querySelectorAll("[data-i18n-title]").forEach((node) => { node.title = t(node.dataset.i18nTitle); });
    document.querySelectorAll("[data-i18n-aria-label]").forEach((node) => { node.setAttribute("aria-label", t(node.dataset.i18nAriaLabel)); });
    document.querySelectorAll("[data-i18n-placeholder]").forEach((node) => { node.placeholder = t(node.dataset.i18nPlaceholder); });
    document.querySelectorAll("[data-page-title]").forEach((node) => { document.title = t(node.dataset.pageTitle); });
  }

  function updateControl(control) {
    const button = control.querySelector("[data-language-button]");
    if (button) {
      button.title = t("language.select");
      button.setAttribute("aria-label", t("language.menu"));
    }
    control.querySelectorAll("[data-language]").forEach((option) => {
      const selected = option.dataset.language === language;
      option.classList.toggle("active", selected);
      option.setAttribute("aria-checked", String(selected));
    });
  }

  function closeMenu(control, restoreFocus = false) {
    const button = control.querySelector("[data-language-button]");
    const menu = control.querySelector("[data-language-menu]");
    if (!button || !menu) return;
    const wasOpen = !menu.hidden;
    menu.hidden = true;
    button.setAttribute("aria-expanded", "false");
    if (restoreFocus && wasOpen) button.focus();
  }

  function openMenu(control) {
    const button = control.querySelector("[data-language-button]");
    const menu = control.querySelector("[data-language-menu]");
    if (!button || !menu) return;
    document.dispatchEvent(new CustomEvent("conduit-menu-open", { detail: { source: control } }));
    menu.hidden = false;
    button.setAttribute("aria-expanded", "true");
    const target = menu.querySelector('[data-language][aria-checked="true"]') || menu.querySelector("[data-language]");
    if (target) target.focus();
  }

  function initControls() {
    document.querySelectorAll("[data-language-control]").forEach((control) => {
      if (control.dataset.languageReady === "true") return;
      const button = control.querySelector("[data-language-button]");
      const menu = control.querySelector("[data-language-menu]");
      if (!button || !menu) return;
      control.dataset.languageReady = "true";
      updateControl(control);
      button.addEventListener("click", (event) => {
        event.stopPropagation();
        if (menu.hidden) openMenu(control);
        else closeMenu(control);
      });
      button.addEventListener("keydown", (event) => {
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
          event.preventDefault();
          openMenu(control);
        }
      });
      menu.addEventListener("click", (event) => {
        const option = event.target.closest("[data-language]");
        if (!option || !control.contains(option)) return;
        language = option.dataset.language;
        localStorage.setItem(storageKey, language);
        applyPage();
        document.querySelectorAll("[data-language-control]").forEach(updateControl);
        closeMenu(control, true);
        document.dispatchEvent(new CustomEvent("conduit-language-change", { detail: { language } }));
      });
      menu.addEventListener("keydown", (event) => {
        const items = Array.from(menu.querySelectorAll("[data-language]"));
        const idx = items.indexOf(document.activeElement);
        if (event.key === "ArrowDown") {
          event.preventDefault();
          items[(idx + 1 + items.length) % items.length]?.focus();
        } else if (event.key === "ArrowUp") {
          event.preventDefault();
          items[(idx - 1 + items.length) % items.length]?.focus();
        } else if (event.key === "Home") {
          event.preventDefault();
          items[0]?.focus();
        } else if (event.key === "End") {
          event.preventDefault();
          items[items.length - 1]?.focus();
        } else if (event.key === "Escape") {
          event.preventDefault();
          closeMenu(control, true);
        } else if (event.key === "Tab") {
          closeMenu(control, false);
        }
      });
      control.addEventListener("focusout", (event) => {
        if (!menu.hidden && !control.contains(event.relatedTarget)) {
          closeMenu(control, false);
        }
      });
      document.addEventListener("conduit-menu-open", (event) => {
        if (event.detail?.source !== control) closeMenu(control);
      });
      document.addEventListener("click", (event) => { if (!control.contains(event.target)) closeMenu(control); });
      document.addEventListener("keydown", (event) => { if (event.key === "Escape" && !menu.hidden) closeMenu(control, true); });
    });
  }

  function locale() { return language; }
  const chinaRegionNames = {
    "zh-CN": { HK: "中国香港", MO: "中国澳门", TW: "中国台湾" },
    "zh-TW": { HK: "中國香港", MO: "中國澳門", TW: "中國台灣" },
    en: { HK: "Hong Kong, China", MO: "Macao, China", TW: "Taiwan, China" },
  };
  function regionName(code, fallback = "") {
    const country = String(code || "").trim().toUpperCase();
    if (!country) return fallback;
    if (chinaRegionNames[language]?.[country]) return chinaRegionNames[language][country];
    try { return new Intl.DisplayNames([language], { type: "region" }).of(country) || fallback || country; } catch (_) { return fallback || country; }
  }
  function errorMessage(value) { return t(`errors.${value?.code || "unknown"}`); }

  window.ConduitI18n = { t, locale, regionName, errorMessage, applyPage, initControls, languageNames };
  document.addEventListener("DOMContentLoaded", () => { applyPage(); initControls(); });
})();
