# luci-app-wolplus（网络唤醒++）

<br>[简体中文](README.md) | [**English**](README_en.md)

<a href="https://github.com/lymwhen/luci-app-wolplus/releases/latest"><img src="https://img.shields.io/github/v/release/lymwhen/luci-app-wolplus?label=release&color=blue"></a>
<a href="https://github.com/lymwhen/luci-app-wolplus/releases"><img src="https://img.shields.io/github/downloads/lymwhen/luci-app-wolplus/total?label=downloads"></a>
<a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-green"></a>

An OpenWrt LuCI plugin plus a Windows background agent and a router-embedded RDP client.
Together with the [EasyTier app](https://github.com/lymwhen/EasyTier/releases) it drives the whole
flow from a phone: **wake the PC → create a desktop session → run a command → watch performance → shut down**.

- **One ipk on the router**: wake, authenticated API and session creation are all built in — **no Python, no Docker on the router**
- **Nothing changes on the PC**: no registry edits, NLA stays enabled, no service restarts, no admin rights; just drop `wol-agent.exe` in a folder
- **Token authenticated**: router `rtoken` and PC `token` are configured independently; without them the matching endpoint answers 401. The one exception is the PC `/api/v1/status` (online / OS / uptime), which is public by design

---

## 1. Features

| Capability | Path | Requirements |
|------------|------|--------------|
| Wake-on-LAN | app → router `rapi/v1/wake` → `etherwake` magic packet | plugin installed, NIC WOL enabled in BIOS |
| Session on a cold machine | wake → wait until online → `rapi/v1/session/create` | as above + Remote Desktop enabled |
| Online status | app / router → PC `/api/v1/status` (no token) | `wol-agent` running |
| Remote shutdown | PC `/api/v1/shutdown` (`shutdown /s /t 5`) | as above |
| Hardware metrics | PC `/api/v1/stats` (CPU / RAM / GPU / disks / NICs) | as above |
| Remote commands | PC `/api/v1/command/*` | as above + `token` configured |
| Background task ledger | PC `/api/v1/command/tasks`, `/command/stop` | as above |
| **Create a desktop session** | router `rapi/v1/session/create` → `wol-rdp-login` → 3389 | Remote Desktop enabled (NLA may stay on) |
| Session state | PC `/api/v1/session/state` | `wol-agent` running |
| LuCI page | `admin/services/wolplus` | — |

> Shutdown runs 5 seconds later and **cannot be cancelled**. There is **no dangerous-command blacklist**;
> you are responsible for what the configured commands do.

## 2. Architecture

```
                        ┌───────────────────────── OpenWrt router ──────────────────────────┐
                        │ LuCI page admin/services/wolplus  (devices / agent download / token)│
  EasyTier app          │        │ UCI + etherwake                                            │
  ┌───────────┐ rapi/v1 │ /www/cgi-bin/rapi  ←─ Bearer rtoken (uci: wolplus.main.rtoken)      │
  │ phone /   │────────▶│    ├─ POST wake           → /usr/bin/etherwake -i <iface> -b <mac>   │
  │ desktop   │  HTTP   │    ├─ POST session/create → flock + /usr/share/wolplus/             │
  └───────────┘         │    │                                  wol-rdp-login ──────3389──┐   │
                        │    └─ GET  session/log        → tail of /tmp/wol-rdp-<ip>.log    │   │
                        └──────────────────────────────────────────────────────────────────┼───┘
                                                                                           │
                        ┌───────────────────────── Windows PC ─────────────────────────────▼───┐
  EasyTier app          │ wol-agent.exe (nssm service "WolAgent", listens on :32249)             │
  ┌───────────┐ api/v1  │ config.toml → token (Bearer, guards every endpoint)                     │
  │ phone /   │────────▶│ GET  /status /stats /session/state /command/tasks                       │
  │ desktop   │  HTTP   │ POST /shutdown /command/execute /command/stop                            │
  └───────────┘         │ GET  /command/status?taskId=                                            │
                        └─────────────────────────────────────────────────────────────────────────┘
```

Remote access uses the EasyTier SOCKS5 proxy, so router and PC only need **LAN addresses** — no public IP,
no port forwarding. The network config must contain `socks5_proxy = "socks5://0.0.0.0:32259"`.

## 3. Components

| Component | Where | Purpose |
|-----------|-------|---------|
| `luci-app-wolplus` ipk | router | LuCI page, `rapi/v1` router agent, `wol-rdp-login` static RDP client, zh-cn translations |
| `wol-agent.exe` | each PC | single Go binary (~6.8 MB) exposing `api/v1` |
| `nssm` | each PC | runs `wol-agent.exe` as an auto-start Windows service |
| EasyTier app | phone / PC | the UI and both config entry points (PC page `devices.toml`, router page `routers.toml`) |

## 4. Installation

### 4.1 Router

Dependencies `etherwake`, `curl`, `lua-cjson` are resolved by opkg from the standard feed.

```bash
wget -O /tmp/wolplus.ipk \
  https://github.com/lymwhen/luci-app-wolplus/releases/latest/download/luci-app-wolplus_aarch64_cortex-a53.ipk
opkg install /tmp/wolplus.ipk
```

The install script releases `/www/cgi-bin/rapi` and `/usr/share/wolplus/wol-rdp-login` (both chmod 755),
creates the `wolplus.main` UCI section, registers `.lua=/usr/bin/lua` as uhttpd CGI interpreter
(idempotent) and restarts uhttpd. Open **Services → Wake on LAN** afterwards.
Simplified Chinese is shipped inside the ipk (`/usr/lib/lua/luci/i18n/wolplus.zh-cn.lmo`), so no extra
`luci-i18n-*` package is needed.

> **Architecture**: the published ipk is `aarch64_cortex-a53` (the embedded RDP binary is arch specific).
> Other targets: see [§7 Build](#7-build).
> **Upgrade**: `opkg install` overwrites; `/etc/config/wolplus` is kept as a conffile
> (a leftover `/etc/config/wolplus-opkg` may appear and can be deleted).
> **Remove**: `opkg remove luci-app-wolplus` keeps devices and tokens in `/etc/config/wolplus`.

### 4.2 Router token (`rtoken`)

Page → **App API Token** → save any random string, or:

```bash
uci set wolplus.main.rtoken='<router-token>' && uci commit wolplus
curl -s -H 'Authorization: Bearer <router-token>' http://127.0.0.1/cgi-bin/rapi/v1/status
```

### 4.3 PC

```powershell
mkdir C:\wol-agent
# download https://github.com/lymwhen/luci-app-wolplus/releases/latest/download/wol-agent.exe
Set-Content C:\wol-agent\config.toml 'port = "32249"'
Add-Content   C:\wol-agent\config.toml 'token = "<agent-token>"'

# nssm from https://nssm.cc/download , elevated shell
nssm install WolAgent "C:\wol-agent\wol-agent.exe"
nssm set WolAgent AppDirectory "C:\wol-agent"
nssm set WolAgent Start SERVICE_AUTO_START
nssm start WolAgent

curl.exe -s -H "Authorization: Bearer <agent-token>" http://127.0.0.1:32249/api/v1/status
```

Enable Remote Desktop (System Properties → Remote) for the session feature.
**Windows Home has no RDP server**, so session creation is impossible there; everything else still works.

### 4.4 Devices in the LuCI page (optional)

The page owns the device list and the control plane: add / reorder / delete devices, wake, poll the status,
shut down, set `rtoken` and download the agent. **Agent Token** is only needed for remote shutdown: leave it empty and that
device's power button is greyed out, while the online status still works (`/api/v1/status` needs no token). Commands, the background task ledger, performance
charts and session creation are driven by the app against both agents directly; the page exposes none of them.
The app keeps its own list in `devices.toml`, and the page always talks to port 32249.

## 5. App configuration (`devices.toml` / `routers.toml`)

Two independent stores: the **PC page** edits `devices.toml` (`[[device]]`, per-machine commands and agent token),
the **Router page** edits `routers.toml` (`[[router]]`, admin credentials and `rtoken`).

```toml
# devices.toml — PC page, top-right
[[device]]
name = "3070"
mac = "AA:BB:CC:DD:EE:FF"
ip = "192.168.2.2"
interface = "br-lan"
router_ip = "192.168.2.1"
agent_port = 32249
token = "<agent-token>"
rdp_user = "<windows-username>"
rdp_password = "<windows-password>"
commands = [
  { name = "Ping", command = "ping -n 4 127.0.0.1", mode = "INSTANT" },                # instant
  { name = "Nginx", command = "D:\\tools\\nginx\\nginx.exe", mode = "LONG_RUNNING" },   # service
  { name = "Orca", command = "schtasks /Run /TN WolAgent-Orca", mode = "INSTANT" },     # desktop app
]

# routers.toml — router page, top-right
[[router]]
name = "Main router"
ip = "192.168.2.1"
username = "root"
password = "<openwrt-password>"
rtoken = "<router-token>"
```

| `[[device]]` field (devices.toml, PC page) | Required | Meaning |
|--------------------|----------|---------|
| `mac` | yes | magic packet target; the entry is skipped without it |
| `name` | no | display name |
| `ip` | for status/commands | PC LAN address used for `api/v1` |
| `interface` | no | router interface for the wake packet, default `br-lan` |
| `router_ip` | for wake | owning router, matched against `[[router]].ip` |
| `agent_port` | no | agent port, default 32249 (the LuCI page always uses 32249) |
| `token` | yes | Bearer token, must equal `config.toml` `token` on the PC |
| `rdp_user` / `rdp_password` | for sessions | credentials used by the router-side RDP login |
| `commands` | no | per-device command list; **each machine has its own list** |

| `[[router]]` field (routers.toml, router page) | Required | Meaning |
|--------------------|----------|---------|
| `ip` | yes | router LAN address |
| `username` / `password` | for the embedded LuCI view | OpenWrt login |
| `rtoken` | yes | Bearer token for `rapi/v1`, must equal `wolplus.main.rtoken` |

Command entries: `name`, `command` (executed by the system shell, `cmd /c` on Windows) and
`mode` = `INSTANT` (foreground, output returned) or `LONG_RUNNING` (detached background service).

### 5.1 Three ways to use a command

The agent runs as a service in **Session 0**, so the shape of the result depends on the kind of command:

| Kind | `mode` | Examples | Notes |
|------|--------|----------|-------|
| Instant | `INSTANT` | `ping -n 4 127.0.0.1`, `sc query Emby`, `net start Emby`, `ipconfig /all` | finishes by itself and returns the log; the agent kills the tree after 15 s |
| Service | `LONG_RUNNING` | `D:\tools\nginx\nginx.exe`, `C:\emby\EmbyServer.exe -nointeractive` | a daemon that must stay alive but needs no desktop; started detached, outlives the agent, listed in the background task ledger where it can be stopped |
| Desktop app | **`INTERACTIVE`** | `C:\Users\me\AppData\Local\Programs\orca\Orca.exe` | a GUI has to run inside an interactive user session, so the agent duplicates that user token and starts the process in the session with `CreateProcessAsUser`; the environment matches a double-click and the whole process tree lands in the task ledger, stoppable from the app |

Three rules for desktop apps:

- The command is the full exe path (arguments allowed); **when the path contains spaces, wrap the executable in double quotes first**, otherwise it reports `is not recognized`.
- Exit code `3` is normal: a single-instance app hands the request to the running instance and raises its window.
- No interactive session means no desktop to deliver into, so a cold machine needs **wake -> online -> session -> app**; the agent requires `SeTcbPrivilege` (the default LocalSystem service already has it).

> **Deprecated**: the earlier route used Windows Task Scheduler as a stepping stone (register `WolAgent-<name>`, then run
> `schtasks /Run` as an `INSTANT` command). `INTERACTIVE` replaced it and the app no longer exposes anything related;
> the research and the registration steps live in the deprecated section of
> [EasyTier `docs/远程GUI启动.md`](https://github.com/lymwhen/EasyTier/blob/main/docs/远程GUI启动.md).
## 6. API reference

Every endpoint except `/api/v1/status` expects `Authorization: Bearer <token>`; anything else returns 401.

### 6.1 Router agent `rapi/v1` (base `http://<router>/cgi-bin/rapi`)

| Method | Path | Body / query | Response |
|--------|------|--------------|----------|
| GET | `/v1/status` | — | `{"service":"wolplus","online":true,"version":"2.2","devices":2}` |
| POST | `/v1/wake` | `{"mac":"AA:BB:...","iface":"br-lan"}` | `{"success":true,"action":"wake","mac":"...","message":"etherwake output"}` |
| POST | `/v1/session/create` | `{"ip":"192.168.2.2","user":"<username>","pass":"***","wait":20}` | `{"success":true,"action":"session/create","message":"login attempt started"}` |
| GET | `/v1/session/log?ip=` | — | `{"log":"last 2000 bytes of /tmp/wol-rdp-<ip>.log"}` |

`session/create` is **asynchronous**: it returns immediately, serialises per host with `flock`,
writes the password to a one-shot `/tmp/wol-rdp-<ip>.pass` (mode 0600, removed afterwards) and logs
to `/tmp/wol-rdp-<ip>.log`. `wait` is capped at 300 s. Unknown paths → 404, wrong method → 405.

`wol-rdp-login` CLI (useful for debugging on the router):

```
wol-rdp-login --host IP [--port 3389] --user USER (--pass P | --pass-file PATH)
              [--domain D] [--wait SECS] [--hold SECS, default 10] [--no-nla]
exit: 0 session ensured / 1 port wait timeout / 2 connect or auth failure
```

### 6.2 PC agent `api/v1` (base `http://<pc>:32249`)

| Method | Path | Notes |
|--------|------|-------|
| GET | `/v1/status` | `{"online":true,"hostname":"...","os":"windows","uptime":s,"system_uptime_secs":s}` |
| GET | `/v1/stats` | cpu / memory / gpu / disks / network (GB, percent, byte counters) |
| POST | `/v1/shutdown` | `shutdown /s /t 5`, no cancel endpoint |
| GET | `/v1/session/state` | `{"has_interactive":true,"sessions":[{"id":1,"name":"Console","user":"...","state":"Active"}]}` |
| POST | `/v1/command/execute` | `{"command":"...","mode":"INSTANT"\|"LONG_RUNNING"}` |
| GET | `/v1/command/status?taskId=` | `{"status":"RUNNING","taskId":..}` / `{"status":"SUCCESS","output":..}` / `{"status":"FAILED","error":..}` |
| GET | `/v1/command/tasks` | `{"tasks":[{"taskId","command","mode","pid","startedAt","elapsedSecs"}]}` |
| POST | `/v1/command/stop` | `{"taskId":"..."}` kills the whole process tree |

Command semantics:

- **INSTANT** captures stdout+stderr, kills the process tree after **15 s**, keeps up to 256 KB per stream.
- **LONG_RUNNING** starts the process **detached** (`DETACHED_PROCESS` / `setsid`), so it survives the agent;
  it reports `SUCCESS` once the process survived the **3 s** startup grace period.
- Ledger: only live processes are listed, with no limit; finished tasks stay for **10 min / 64 entries** so the
  app can fetch the result, and everything is cleared when the agent or the machine restarts.
- Command string limit: 8192 bytes.

### 6.3 PC agent configuration

Precedence: flags > environment > `config.toml` > defaults.

| Setting | Flag | Environment | config.toml | Default |
|---------|------|-------------|-------------|---------|
| port | `--port` | — | `port` | `32249` |
| token | `--token` | `WOL_AGENT_TOKEN` | `token` | empty → every endpoint except `/api/v1/status` answers 401 |

`config.toml` lookup order: `--config` path → next to the executable → current working directory.
Only top-level `key = "value"` lines are parsed (comments and table headers are ignored).

### 6.4 Security boundaries

- **A token is an access right** — whoever holds `token` can shut the PC down and run arbitrary commands as the service account (`SYSTEM` by default) or as the task owner; whoever holds `rtoken` can wake machines and start an RDP login with the configured credentials.
- **No filter** — commands go to the system shell verbatim (a temporary `.bat` plus `cmd.exe /c` on Windows). Probe read-only first (`sc query`) before a mutating one (`net stop`).
- **Plain text at rest** — the PC `config.toml`, the app's `devices.toml` / `routers.toml` and the exported `ETGC:2:...` string store tokens and passwords in clear text; handle them as secrets and clear the clipboard after importing.
- **Plain HTTP** — no TLS on either side, so keep both endpoints inside the LAN or the EasyTier tunnel; never forward 32249 or `/cgi-bin/rapi`.
- **Credential handling** — `session/create` writes the password to `/tmp/wol-rdp-<ip>.pass` (0600), which the login process consumes and deletes; attempt logs go to `/tmp/wol-rdp-<ip>.log`.

## 7. Build

```powershell
# 1) router-side RDP client (Go edition, the release line: pure-Go cross build, no Docker, ~4.9 MB static aarch64 binary)
.\scripts\build_rdp_login_go.ps1 -Arch arm64   # -> root/usr/share/wolplus/wol-rdp-login (gitignored); legacy Rust build: scripts\build_rdp_login.ps1 (Docker)

# 2) ipk, no OpenWrt buildroot required
py -3 scripts\build_ipk.py         # -> build/luci-app-wolplus_2.2-<ts>_<arch>.ipk
                                    #    plus the stable alias build/luci-app-wolplus_<arch>.ipk
```

`build_ipk.py` first compiles `po/zh_Hans/wolplus.po` into `build/wolplus.zh-cn.lmo` using the pure
python writer `scripts/lmo.py`; the index table is sorted by key hash because the LuCI runtime binary
searches it. For another architecture, the Go build only needs `-Arch <GOARCH>` (arm64/amd64/386/arm/mips/mipsle) plus `WOLPLUS_PKG_ARCH`, e.g.
`$env:WOLPLUS_PKG_ARCH = "x86_64"`.

```powershell
cd wol-agent
go build -ldflags="-s -w" -o wol-agent.exe
```

With the OpenWrt buildroot, add this folder as a feed package. The build system also generates a
separate `luci-i18n-wolplus-zh-cn` package — do not install it together with the released ipk,
which already embeds the translation.

## 8. Troubleshooting

| Symptom | Cause and fix |
|---------|---------------|
| A feature is missing or behaves differently from this document | the three pieces (ipk, wol-agent, app) evolve together; an old build may lack an endpoint or still use a renamed config key — update all three to their latest release and retry |
| App says "Authentication failed. Check the token on both ends" | tokens differ; compare `uci get wolplus.main.rtoken` and `token` in `config.toml` |
| Hollow amber status dot in the LuCI page | an older agent still requires a token for `/status` — update the agent or set the device's Agent Token |
| Page shows offline although the PC is on | missing Agent Token, wrong `ip`/port, or a firewall blocking 32249 |
| Wake does nothing | NIC WOL disabled in BIOS, Windows Fast Startup, or the packet crosses a VLAN boundary |
| Session creation times out | 3389 not listening (Remote Desktop off / TermService stopped), Windows Home has no RDP server, firewall; check `/tmp/wol-rdp-<ip>.log` |
| Another user already owns the session | stock Windows client editions allow one interactive session; multi-session notes in `docs/远程会话创建研究.md` |
| Does a long-running task die with the agent? | No — it is detached. Only the ledger entries are lost on restart |
| Security | plain HTTP with tokens in config files; use it inside the LAN or the EasyTier tunnel, never port-forward it |

## 9. Layout and docs

The annotated source tree lives in
[README.md](README.md#九项目结构与文档). Deep-dive documents (Chinese):

| Document | Content |
|----------|---------|
| `docs/project.md` | detailed design, evolution history, decisions, change list versus upstream |
| `docs/路由器RDP登录组件.md` | protocol essentials of `wol-rdp-login`, build and packaging, pitfalls |
| `docs/远程会话创建研究.md` | option decision matrix, X.224 probing, how the pump root cause was found, RDPWrap concurrency measurements, reading-methodology lessons |
| `docs/从零安装测试.md` | from-scratch install acceptance matrix, issues fixed during that test, leftovers, reproduction commands |

**Changelog**: every tag message summarises the commits between the previous tag and this one, and the GitHub
Release page shows the same text — see [Releases](https://github.com/lymwhen/luci-app-wolplus/releases).

## Acknowledgements

Extended from sundaqiang's wolplus plugin, agent idea after
[animegasan/luci-app-wolplus](https://github.com/animegasan/luci-app-wolplus); session creation built on
[ironrdp](https://github.com/Devolutions/ironrdp), service hosting on [nssm](https://nssm.cc).
