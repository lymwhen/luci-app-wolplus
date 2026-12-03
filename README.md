# luci-app-wolplus（网络唤醒++）

<br>[**简体中文**](README.md) | [English](README_en.md)

<a href="https://github.com/lymwhen/luci-app-wolplus/releases/latest"><img src="https://img.shields.io/github/v/release/lymwhen/luci-app-wolplus?label=release&color=blue"></a>
<a href="https://github.com/lymwhen/luci-app-wolplus/releases"><img src="https://img.shields.io/github/downloads/lymwhen/luci-app-wolplus/total?label=downloads"></a>
<a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-green"></a>

OpenWrt LuCI 插件 + Windows 后台代理 + 路由器内置 RDP 客户端。配合
[EasyTier App](https://github.com/lymwhen/EasyTier/releases) 使用，可在手机上一键完成
**远程开机 → 创建桌面会话 → 执行命令 → 查看性能 → 关机** 的完整链路。

- **路由器只需安装一个 ipk**：唤醒、鉴权接口、会话创建全部内置，**无需 Python、无需 Docker**
- **电脑零改动**：不改注册表、不关 NLA、不停服务、不需要管理员权限，仅需放置一个绿色 `wol-agent.exe`
- **Token 鉴权**：路由器 `rtoken` 与电脑 `token` 独立配置，未配置时对应接口一律 401；唯一例外是电脑 `/api/v1/status`（在线 / 系统 / 开机时间）免鉴权

---

## 一、功能一览

| 功能 | 实现链路 | 前置条件 |
|------|----------|----------|
| 网络唤醒（WOL） | App → 路由器 `rapi/v1/wake` → `etherwake` 魔术包 | 路由器装本插件；网卡 BIOS 开启 WOL |
| 关机后重新开机（冷启动）建会话 | 唤醒 → 等待上线 → `rapi/v1/session/create` | 同上 + 电脑开启远程桌面 |
| 在线状态检测 | App / 路由器 → 电脑 `/api/v1/status`（免鉴权） | 电脑运行 `wol-agent` |
| 远程关机 | App → 电脑 `/api/v1/shutdown`（`shutdown /s /t 5`） | 同上 |
| 硬件性能监控 | App → 电脑 `/api/v1/stats`（CPU/内存/GPU/磁盘/网卡） | 同上 |
| 远程命令执行 | App → 电脑 `/api/v1/command/*` | 同上 + 配置 `token` |
| 后台任务台账 / 停止 | App → 电脑 `/api/v1/command/tasks`、`/command/stop` | 同上 |
| **远程创建桌面会话** | App → 路由器 `rapi/v1/session/create` → `wol-rdp-login` → 3389 | 电脑开启远程桌面（NLA 保持开启） |
| 桌面会话状态 | App → 电脑 `/api/v1/session/state` | 电脑运行 `wol-agent` |
| LuCI 管理页 | 浏览器 `/cgi-bin/luci/admin/services/wolplus` | 登录路由器后台 |

> 关机会在 5 秒后执行且**不可取消**；命令执行**没有高危命令黑名单**，请自行确认配置的命令安全。

---

## 二、架构

```
                         ┌────────────────────────── OpenWrt 路由器 ─────────────────────────┐
                         │  LuCI 页面  admin/services/wolplus  （设备列表 / Agent 下载 / 令牌）│
   EasyTier App          │        │ 读 UCI / etherwake                                        │
  ┌──────────┐  rapi/v1  │  /www/cgi-bin/rapi  ←─ Bearer rtoken（uci: wolplus.main.rtoken）   │
  │  手机 /  │──────────▶│     ├─ POST wake           → /usr/bin/etherwake -i <iface> -b <mac> │
  │  桌面端  │  HTTP     │     ├─ POST session/create → flock + /usr/share/wolplus/            │
  └──────────┘           │     │                                  wol-rdp-login ──3389──┐     │
                         │     └─ GET  session/log        → /tmp/wol-rdp-<ip>.log tail   │     │
                         └───────────────────────────────────────────────────────────────┼─────┘
                                                                                         │
                         ┌────────────────────────── Windows 电脑 ──────────────────────▼─────┐
   EasyTier App          │  wol-agent.exe（nssm 服务 WolAgent，监听 :32249）                    │
  ┌──────────┐  api/v1   │  config.toml → token（Bearer，全部接口生效）                          │
  │  手机 /  │──────────▶│  GET  /status  /stats  /session/state  /command/tasks                │
  │  桌面端  │  HTTP     │  POST /shutdown  /command/execute  /command/stop                      │
  └──────────┘           │  GET  /command/status?taskId=                                        │
                         └──────────────────────────────────────────────────────────────────────┘
```

跨网段/异地访问时，App 的 WOL 请求走 EasyTier 的 SOCKS5 代理转发到家里内网，因此**路由器与电脑都只需要局域网 IP**，不需要公网 IP 或端口映射。组网配置需包含 `socks5_proxy = "socks5://0.0.0.0:32259"`。

---

## 三、组件

| 组件 | 运行位置 | 说明 |
|------|----------|------|
| `luci-app-wolplus` ipk | 路由器 | LuCI 页面 + `rapi/v1` 路由器代理 + `wol-rdp-login` 静态 RDP 客户端 + 简体中文翻译 |
| `wol-agent.exe` | 每台电脑 | Go 编写的单文件服务（约 6.8 MB），提供 `api/v1` 接口 |
| `nssm` | 每台电脑 | 把 `wol-agent.exe` 注册为 Windows 服务（开机自启、崩溃自拉起） |
| EasyTier App | 手机 / PC | 用户界面与配置入口（电脑页 `devices.toml`、路由器页 `routers.toml`） |

---

## 四、安装

### 4.1 路由器：安装 ipk

依赖 `etherwake`、`curl`、`lua-cjson` 由 opkg 自动解析安装（ImmortalWrt / OpenWrt 官方源均有）。

```bash
# 方式 A：路由器直接下载（推荐，链接恒定指向最新版）
wget -O /tmp/wolplus.ipk \
  https://github.com/lymwhen/luci-app-wolplus/releases/latest/download/luci-app-wolplus_aarch64_cortex-a53.ipk
opkg install /tmp/wolplus.ipk

# 方式 B：从电脑推送本地构建的包（文件名含构建时间戳）
scp build/luci-app-wolplus_2.2-*_aarch64_cortex-a53.ipk root@192.168.2.1:/tmp/
ssh root@192.168.2.1 "opkg install /tmp/luci-app-wolplus_2.2-*.ipk"
```

安装脚本会自动完成：

1. 释放 `/www/cgi-bin/rapi` 与 `/usr/share/wolplus/wol-rdp-login` 并置为可执行；
2. 创建 `wolplus.main`（`config api 'main'`）配置节；
3. 为 uhttpd 注册 `.lua=/usr/bin/lua` CGI 解释器（幂等，已存在则跳过）；
4. 清理 LuCI 索引缓存并重启 uhttpd。

安装后浏览器打开 **服务 → 网络唤醒（Wake on LAN）** 即可看到卡片式设备页；
简体中文翻译已随包内置（`/usr/lib/lua/luci/i18n/wolplus.zh-cn.lmo`），随浏览器语言自动生效，无需另装 i18n 包。

> **架构**：Release 中的 ipk 为 `aarch64_cortex-a53`（内含该架构的静态 RDP 客户端）。其他 CPU 架构见 [§7 构建](#七构建)。
> **升级**：`opkg install` 同包名即覆盖；`/etc/config/wolplus` 已作为 conffile 保留用户配置（升级时可能生成 `/etc/config/wolplus-opkg`，可删除）。
> **卸载**：`opkg remove luci-app-wolplus`（设备配置与令牌会保留在 `/etc/config/wolplus`）。

### 4.2 路由器：设置 App 令牌 `rtoken`

页面 **「App API 令牌」** 卡片 → 填入任意随机串 → 保存；等价命令：

```bash
uci set wolplus.main.rtoken='<rapi 令牌>' && uci commit wolplus
curl -s -H 'Authorization: Bearer <rapi 令牌>' http://127.0.0.1/cgi-bin/rapi/v1/status
# {"service":"wolplus","online":true,"version":"2.2","devices":2}
```

未设置 `rtoken` 时 `rapi/v1/*` 全部返回 401，接口不会暴露任何信息。

### 4.3 电脑：安装 wol-agent

```powershell
# 1) 放置文件（固定目录，服务账户可访问）
mkdir C:\wol-agent
#    下载 https://github.com/lymwhen/luci-app-wolplus/releases/latest/download/wol-agent.exe
#    放入 C:\wol-agent\

# 2) 写配置：token 必须与 App devices.toml 中该设备的 token 一致
Set-Content C:\wol-agent\config.toml 'port = "32249"'
Add-Content   C:\wol-agent\config.toml 'token = "<wol-agent 令牌>"'

# 3) 注册为服务（管理员 PowerShell，需先安装 nssm：https://nssm.cc/download）
nssm install WolAgent "C:\wol-agent\wol-agent.exe"
nssm set WolAgent AppDirectory "C:\wol-agent"
nssm set WolAgent Start SERVICE_AUTO_START
nssm start WolAgent

# 4) 验证（服务以 SYSTEM 运行，监听 0.0.0.0:32249）
curl.exe -s -H "Authorization: Bearer <wol-agent 令牌>" http://127.0.0.1:32249/api/v1/status
# {"online":true,"hostname":"DESKTOP-XXXX","os":"windows","uptime":123,"system_uptime_secs":4567}
```

开启远程桌面（会话创建功能需要）：`系统属性 → 远程 → 允许远程连接到此计算机`。
Windows **Home 版没有 RDP 服务端**，无法使用会话创建，其余功能不受影响。

### 4.4 路由器页面：登记设备（可选）

LuCI 页面负责的是**设备清单与控制面**：增删改与排序设备、唤醒、查看在线状态、远程关机，以及设置 `rtoken`
和下载 Agent。**Agent 令牌**只被远程关机需要：未填写时该电脑的关机按钮为灰色，在线状态照常显示（`/api/v1/status` 免鉴权）。
命令执行、后台任务台账、性能图表与创建桌面会话都由 App 直接调用两端接口完成，页面不提供这些入口。
App 侧的设备清单在 `devices.toml` 里维护，两边相互独立、可只配一边（页面固定使用 32249 端口）。

---

## 五、App 侧配置（devices.toml / routers.toml）

两份配置各自独立：**电脑页**右上角维护 `devices.toml`（`[[device]]`，含每台电脑自己的命令清单与代理令牌），
**路由器页**右上角维护 `routers.toml`（`[[router]]`，含后台账号与 `rtoken`）。两边都可用设置页一键导出/导入。

```toml
# devices.toml —— 「电脑」页右上角
[[device]]
name = "3070"
mac = "AA:BB:CC:DD:EE:FF"
ip = "192.168.2.2"
interface = "br-lan"
router_ip = "192.168.2.1"
agent_port = 32249
token = "<wol-agent 令牌>"
rdp_user = "<Windows 用户名>"
rdp_password = "<Windows 登录密码>"
commands = [
  { name = "Ping", command = "ping -n 4 127.0.0.1", mode = "INSTANT" },           # 即时类
  { name = "Nginx", command = "D:\\tools\\nginx\\nginx.exe", mode = "LONG_RUNNING" }, # 服务类
  { name = "Orca", command = "schtasks /Run /TN WolAgent-Orca", mode = "INSTANT" },  # 应用类
]

# routers.toml —— 「路由器」页右上角
[[router]]
name = "主路由"
ip = "192.168.2.1"
username = "root"
password = "<OpenWrt 登录密码>"
rtoken = "<rapi 令牌>"
```

### 5.1 `[[device]]` 参数（devices.toml，「电脑」页右上角）

| 字段 | 必填 | 说明 |
|------|------|------|
| `name` | 否 | 设备显示名称 |
| `mac` | **是** | 魔术包目标网卡 MAC，缺失则整条设备被忽略 |
| `ip` | 状态/命令必填 | 电脑局域网 IP，用于访问 `api/v1` |
| `interface` | 否 | 路由器发唤醒包的网口，默认 `br-lan` |
| `router_ip` | 唤醒必填 | 该电脑所属路由器 IP（对应 `[[router]].ip`） |
| `agent_port` | 否 | 电脑代理端口，默认 `32249`（**LuCI 页面固定用 32249**，自定义端口仅 App 支持） |
| `token` | **是** | 电脑代理全部接口的 Bearer 令牌，需与 `config.toml` 的 `token` 一致 |
| `rdp_user` / `rdp_password` | 会话功能必填 | 创建会话时经路由器登录所用的 Windows 凭据 |
| `commands` | 否 | 该设备的自定义命令内联表数组（见 5.3）；**每台电脑独立** |

### 5.2 `[[router]]` 参数（routers.toml，「路由器」页右上角）

| 字段 | 必填 | 说明 |
|------|------|------|
| `name` | 否 | 路由器显示名称 |
| `ip` | **是** | 路由器局域网 IP |
| `username` / `password` | LuCI 管理页必填 | OpenWrt 登录凭据（App 内嵌 LuCI 自动登录） |
| `rtoken` | **是** | `rapi/v1` 全部接口的 Bearer 令牌，需与 `wolplus.main.rtoken` 一致 |

### 5.3 自定义命令字段

| 字段 | 说明 |
|------|------|
| `name` | 命令名称（列表主标题） |
| `command` | 命令行字符串，交由系统 shell 解释（Windows 为 `cmd /c`） |
| `mode` | `INSTANT` 前台执行并回传输出（⚡）/ `LONG_RUNNING` 脱离父进程后台运行（🖥） |

命令的增删改也可在 App「管理命令」面板完成，保存时**直接写回 `devices.toml`**，便于整体导出分享。

### 5.4 命令的三种用法

电脑代理运行在**服务会话（Session 0）**里，所以「命令怎么写」取决于你要的结果形态：

| 类型 | `mode` | 示例 | 说明 |
|------|--------|------|------|
| 即时类 | `INSTANT` | `ping -n 4 127.0.0.1`、`sc query Emby`、`net start Emby`、`ipconfig /all` | 自行结束、要拿回显日志；代理 15 秒超时强杀进程树 |
| 服务类 | `LONG_RUNNING` | `D:\tools\nginx\nginx.exe`、`C:\emby\EmbyServer.exe -nointeractive` | 需要常驻但不需要桌面；以脱离父进程方式启动，代理退出后仍在运行，进入后台任务台账可停止 |
| 应用类（GUI） | **`INTERACTIVE`** | `C:\Users\me\AppData\Local\Programs\orca\Orca.exe` | 图形界面必须落在用户交互会话，代理直接起的窗口看不见。代理复制该用户的登录令牌并用 `CreateProcessAsUser` 把进程投进桌面会话，环境与双击一致；整棵命令树进后台任务台账，可在 App 里停止 |

应用类三条要点：

- 命令即 exe 完整路径（可带参数）；**路径含空格时必须先用英文双引号整体包住可执行文件**，否则报 `is not recognized`。
- 退出码 `3` 属正常：单实例程序（如 Orca）把请求转交给已运行实例后自身退出，窗口已被唤起。
- 没有交互会话就没有可投递的桌面，冷启动顺序必须是 **开机 → 在线 → 会话 → 起应用**；代理需 `SeTcbPrivilege`（默认 LocalSystem 即满足）。

> **过时方案**：早期以 Windows 计划任务作跳板（先注册 `WolAgent-<短名>`，App 端仍用 `INSTANT` 执行 `schtasks /Run`）。
> 它已被 `INTERACTIVE` 取代，App 不再提供任何相关入口或提示；研究记录与注册步骤保留在
> [EasyTier `docs/远程GUI启动.md`](https://github.com/lymwhen/EasyTier/blob/main/docs/远程GUI启动.md) 的「过时方案」一节。

---

## 六、接口参考

除 `/api/v1/status` 外的接口只接受 `Authorization: Bearer <token>`；不匹配一律 `401`。

### 6.1 路由器代理 `rapi/v1`（基址 `http://<router>/cgi-bin/rapi`）

| 方法 | 路径 | 请求体 / 参数 | 响应 |
|------|------|---------------|------|
| GET | `/v1/status` | — | `{"service":"wolplus","online":true,"version":"2.2","devices":2}` |
| POST | `/v1/wake` | `{"mac":"AA:BB:...","iface":"br-lan"}` | `{"success":true,"action":"wake","mac":"...","message":"etherwake 输出"}` |
| POST | `/v1/session/create` | `{"ip":"192.168.2.2","user":"<用户名>","pass":"***","wait":20}` | `{"success":true,"action":"session/create","ip":"...","message":"login attempt started"}` |
| GET | `/v1/session/log?ip=` | — | `{"log":"/tmp/wol-rdp-<ip>.log 末尾 2000 字节"}` |

- `wake`：MAC 必须为 `xx:xx:...` 或 `xx-xx-...`，`iface` 仅允许字母数字 `. -`，非法输入返回 400。
- `session/create`：**异步**，立即返回；同一主机用 `flock` 串行，密码写入一次性 `/tmp/wol-rdp-<ip>.pass`（0600，执行后删除），日志写 `/tmp/wol-rdp-<ip>.log`。`wait` 上限 300 秒。
- 所有路径必须位于 `/cgi-bin/rapi/v1/` 下，否则 404；方法不符返回 405。

`wol-rdp-login` 命令行（可在路由器上手动排查）：

```
wol-rdp-login --host IP [--port 3389] --user USER (--pass P | --pass-file PATH)
              [--domain D] [--wait SECS] [--hold SECS, default 10] [--no-nla]
退出码：0 会话已确保存在 / 1 端口等待超时 / 2 连接或认证失败
```

### 6.2 电脑代理 `api/v1`（基址 `http://<pc>:32249`）

| 方法 | 路径 | 说明 / 响应 |
|------|------|-------------|
| GET | `/v1/status` | `{"online":true,"hostname":"...","os":"windows","uptime":秒,"system_uptime_secs":秒}` |
| GET | `/v1/stats` | `{"cpu":{model,cores,usage_percent},"memory":{total_gb,used_gb,usage_percent,ddr_type,speed_mhz},"gpu":{...}（无独显时为 null）,"disks":[...],"network":[...]}` |
| POST | `/v1/shutdown` | 5 秒后关机，`{"success":true,"action":"shutdown","delay":5,"message":"..."}`（无取消接口） |
| GET | `/v1/session/state` | `{"has_interactive":true,"sessions":[{"id":1,"name":"Console","user":"...","state":"Active"}]}` |
| POST | `/v1/command/execute` | 请求 `{"command":"...","mode":"INSTANT"\|"LONG_RUNNING"}`；响应见下 |
| GET | `/v1/command/status?taskId=` | 轮询任务：`{"status":"RUNNING","taskId":..}` / `{"status":"SUCCESS","output":..}` / `{"status":"FAILED","error":..}` |
| GET | `/v1/command/tasks` | 存活任务台账 `{"tasks":[{"taskId","command","mode","pid","startedAt","elapsedSecs"}]}` |
| POST | `/v1/command/stop` | 请求 `{"taskId":"..."}`，按进程树终止；`{"status":"SUCCESS"}` |

命令执行语义：

- **INSTANT**：捕获 stdout+stderr；**15 秒超时强杀**整棵进程树并返回 `FAILED`；输出每流最多保留 256 KB（超出截断）。
- **LONG_RUNNING**：以 **DETACHED_PROCESS（Windows）/ setsid（类 Unix）** 启动，代理退出或电脑注销后进程仍存活；启动宽限期 **3 秒**内进程未退出即返回 `SUCCESS`。
- 台账：只列**仍在运行**的进程，数量不设上限；已结束任务为供轮询取结果保留 **10 分钟 / 最多 64 条**；agent 或电脑重启即清零。
- 单条命令长度上限 8192 字节。

### 6.3 电脑代理配置优先级

命令行参数 > 环境变量 > 配置文件 > 默认值：

| 配置项 | 命令行 | 环境变量 | config.toml | 默认 |
|--------|--------|----------|-------------|------|
| 端口 | `--port` | — | `port` | `32249` |
| 令牌 | `--token` | `WOL_AGENT_TOKEN` | `token` | 空（此时除 `/api/v1/status` 外全部 401） |

`config.toml` 查找顺序：`--config` 指定路径 → 可执行文件同级 → 进程工作目录。
解析器只支持顶层 `key = "value"`（`#` 注释、表头会被忽略）。

### 6.4 安全边界

- **令牌即权限**：持有 `token` 者可让电脑关机、以服务账户（默认 `SYSTEM`）或任务归属用户身份执行任意命令；持有 `rtoken` 者可唤醒电脑、并以配置的用户凭据发起 RDP 登录创建会话。
- **无黑名单**：命令原样交给系统 shell 执行（Windows 为临时 `.bat` + `cmd.exe /c`），请自行约束清单内容；建议先用即时模式做只读试探（`sc query`）再执行变更类命令（`net stop`）。
- **明文存储**：电脑侧 `config.toml`、App 的 `devices.toml` / `routers.toml` 以及导出的 `ETGC:2:...` 字符串都以明文保存令牌与密码，请按敏感信息管理，导入完成后清掉剪贴板残留。
- **明文传输**：两端都是 HTTP 无 TLS，仅适用于内网或 EasyTier 隧道；不要把 32249 端口或 `/cgi-bin/rapi` 映射到公网。
- **凭据消费**：`session/create` 把密码写入 `/tmp/wol-rdp-<ip>.pass`（0600），由登录进程读取后立即删除；尝试日志落在 `/tmp/wol-rdp-<ip>.log`。

---

## 七、构建

### 7.1 ipk（Windows / Linux，Go 版免 Docker）

```powershell
# 1) 交叉编译路由器内置的 RDP 客户端（Go 版主线，纯 Go 交叉编译免 Docker，aarch64 静态二进制约 4.9 MB）
.\scripts\build_rdp_login_go.ps1 -Arch arm64   # 产物：root/usr/share/wolplus/wol-rdp-login（已 gitignore）

# 2) 打包 ipk（无需 OpenWrt 构建系统）
py -3 scripts\build_ipk.py           # 产物：build/luci-app-wolplus_<ver>_<arch>.ipk
                                      # 另存稳定别名：build/luci-app-wolplus_<arch>.ipk
```

`build_ipk.py` 会先用 `scripts/lmo.py` 把 `po/zh_Hans/wolplus.po` 编译成
`build/wolplus.zh-cn.lmo` 一并打进包内（纯 Python 实现，索引按 key 哈希升序排列以满足
LuCI 运行时的二分查找）。换架构时 Go 版只需改 `-Arch <GOARCH>` 参数与
`WOLPLUS_PKG_ARCH` 环境变量（arm64/amd64/386/arm/mips/mipsle 皆可）；Rust 老路线（`build_rdp_login.ps1`，需 Docker）换架构还需更换镜像的 musl 目标。例如：

```powershell
$env:WOLPLUS_PKG_ARCH = "x86_64"
.\scripts\build_rdp_login_go.ps1 -Arch amd64
py -3 scripts\build_ipk.py
```

### 7.2 wol-agent（需要 Go 1.23+）

```powershell
cd wol-agent
go build -ldflags="-s -w" -o wol-agent.exe      # 约 6.8 MB
upx --best wol-agent.exe                        # 可选压缩
```

### 7.3 OpenWrt 构建系统

将本目录作为 feed 包放入 `package/`，`make package/luci-app-wolplus/compile`。
注意 `Makefile` 的 `LUCI_PKGARCH` 与内置二进制架构必须一致；构建系统另外还会生成
`luci-i18n-wolplus-zh-cn` 翻译子包（本仓库发布的 ipk 已内置翻译，两者不要同时安装）。

---

## 八、常见问题

| 现象 | 原因与处理 |
|------|-----------|
| 某功能不存在 / 接口行为与文档对不上 | 三件套（ipk、wol-agent、App）同步演进，旧版本可能缺少接口或仍用改名前的配置项；请先把三者都升级到各自最新 Release 再复现 |
| App 提示「认证失败，请检查两端配置」 | 两端 token 不一致，或 LuCI 页面未设置 `rtoken`。可对照 `uci get wolplus.main.rtoken` 与电脑 `config.toml` 的 `token` |
| LuCI 页面设备状态为**空心橙环** | 该电脑运行的是旧版 Agent（status 仍要令牌）：升级 Agent，或为其填写 Agent 令牌 |
| 页面显示离线但电脑开着 | 未填 Agent 令牌（全部接口需鉴权），或 `ip`/端口不对、防火墙拦 32249 |
| 唤醒后没有反应 | BIOS/UEFI 未启用网卡 Wake-on-LAN、Windows「快速启动」干扰、跨 VLAN 需定向广播唤醒包 |
| 创建会话超时 | 3389 未监听（未开远程桌面 / TermService 停止）、Windows Home 无 RDP 服务端、防火墙拦 3389；查 `/tmp/wol-rdp-<ip>.log` |
| 已有其他用户会话时创建失败 | 未安装 RDPWrap 类多会话补丁时，Windows 客户端版只允许一个交互会话；多会话方案见 `docs/远程会话创建研究.md` |
| 长期任务在代理退出后消失？ | 不会。进程以脱离父进程方式创建；但台账记录会随代理重启清零 |
| 想临时验证唤醒包内容 | `etherwake -D -i br-lan -b AA:BB:CC:DD:EE:FF`（`-D` 仅打印不发送） |
| 安全 | 接口为明文 HTTP，令牌明文存于电脑 `config.toml` 与 App 的 `devices.toml` / `routers.toml`；建议仅在内网或 EasyTier 隧道内使用，不要把 32249 / cgi-bin 端口映射到公网 |

---

## 九、项目结构与文档

```
luci-app-wolplus/
├── Makefile                        # OpenWrt 构建系统描述（luci.mk）
├── luasrc/
│   ├── controller/wolplus.lua      # LuCI 路由与页面端点（11 个）
│   ├── model/cbi/wolplus.lua       # CBI 模型（向后兼容，模板模式不使用）
│   └── view/wolplus/index.htm      # 主页面：Material Design 卡片 UI + CSS + JS
├── po/zh_Hans/wolplus.po           # 简体中文翻译源文件（打包时编译为 .lmo）
├── root/
│   ├── etc/config/wolplus          # UCI 默认配置（config api 'main'）
│   ├── etc/uci-defaults/…          # 首次启动兜底（CGI 权限、lua 解释器、api 节）
│   ├── usr/share/rpcd/acl.d/…      # rpcd ACL
│   └── www/cgi-bin/rapi            # 路由器代理：token 鉴权的 Lua CGI（rapi/v1）
├── wol-agent/                      # 电脑端代理（Go）
│   ├── main.go                     # status / stats / shutdown / session/state + 鉴权
│   ├── commands.go                 # 命令执行 + 任务台账 + config.toml
│   ├── process_windows.go          # DETACHED_PROCESS 启动、进程树终止
│   ├── sessions_windows.go         # WTS 会话枚举
│   └── install.bat                 # nssm 服务注册脚本
├── wol-rdp/                        # 路由器内置 RDP 登录客户端 · Rust 版（ironrdp 静态链接，需 Docker，历史路线）
├── wol-rdp-go/                     # 路由器内置 RDP 登录客户端 · Go 版（grdp 纯 Go 交叉编译，现行发布主线）
├── scripts/
│   ├── build_rdp_login_go.ps1      # Go 交叉编译 wol-rdp-login（免 Docker，首选）
│   ├── build_rdp_login.ps1         # Docker 交叉编译 wol-rdp-login（Rust 路线）
│   ├── build_ipk.py                # 免构建系统打包 ipk（含 .lmo 生成）
│   └── lmo.py                      # 纯 Python LuCI LMO 读写 + .po 解析
└── docs/
    ├── project.md                  # 详细设计、演进与变更清单
    ├── 路由器RDP登录组件.md         # wol-rdp-login 实现、构建、踩坑
    ├── 远程会话创建研究.md          # 方案判决矩阵、根因发现过程、实测数据
    └── 从零安装测试.md             # 全新安装验收记录与结论
```

### 深入阅读

| 文档 | 内容 |
|------|------|
| `docs/project.md` | 详细设计、演进历史、决策理由与相对上游的变更清单 |
| `docs/路由器RDP登录组件.md` | `wol-rdp-login` 的协议实现要点、构建与打包、踩坑记录 |
| `docs/远程会话创建研究.md` | 候选方案判决矩阵、X.224 探测方法、pump 根因的发现过程、RDPWrap 并发实测、判读方法论教训 |
| `docs/从零安装测试.md` | 全新安装验收的结果矩阵、本次修复的问题清单、遗留建议与复现命令 |

**更新记录**：每个 Tag 的 Message 就是「上一个 Tag → 本次 Tag」的变更汇总，GitHub Release 页面直接展示同一份内容，
见 [Releases](https://github.com/lymwhen/luci-app-wolplus/releases)。

## 致谢

基于 [sundaqiang/openwrt-packages](https://github.com/sundaqiang/openwrt-packages) 的 wolplus 插件扩展，
唤醒/关机 Agent 思路参考 [animegasan/luci-app-wolplus](https://github.com/animegasan/luci-app-wolplus)；
远程会话创建能力基于 [ironrdp](https://github.com/Devolutions/ironrdp) 与 [nssm](https://nssm.cc)。
