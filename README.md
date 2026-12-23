# ConduitVPN

> [简体中文](README.zh-CN.md)

<p align="center">
  <img src="./assets/readme/conduitvpn-hero.svg" width="100%" alt="ConduitVPN turns public VPNGate OpenVPN nodes into a managed proxy gateway with monitored failover.">
</p>

**ConduitVPN** turns public [VPNGate](https://www.vpngate.net/) OpenVPN nodes into a managed, long-running proxy gateway. It fetches and benchmarks candidates, selects routes, monitors tunnel health, and fails over when a node becomes unusable. It provides up to 32 dynamic HTTP/SOCKS5 (`mixed`), VLESS, VMess, and Hysteria2 inbounds, each bound to one of up to 16 reusable route groups, plus a live Web management console.

It is a clean-room Go rewrite of the GPL-3.0 Python project aimili-vpngate. The implementation uses Go 1.22 and the standard library only.

<p align="center">
  <img src="./docs/screenshots/light.png" width="100%" alt="ConduitVPN management console showing gateway state, route selection, latency, nodes, and logs.">
</p>

## Why ConduitVPN

- **Managed node lifecycle** - Fetches VPNGate nodes, benchmarks them concurrently, chooses eligible routes, and supervises OpenVPN through connection, probing, and stable states.
- **Resilient VPNGate sources** - Configure mirror origins from the management console; the official source is tried first, then mirrors in order, with cached nodes retained during an outage.
- **Source compatibility** - Accepts current VPNGate CSV variants and avoids broken gzip negotiation on legacy IIS mirrors.
- **Route control** - Use automatic failover, restrict selection to one or more countries, or keep retrying one fixed node.
- **Multiple proxy ports** - Manage up to 32 independent inbounds with their own ports and credentials. Each inbound binds to a route group; a `mixed` inbound serves both HTTP and SOCKS5 on its port (`7928` by default).
- **Two operating modes** - Isolated per-group tunnel routing in Docker, or controlled socket routing on Linux and macOS hosts; neither changes the system default route.
- **Observable by default** - The authenticated console provides live state, latency samples, node management, and Server-Sent Event logs.
- **Small operational surface** - A static Go binary, embedded native web UI, JSON state, and no Go module dependencies beyond the standard library.

## Quick Start

Docker Compose is the recommended production path. It uses isolated per-group routing in container mode and requires a Linux host with Docker Compose v2 and `/dev/net/tun` available.

```bash
git clone https://github.com/lazzman/conduitvpn.git
cd conduitvpn
```

Before starting, edit `environment` in `docker-compose.yml`: use non-default usernames and separate random passwords of at least 32 characters for `UI_PASSWORD` and `LOCAL_PROXY_PASS`. Do not commit the file after adding real credentials. Then start the gateway:

```bash
docker compose up -d
docker logs conduitvpn
```

The startup log prints the random management path:

```text
webui listening ... path=/0123456789abcdef01234567/ auth="login required"
```

Open that path through your localhost reverse proxy or Cloudflare Tunnel. The Compose example maps several inbound ports (`7928`, `8443`, `8444` TCP and `8445` UDP); they are host-loopback-only by default. Create matching inbounds in the Web UI to use them. To accept remote clients, change only the intended inbound mapping from `127.0.0.1` to `0.0.0.0` after setting the host firewall. Update or add mappings if you choose different inbound ports. `HY2_PORT` remains disabled as a legacy migration setting.

### Multiple inbounds and route groups

The Compose file publishes these example ports; it does **not** automatically create the additional proxy listeners:

| Port | Transport | Example use | Setup |
| --- | --- | --- | --- |
| `8787` | TCP | Web console | Configured by `UI_*`; not a proxy inbound |
| `7928` | TCP | Default HTTP/SOCKS5 (`mixed`) | Seeded by `LOCAL_PROXY_*` only if `inbounds.json` does not exist |
| `8443` | TCP | VLESS | Create and enable the inbound in the Web UI |
| `8444` | TCP | VMess **or another** HTTP/SOCKS5 (`mixed`) | Choose one protocol and create the inbound in the Web UI |
| `8445` | UDP | Hysteria2 | Create and enable the inbound in the Web UI |

Create route groups in the Web UI first if you need different exits (for example, country-restricted groups for Japan and the United States). Then create each inbound with its own protocol, port, credentials, and target route group. Use `0.0.0.0` for the **container-side listen address** so Docker port forwarding can reach it; the host-side `127.0.0.1` mappings still restrict access to the host. Multiple inbounds may share the same route group or use different groups.

`LOCAL_PROXY_*` and `HY2_*` are legacy first-start seeding settings, not lists of proxy ports. Once `inbounds.json` exists, manage listeners through the Web UI; changing these environment values does not replace saved inbounds. Listener settings and route-group bindings persist under `./data`.

For more ports, add matching `HOST_IP:HOST_PORT:CONTAINER_PORT/tcp` or `/udp` entries under Compose `ports` and apply them with `docker compose up -d`. Changing a port in the Web UI alone does not update Docker mappings. These four proxy port mappings are examples, not the product limit; do not use Docker `network_mode: host` for this deployment.

### Deploy with an LLM

Copy this prompt into an LLM that can operate your server. The GitHub code block provides a copy button. Replace only the bracketed values; do not paste passwords, API tokens, or private keys into the chat.

```text
Act as a cautious Linux and Docker production operator. Deploy ConduitVPN from https://github.com/lazzman/conduitvpn.git on my Linux server.

Before making changes, inspect and report the OS, available disk space, Docker Engine version, Docker Compose v2 availability, and whether /dev/net/tun exists. Stop and explain the blocker if Docker Compose v2 or /dev/net/tun is unavailable. Do not install unrelated software, delete existing files, change host routing, expose new public TCP ports, deploy a Cloudflare Worker, or use any cloud credentials unless I explicitly authorize it.

Use [INSTALL_DIR] as the installation directory. If it already exists, inspect it first and do not overwrite non-ConduitVPN data. Clone or update the repository safely, then use its docker-compose.yml without weakening its security settings.

Keep NETWORK_MODE=container, UI_HOST=0.0.0.0, LOCAL_PROXY_HOST=0.0.0.0, and HY2_PORT=0 unless I explicitly request hysteria2. Replace the sample UI_USER and LOCAL_PROXY_USER values and generate separate random hexadecimal passwords of at least 32 characters for UI_PASSWORD and LOCAL_PROXY_PASS directly in the local docker-compose.yml. Never print, log, commit, upload, or return those passwords. Keep the Compose host bindings for TCP 8787, 7928, 8443, 8444 and UDP 8445 on 127.0.0.1 by default; change only explicitly approved inbound ports to 0.0.0.0. Do not commit the locally edited Compose file after adding real credentials.

Start or update the service with Docker Compose. Verify docker compose ps, inspect recent conduitvpn logs for startup errors, and run curl -fsS http://127.0.0.1:8787/healthz from the server. Extract the random Web UI path from the startup log, but do not disclose any credentials. If the service does not become healthy, diagnose with read-only checks first and stop before any destructive action.

When finished, return only: the container status, health-check result, Web UI URL path, persistent data directory, and a minimal non-destructive rollback command. State every assumption and any unresolved blocker.
```

### Local proxy

After the tunnel reaches a stable state, configure a local client to use port `7928`:

```bash
export http_proxy="http://127.0.0.1:7928"
export https_proxy="http://127.0.0.1:7928"
curl --socks5 127.0.0.1:7928 https://api.ipify.org
```

### Try the UI without a tunnel

Demo mode starts only the embedded management console with deterministic sample data. It creates no VPN tunnel and no proxy service.

```bash
go run ./cmd/conduitvpn --demo
```

By default, the demo uses `admin` / `demo` and stores its isolated data in `./.conduitvpn-demo`. Its root URL redirects to the generated management path.

## How It Works

<p align="center">
  <img src="./docs/architecture.svg" width="100%" alt="ConduitVPN production architecture for container full-tunnel and host controlled-routing modes.">
</p>

Each reusable route group (up to 16) runs its own supervisor slot over the shared node pool:

```text
IDLE -> FETCHING -> CONNECTING -> CONNECTED -> PROBING -> STABLE
                   failure or route change -> blacklist -> select next node
```

| Mode | Use case | Routing behavior | Inbound protocols |
| --- | --- | --- | --- |
| `NETWORK_MODE=container` | Docker production deployment | Every tunnel slot runs OpenVPN with `--route-nopull` and isolated per-group policy routing (`SO_MARK` + `ip rule` + routing table) so multiple route groups coexist without replacing the container default route; `netfix` startup reply-routing rules are kept for container service ports. | HTTP/SOCKS5 (`mixed`), VLESS, VMess, hysteria2 (bundled `sing-box`) |
| `NETWORK_MODE=host` | Direct Linux or macOS execution | Every tunnel slot runs OpenVPN with `--route-nopull`; `egress` routes only controlled sockets through each group's tunnel. | HTTP/SOCKS5 (`mixed`) built-in; VLESS/VMess/hysteria2 require `sing-box` in `PATH` |

In both modes, proxy egress fails closed while a group's tunnel is unavailable and never hijacks the host or container default route. Linux isolates each group with a dedicated `SO_MARK` and policy routing table (rejecting IPv6 and host loopback destinations); macOS binds controlled sockets directly to each group's OpenVPN `utun` interface and bridges `sing-box` outbounds over a TCP-only loopback SOCKS5 bridge (using TCP DNS and explicitly rejecting UDP targets over the bridge).

## Security and Compatibility

- Production startup requires an explicit `NETWORK_MODE`: `container` or `host`.
- Non-loopback `mixed` (HTTP/SOCKS5) listeners require a username and a password of at least 16 characters; hysteria2 requires a password of at least 16 characters; VLESS enforces TLS. Docker deployment always requires proxy authentication.
- The management console requires `UI_USER` and a password of at least 16 characters on its first production start. Credentials are stored as salted PBKDF2 hashes; sessions use HttpOnly, SameSite=Strict cookies.
- The console is served below a random 24-hex-character path; `/` returns `404` in production. `GET /healthz` remains unauthenticated for health checks.
- Route groups (up to 16) persist in `route_groups.json` (`0600`). Only when `route_groups.json` does not exist on first upgrade does ConduitVPN migrate from `route.json` or `ROUTE_*` env defaults; a corrupted, unreadable, or empty (`[]`) `route_groups.json` fails startup loudly without overwriting the file.
- Dynamic proxy inbounds (up to 32) persist in `inbounds.json` (`0600`). When `inbounds.json` does not exist yet on first upgrade, ConduitVPN seeds the `default` route group in memory from `LOCAL_PROXY_*` and `HY2_*` (persisted on the next inbound change) and fails startup with guidance if a legacy env value is invalid. Once `inbounds.json` exists, a readable file (including `[]`) is authoritative and disables legacy env seeding, while a corrupted or unreadable `inbounds.json` fails startup loudly without overwriting the file. If a persisted inbound references a route group that no longer exists, it is disabled with an error status instead of silently rebinding to `default` so exit isolation is preserved.
- Host mode is supported only on Linux and macOS, requires administrator privileges to create TUN devices, and needs an external `sing-box` binary in `PATH` if VLESS, VMess, or hysteria2 inbounds are enabled.
- Only IPv4 tunnels are supported.

<details>
<summary><strong>Advanced deployment and configuration</strong></summary>

### Host mode

Install OpenVPN first. Linux additionally needs `iproute2`; macOS users can install OpenVPN with Homebrew. Run on an isolated host or VM for production use.

```bash
CGO_ENABLED=0 go build -trimpath -o conduitvpn ./cmd/conduitvpn

sudo env NETWORK_MODE=host \
  UI_USER=admin UI_PASSWORD='a-long-random-password' \
  LOCAL_PROXY_USER=proxy LOCAL_PROXY_PASS='another-long-random-password' \
  ./conduitvpn --data-dir /var/lib/conduitvpn
```

`--data-dir` takes precedence over `CONDUIT_DATA_DIR`. In host mode, an unset data directory defaults to `./data`; an empty directory receives a `conduitvpn.env.example` template without credentials. Set `HY2_PORT=0` in this mode.

### Manual Docker run

```bash
docker run -d --name conduitvpn \
  --restart unless-stopped \
  --cap-drop=ALL --cap-add=NET_ADMIN --security-opt=no-new-privileges \
  --read-only --tmpfs /tmp --device=/dev/net/tun \
  -v /data/conduitvpn:/data/conduitvpn \
  -p 127.0.0.1:8787:8787 \
  -p 127.0.0.1:7928:7928 \
  -e NETWORK_MODE=container \
  -e UI_HOST=0.0.0.0 -e UI_USER=admin -e UI_PASSWORD='a-long-random-password' \
  -e LOCAL_PROXY_HOST=0.0.0.0 -e LOCAL_PROXY_USER=proxy -e LOCAL_PROXY_PASS='another-long-random-password' \
  ghcr.io/lazzman/conduitvpn:latest
```

Add `-p 0.0.0.0:7929:7929/udp -e HY2_PORT=7929 -e HY2_PASSWORD='a-third-long-random-password'` to enable hysteria2. Any compatible hysteria2 client can connect to the server IP and UDP port with certificate verification disabled; optional `HY2_OBFS_PASSWORD` enables salamander obfuscation.

### Configuration reference

| Group | Variables |
| --- | --- |
| Runtime | `NETWORK_MODE`, `CONDUIT_DATA_DIR`, `--data-dir`, `LOG_LEVEL` |
| Node source and benchmark | `VPNGATE_API_URL`, `VPNGATE_BUILTIN_MIRRORS`, `FETCH_TIMEOUT_SECONDS`, `FETCH_INTERVAL_SECONDS`, `TARGET_VALID_NODES`, `MAX_SCAN_ROWS`, `NODE_HISTORY_TTL_SECONDS`, `BENCH_CONCURRENCY`, `BENCH_TIMEOUT_SECONDS`; mirror origins are managed through the Web console |
| Tunnel and health | `CONNECT_TIMEOUT_SECONDS`, `CONNECT_CONCURRENCY`, `WARM_STANDBY`, `PROBE_SETTLE_SECONDS`, `PROBE_INTERVAL_SECONDS`, `PROBE_TIMEOUT_SECONDS`, `INITIAL_PROBE_TRIES`, `HEALTH_MAX_FAILS`, `HEALTH_ADDR`, `OPENVPN_AUTH_USER`, `OPENVPN_AUTH_PASS` |
| Routes | `ROUTE_MODE`, `ROUTE_COUNTRY`, `ROUTE_NODE`, `LATENCY_INTERVAL_SECONDS` |
| Local proxy | `LOCAL_PROXY_HOST`, `LOCAL_PROXY_PORT`, `LOCAL_PROXY_USER`, `LOCAL_PROXY_PASS`, `LOCAL_PROXY_MAX_CONNECTIONS`, `DNS_SERVER` |
| hysteria2 inbound | `HY2_PORT`, `HY2_BIND`, `HY2_PASSWORD`, `HY2_OBFS_PASSWORD` |
| Fetch upstream | `OPENVPN_UPSTREAM_SOCKS`, `OPENVPN_UPSTREAM_HTTP`, `OPENVPN_UPSTREAM_USER`, `OPENVPN_UPSTREAM_PASS`, `UPSTREAM_SINGBOX_URI`, `UPSTREAM_SUBSCRIPTION`, `UPSTREAM_SINGBOX_CONFIG`, `UPSTREAM_SINGBOX_INDEX`, `UPSTREAM_SINGBOX_PORT` |
| Web console | `UI_HOST`, `UI_PORT`, `UI_USER`, `UI_PASSWORD`, `UI_TLS_CERT`, `UI_TLS_KEY` |

The fetch upstream accepts HTTP/SOCKS5 proxies, a sing-box URI (`vmess://`, `vless://`, `trojan://`, `ss://`, or `hy2://`), or a v2ray-base64, plain-text, or sing-box JSON subscription. A subscription is fetched once at startup.

### Management API

All API routes are prefixed by `/<secret>`. Node responses exclude OpenVPN configuration material, including certificates and private keys.

#### VPNGate mirrors

Open **VPNGate sources** from the gear icon in the console and paste mirror listings copied from a web page. The UI extracts explicit `http://` and `https://` URLs, removes paths such as `/cn/`, strips duplicates, and writes one source per line. A source may include HTTP Basic Auth userinfo, for example `https://<password>@mirror.example/` or `https://<user>:<password>@mirror.example/`; URL-encode reserved characters in credentials. The server repeats parsing and validates DNS answers, rejecting loopback, private, link-local, reserved, multicast, and unresolved targets. At most 64 mirrors and 16 KiB of source text are accepted.

`VPNGATE_API_URL` remains the official, complete API URL, and every refresh fetches the official URL together with all configured mirrors, deduplicating nodes by IP (preferring higher score and earlier sources). By default (`VPNGATE_BUILTIN_MIRRORS=true`), ConduitVPN also aggregates built-in public VPNGate CSV mirrors and auto-discovered official mirror sites from `https://www.vpngate.net/en/sites.aspx` (cached for 30 minutes); set `VPNGATE_BUILTIN_MIRRORS=false` to use only `VPNGATE_API_URL` and manually configured mirrors. Historical nodes that were previously verified reachable are incrementally retained and re-tested across refreshes for `NODE_HISTORY_TTL_SECONDS` (default `21600`, 6 hours; set `0` to disable), while unreachable or blacklisted historical nodes are evicted and the final pool stays bounded by `MAX_SCAN_ROWS`. A configured mirror is stored as `scheme://[userinfo@]host[:port]` and requested as `scheme://[userinfo@]host[:port]/api/iphone/`; userinfo becomes the HTTP Basic Auth credential. Redirects are rejected. Saved credentials stay only in `vpngate_sources.json` (mode `0600`) and are removed from API responses, the settings UI, logs, and attempt details. Saving an unchanged redacted source preserves its stored credential; paste the complete authenticated URL again to replace it, or delete the source and save to remove it. A source counts as successful only after an HTTP 200 response and at least one valid parsed node. A round where all sources fail leaves the current tunnel and previous candidate cache untouched. Periodic refreshes use `FETCH_INTERVAL_SECONDS`; manual refresh and configuration saves are coalesced while one refresh is running.

TCP benchmark success records `last_tcp_reachable_at`, not VPN health. Only successful tunnel health checks write `last_tunnel_verified_at`; the legacy `last_alive_at` field remains readable but is never promoted to verified tunnel evidence. Older nodes must pass a real tunnel check to gain this preference. A legacy UDP timestamp may keep a node in the historical pool for its remaining configured grace window, but does not promote it; newly or previously verified nodes are considered before unverified nodes when trimming to `MAX_SCAN_ROWS`. Current and fixed targets remain protected. Country routing matches the effective IP-purity country (falling back to VPNGate `CountryShort`), non-hosting preference remains active, and manual blacklist entries remain permanent while automatic entries can recover after verified tunnel checks.

The CSV reader accepts a UTF-8 BOM, metadata before the actual header, and common VPNGate header variants such as `Hostname` or `DDNS_HostName`; a missing hostname falls back to the validated node IP. Source requests explicitly disable gzip negotiation because some legacy IIS mirrors advertise an invalid compressed response. For slow mirrors, increase `FETCH_TIMEOUT_SECONDS` (for example, to `120`). These compatibility details require no extra configuration.

The mirror list persists in `vpngate_sources.json` in the data directory (mode `0600`). Runtime source status is in memory and is exposed by the authenticated endpoint below:

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/api/vpngate-sources` | `GET` | Read the official URL, mirror list, current successful source, timestamps, latest attempts, and refresh state |
| `/api/vpngate-sources` | `PUT` | Replace mirrors from `{ "text": "..." }`; an empty string clears the list. The response includes normalized `mirrors`, `issues`, and `ignored_count` |

#### Optional Cloudflare Worker source proxy

`cloudflare-vpngate-proxy/` contains a standalone Worker that proxies one fixed VPNGate API URL. It defaults to the official API, accepts an optional `VPNGATE_API_URL` Worker variable, and never turns client input into an upstream URL. Only `/api/iphone` and `/api/iphone/` are accepted; HTTP Basic Auth is required.

Generate a random Worker name (the `workers.dev` domain prefix) and a URL-safe password before the first deployment. Keep both in your password manager or deployment configuration, never in this repository:

```bash
cd cloudflare-vpngate-proxy
WORKER_NAME="vp-$(openssl rand -hex 12)"
PASSWORD="$(openssl rand -hex 32)"

# Before its password is set, the Worker returns 503 and does not proxy requests.
wrangler deploy --name "$WORKER_NAME" --keep-vars
printf '%s' "$PASSWORD" | wrangler secret put VPNGATE_PROXY_PASSWORD --name "$WORKER_NAME"
```

Point ConduitVPN at the protected Worker route:

```env
VPNGATE_API_URL=https://<password>@vpngate-proxy.example.workers.dev/api/iphone/
```

`<password>`, `vpngate-proxy`, and `example` are placeholders, not a published endpoint. The value before `@` is sent as the HTTP Basic Auth username with an empty password. This URL can be configured through `VPNGATE_API_URL` or pasted directly into **VPNGate sources** as a protected fallback source. ConduitVPN strips URL userinfo from source status and logs. A random Worker name reduces casual scanning; the password enforces access control. For stronger policy, add Cloudflare Access or WAF.

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/api/state` | `GET` | Current gateway state |
| `/api/nodes` | `GET` | Sanitized node list with IP purity (`purity`) |
| `/api/route` | `GET`, `PUT` | Read or set automatic, country, or fixed-node routing for the `default` group |
| `/api/route-groups`, `/api/route-groups/{id}` | `GET`, `POST`, `PUT`, `DELETE` | List, create, update, toggle, or delete reusable route groups (up to 16; groups bound by inbounds cannot be deleted) |
| `/api/inbounds`, `/api/inbounds/{id}`, `/api/inbounds/{id}/toggle` | `GET`, `POST`, `PUT`, `DELETE`, `POST` | Manage dynamic `mixed`, VLESS, VMess, and hysteria2 inbounds (up to 32) and generate share URIs |
| `/api/blacklist` | `GET` | Blacklisted nodes |
| `/api/logs`, `/api/logs/stream` | `GET`, `GET` SSE | Recent logs and live log stream |
| `/api/actions/update-nodes` | `POST` | Fetch and benchmark nodes immediately |
| `/api/actions/test-blacklist` | `GET`, `POST` | Inspect or start isolated blacklist verification (optionally scoped by `hosts`, `country`, or `in_pool_only`) |
| `/api/actions/restore-available-blacklist` | `POST` | Restore verified available nodes |
| `/healthz` | `GET` | Unauthenticated health check |

```bash
# Restrict automatic selection to Japan and South Korea.
curl -X PUT -H 'Content-Type: application/json' \
  -d '{"mode":"country","country":"JP,KR"}' \
  http://127.0.0.1:8787/<secret>/api/route

# Lock a node, then return to automatic routing.
curl -X PUT -d '{"mode":"fixed","node":"vpn104003570"}' \
  http://127.0.0.1:8787/<secret>/api/route
curl -X PUT -d '{"mode":"auto"}' \
  http://127.0.0.1:8787/<secret>/api/route
```

</details>

## Development

The Makefile runs the Go toolchain in a temporary `golang:1.22-alpine` container, so a host Go installation is optional.

```bash
make build
make test
make vet
```

GitHub Actions is split into two workflows. `build.yml` runs vet and tests on Linux and macOS, uploads static binaries, and publishes them on version tags. `docker.yml` runs Linux tests, then builds and pushes `linux/amd64` and `linux/arm64` images to GHCR (`ghcr.io/<owner>/<repo>`). Documentation-only changes skip the image build; you can also run the `docker` workflow manually from the Actions tab.

## Known Limits

- Blacklist entries persist across restarts and never expire by timer alone. Manual entries remain blacklisted until explicitly restored; automatic entries may be removed once the node passes a verified tunnel connection or bounded auto-recovery probe when a route group has no eligible candidates left. Transient initial/standby probe timeouts enter an in-memory soft cooldown (15 minutes, not persisted across restarts) before escalating to an automatic blacklist entry on consecutive failures.
- IP purity lookups use the free ip-api.com endpoint (45 requests/minute, HTTP only). Successful results expire after 24 hours. HTTP 429 waits for the X-Ttl header and is not cached; other lookup failures expire after 30 minutes.
- A fixed node that remains unavailable is retried indefinitely, by design.
- Upstream availability depends on the source IP policy of that upstream.
- Subscriptions are fetched only once during startup.

## License

GPL-3.0, inherited from the original aimili-vpngate project.
