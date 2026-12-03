# luci-app-wolplus — 项目文档

OpenWrt LuCI 远程开机插件 + Windows 后台 Agent，同时为 [EasyTier](../../../projectsAlpha/EasyTier/) 移动端 App 提供 WOL API 服务。

## 目录

1. [项目定位](#项目定位)
2. [架构总览](#架构总览)
3. [Luci App 设计](#luci-app-设计)
4. [Windows Agent 设计](#windows-agent-设计)
5. [EasyTier 集成](#easytier-集成)
6. [设计决策记录](#设计决策记录)
7. [构建与打包](#构建与打包)
8. [测试与验证](#测试与验证)

---

## 项目定位

### 两个使用场景

| 场景 | 用户 | 访问方式 |
|------|------|---------|
| **OpenWrt 路由器 Web 管理** | 路由器管理员 | 浏览器访问 `/cgi-bin/luci/admin/services/wolplus` |
| **EasyTier 移动端 App** | EasyTier 用户 | App 内通过 TOML 配置设备，通过路由器 CGI 和 Agent HTTP 操作 |

### 功能矩阵

| 功能 | Luci Web | EasyTier App |
|------|---------|-------------|
| 唤醒 (Magic Packet) | ✓ 按钮 | ✓ 通过路由器 CGI |
| 在线状态 | ✓ 30s 轮询 | ✓ 30s 轮询 + 手动刷新 |
| 远程关机 | ✓ 按钮 | ✓ 直接调 Agent |
| 设备管理 (增删改) | ✓ 完整 | ✓ TOML 配置 |
| 排序 | ✓ 上移/下移 | ✗ 按状态排序 |
| 硬件性能监控 | ✗ | ✓ 通过 Agent stats 端点 |

---

## 架构总览

```
┌──────────────────────────── OpenWrt Router ────────────────────────────┐
│                                                                       │
│  ┌─────────────────────┐      ┌──────────────────────────────────┐   │
│  │ LuCI Web（浏览器）   │      │ EasyTier App（Android / 桌面）     │   │
│  │ /admin/services/    │      │  ├─ rapi/v1/*  → 路由器代理        │   │
│  │   wolplus           │      │  └─ api/v1/*   → 直连电脑 Agent    │   │
│  └────────┬────────────┘      └───────────────┬──────────────────┘   │
│           │ CSRF token（query）                │ Bearer rtoken        │
│  ┌────────▼──────────────────┐   ┌────────────▼──────────────────┐   │
│  │ controller/wolplus.lua    │   │ /www/cgi-bin/rapi（Lua CGI）   │   │
│  │  awake / status(_all) /   │   │  GET  v1/status               │   │
│  │  shutdown / add / delete /│   │  POST v1/wake    → etherwake  │   │
│  │  move_up / move_down /    │   │  POST v1/session/create       │   │
│  │  set_token / (get|set)_   │   │       → flock + wol-rdp-login │   │
│  │  rapi_token               │   │  GET  v1/session/log          │   │
│  └───────────────────────────┘   └───────────────────────────────┘   │
│  依赖: etherwake（魔术包）、curl（调 Agent）、lua-cjson（CGI JSON）      │
│  内置: /usr/share/wolplus/wol-rdp-login（Rust 静态）、zh-cn .lmo       │
└───────────────────────────────┬───────────────────────┬───────────────┘
                    Magic Packet (L2)              HTTP (L3, 3389/32249)
                                        ┌────────────────────────────────┐
                                        │ wol-agent.exe（Go，:32249，     │
                                        │ nssm 服务 WolAgent，全部接口     │
                                        │ Bearer token）                  │
                                        │  GET  /api/v1/status           │
                                        │  GET  /api/v1/stats            │
                                        │  POST /api/v1/shutdown         │
                                        │  GET  /api/v1/session/state    │
                                        │  POST/GET /api/v1/command/*    │
                                        └────────────────────────────────┘
```

### 数据流

| 操作 | 触发方 | 路径 | 目标 |
|------|--------|------|------|
| 唤醒 | Luci Web / EasyTier | 路由器 → etherwake → Magic Packet (L2) | 目标 PC 网卡 |
| 状态 | Luci Web | 路由器 curl → Agent HTTP | Agent |
| 状态 | EasyTier | App httpGet → Agent HTTP (直连) | Agent |
| 关机 | Luci Web | 路由器 curl → Agent HTTP | Agent |
| 关机 | EasyTier | App httpPost → Agent HTTP (直连) | Agent |
| 硬件监控 | EasyTier | App httpGet → Agent HTTP `/api/v1/stats` (直连) | Agent |

---

## Luci App 设计

### 技术栈

- **后端**：Lua (Luci controller)，通过 UCI cursor 读写 `/etc/config/wolplus`
- **前端**：Luci `template()` 模式，内联 CSS + JS，零外部依赖
- **图标**：内联 SVG (Feather Icons 风格，`currentColor`)
- **通信**：XMLHttpRequest (XHR shim，因模板模式不加载 `cbi.js`)

### 页面布局

```
┌──────────────────────────────────────────────┐
│  + 添加设备                            ▼     │  ← 折叠表单卡片
│  ┌──────────────────────────────────────────┐│
│  │ 💻 安装 Windows Agent            [展开] ││  ← 表单内嵌，默认折叠
│  │ ─────────────────────────────────────── ││
│  │ Name: [____]  MAC: [Quick pick ▼]       ││
│  │ Interface: [▼]  IP: [Quick pick ▼]      ││
│  │                     [取消] [添加]        ││
│  └──────────────────────────────────────────┘│
│                                              │
│  ┌────────────────────────────────────┐ ─┐   │
│  │ ●  My PC                     ⚡ ⏻ ⋮ │  │   │  ← 设备卡片
│  │    192.168.1.100                   │  │   │     (宽屏2列)
│  └────────────────────────────────────┘ ─┘   │
│  ┌────────────────────────────────────┐      │
│  │ ●  Office Laptop            ⚡ ⏻ ⋮ │      │
│  │    192.168.1.101                   │      │
│  └────────────────────────────────────┘      │
└──────────────────────────────────────────────┘
```

⋮ 按钮展开菜单：上移 / 下移 / 删除。

### UI 设计原则

- **Material Design** 风格：卡片阴影、8px 圆角、状态过渡动画
- **响应式**：默认单列，≥700px 双列网格；≤520px 表单单列 + 按钮换行
- **折叠表单**：默认隐藏，点击标题展开/收起，与卡片列表分离
- **表单内嵌 Agent 说明**：表单顶部折叠区，展开后展示下载按钮 + nssm 安装命令
- **低频操作收合**：上移/下移/删除收入 ⋮ 菜单，点击展开下拉面板
- **彩色状态点**：🟢 在线 / ⚪ 离线 / 🟠 开机中闪烁 / 🔴 关机中闪烁
- **彩色图标按钮**：唤醒绿色(#388e3c)、关机红色(#c62828)、菜单灰色(#9e9e9e)
- **暗色模式**：CSS 自定义属性 + `@media (prefers-color-scheme: dark)` 自动适配
- **移动端后台恢复**：`visibilitychange` + `pageshow` + `focus` 三重事件监听
- **Luci 主题色**：下载按钮等交互元素使用 `var(--primary)` 自动跟随主题
- **无外部依赖**：所有 CSS 内联，图标使用内联 SVG

### 图标系统

五枚 Feather Icons 风格内联 SVG，`viewBox="0 0 24 24"`，`currentColor` 自动匹配按钮颜色：

| 图标 | 用途 | SVG |
|------|------|-----|
| 唤醒 | 闪电形状 | `<polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/>` |
| 关机 | 电源符号 | 圆弧路径 + 竖线 |
| 删除 | X 形交叉线 | 两条交叉 line |
| Windows 徽标 | Agent 安装入口 | 四格 `<rect>` |
| 菜单 | 展开更多操作 | 三点纵排 `<circle>` x3 |

### 设备排序机制

每个设备有 `order` 整数字段，存储在 UCI 配置中。

- **添加**：自动分配 `max(existing_orders) + 1`
- **上移**：与 order 值相邻的上一设备交换 order
- **下移**：与 order 值相邻的下一设备交换 order
- **前端**：`swapCards()` 直接交换 DOM 节点，立即生效无需刷新
- **迁移**：首次加载时检测旧设备（order=0），按当前列表顺序分配 1, 2, 3...

### 状态检测与轮询

**轮询策略**：

| 场景 | 间隔 | 行为 |
|------|------|------|
| 页面空闲 | 30s | 全量轮询所有设备 |
| 点击唤醒后 | 5s | 快速轮询该设备，最多 150s |
| 点击关机后 | 5s | 快速轮询该设备，最多 150s |
| 等待期间 | — | 状态保持闪烁，不降级 |

**pollOne 保护规则**：

| 状态 | agent 在线 | agent 离线 |
|------|-----------|-----------|
| `g_waking` | 变绿 + clearWaking | **忽略**（保持橙闪） |
| `g_shutting` | **忽略**（保持红闪） | 变灰 + clearShutting |
| 空闲 | 变绿 | 变灰 |

### Agent 下载入口

Agent 安装入口位于「添加设备」表单顶部，默认折叠。

- **下载链接**：`https://github.com/lymwhen/luci-app-wolplus/releases/latest/download/wol-agent.exe`
  —— 二进制自 2f52a32 起不再入库，故一律走 Release 资产；`latest/download/<固定名>` 保证页面链接永不失效
- **安装说明**：nssm 命令以浅色代码块展示，并已同步"固定目录 + config.toml(token) + nssm"三步
- **安装说明**：nssm 命令以浅色代码块展示
- **设计理由**：「先装 Agent 再加设备」的心智模型，且在表单顶部自然可见

### 暗色模式

通过 CSS 自定义属性实现，13 个变量覆盖所有组件：

```css
.md-app {
    --md-bg-card: #fff;           /* → dark: #1e1e1e */
    --md-bg-card-alt: #fafafa;    /* → dark: #252525 */
    --md-bg-input: #fff;          /* → dark: #2a2a2a */
    --md-text-primary: #212121;   /* → dark: #e0e0e0 */
    --md-text-secondary: #757575; /* → dark: #9e9e9e */
    --md-border: #e0e0e0;         /* → dark: #424242 */
    /* ... 等 */
}
@media (prefers-color-scheme: dark) {
    .md-app { /* 覆盖为暗色值 */ }
}
```

语义色（唤醒绿 #388e3c、关机红 #c62828、状态圆点色）保留不变，双模式均适用。

### UCI 配置格式 (`/etc/config/wolplus`)

```
config macclient '<uuid>'
    option name     'My PC'
    option macaddr  'AA:BB:CC:DD:EE:FF'
    option maceth   'br-lan'
    option ipaddr   '192.168.1.100'
    option order    '1'
```

---

## Windows Agent 设计

### 技术选型

- **语言**：Go 1.23+（`go.mod` 声明 1.23）
- **依赖**：[gopsutil v4](https://github.com/shirou/gopsutil)（CPU/内存/磁盘/网络采集）、`wmic`（Windows 内置，GPU/网卡/SMBIOS 查询）
- **二进制大小**：9.4 MB（`go build -ldflags="-s -w"`，UPX 可选）
- **内存占用**：~3-5MB
- **部署**：nssm 注册为 Windows Service，开机自启

### API 规范

```
GET  /api/v1/status
  → 200 {"online":true,"hostname":"DESKTOP-ABC","os":"windows","uptime":3600,
         "system_uptime_secs":432000}
  → uptime 是 Agent 进程运行时间；system_uptime_secs 是操作系统运行时间

GET  /api/v1/stats
  → 200 {"cpu":{...},"memory":{...},"gpu":{...},"disks":[...],"network":[...]}
  → 实时硬件性能数据（CPU 型号/使用率、内存总量/DDR 类型/频率、GPU 型号/显存、
       磁盘分区/读写速率、网卡硬件描述/流量）

POST /api/v1/shutdown        （需 Bearer token）
  → 200 {"success":true,"action":"shutdown","delay":5,"message":"System will shutdown in 5 seconds"}
  → 执行 shutdown /s /t 5；API 无取消端点（App 侧靠"关机"二次确认拦截误触）

GET  /api/v1/session/state   （需 Bearer token）
  → 200 {"has_interactive":true,"sessions":[{"id":1,"name":"Console","user":"u","state":"Active"}]}
→ WTS 会话枚举；has_interactive 决定「应用」模式（INTERACTIVE）能否落到交互会话
```

#### App 远程命令执行 API

命令由 EasyTier App 全局本地保存（`{id, name, command, mode}`），Agent 不维护命令库。
Agent 启动时读取 `config.toml`（`--config` → exe 同目录 → 工作目录）获取 Token，
命令行 `--token` 与环境变量 `WOL_AGENT_TOKEN` 优先于文件；**未配置 Token 时全部接口一律 401**
（`withAuth` 统一守卫，见 `main.go`）。

```toml
# config.toml
port = "32249"
token = "<device-token>"
```

```http
POST /api/v1/command/execute            Authorization: Bearer <device-token>
GET  /api/v1/command/status?taskId=...  Authorization: Bearer <device-token>
GET  /api/v1/command/tasks            Authorization: Bearer <device-token>
POST /api/v1/command/stop             Authorization: Bearer <device-token>
```

`tasks` 返回当前存活的命令台账：

```json
{ "tasks": [ { "taskId": "task-...", "command": "ping -t x", "mode": "LONG_RUNNING",
"pid": 1234, "startedAt": "...", "elapsedSecs": 42 } ] }
```

`stop` 请求体 `{ "taskId": "task-..." }`，对存活任务执行进程树强杀，返回 SUCCESS/FAILED。

执行请求体与标准响应（字段为驼峰命名）：

```json
{ "command": "ping 127.0.0.1", "mode": "INSTANT" }

{ "status": "RUNNING", "taskId": "task-a1b2c3d4" }
{ "status": "SUCCESS", "output": "Pinging ..." }
{ "status": "FAILED",  "error": "command exited with code 1 ..." }
```

规则：

- Agent 用 Shell 执行命令字符串：Windows 经临时 .bat 以 `cmd /c` 运行（保留引号/管道/重定向语义），
  Unix 用 `sh -c`；第一版不含黑名单与目录限制
- INSTANT：捕获 stdout+stderr，15 秒超时后强杀整棵进程树并返回 FAILED；结果内存保留 10 分钟
- LONG_RUNNING：以完全分离进程启动（Windows `DETACHED_PROCESS`，Unix `setsid`），Agent 退出后进程仍存活；
- INTERACTIVE：复制目标用户的登录令牌并用 `CreateProcessAsUser` 把进程投进其交互会话（Session 0 的服务起不了可见窗口）；
  请求体可带可选 `user` 字段用于挑选会话，进程不享受 15 秒超时，整棵命令树进台账并可在 App 停止
  Agent 观察 3 秒宽限期——期间进程退出（如端口被占用）→ FAILED + stderr 摘要，存活 → SUCCESS
- `/api/v1/command/execute` 本身立即返回 `RUNNING+taskId`，App 每秒轮询 `status` 直到终态
- 无并发数量限制；台账只记录存活进程（含运行中的 INSTANT 任务），进程退出或被停止即销账
- `command/stop` 强杀存活任务的进程树；Loading 取消仍然只停轮询、不干涉执行
- **全部 `api/v1` 端点均强制 Bearer**（含 status/stats/shutdown/session）；LuCI 页面从 UCI 每台设备的
  `token` 字段取令牌，未填时 `status` 透传 401，页面显示空心橙环（见 `docs/从零安装测试.md`）
- 任务状态保存在内存，不承诺跨 Agent 重启恢复（重启后查询返回 "task not found or expired"）

> `stats` 端点详细字段说明见 [EasyTier 电脑性能检测功能文档](../../EasyTier/docs/电脑性能检测功能.md#agent-api)。

### 构建

```powershell
cd wol-agent
go build -ldflags="-s -w" -o wol-agent.exe .
```

产物 `wol-agent.exe`（9.4 MB，Release 资产即此）。

### 首次安装（NSSM Windows 服务）

前提：安装 [NSSM](https://nssm.cc/download) 到 `D:\tools\nssm-2.24\win64\`。

```batch
:: 以管理员身份运行 install.bat
install.bat
```

`install.bat` 内容：

```batch
nssm stop WolAgent >/dev/null 2>&1
nssm remove WolAgent confirm >/dev/null 2>&1
nssm install WolAgent "<path>\wol-agent.exe" --port 32249
nssm set WolAgent AppDirectory "<path>"
nssm set WolAgent Start SERVICE_AUTO_START
nssm set WolAgent Description "Wake-on-LAN Agent - remote status check and shutdown"
nssm start WolAgent
```

默认部署路径：`D:\tools\wolplus\wol-agent.exe`。

### 已安装时替换更新（需管理员权限）

旧版运行时目标 `.exe` 被进程锁定，直接覆盖会失败。正确流程：

```powershell
# 1. 停服务（需管理员）
& "D:\tools\nssm-2.24\win64\nssm.exe" stop WolAgent

# 2. 等待确认停止
Start-Sleep -Seconds 4
Get-Service WolAgent  # 确认 Status = Stopped

# 3. 替换二进制文件
Copy-Item -Force "新wol-agent.exe" "D:\tools\wolplus\wol-agent.exe"

# 4. 启服务
& "D:\tools\nssm-2.24\win64\nssm.exe" start WolAgent

# 5. 验证新版生效
Invoke-RestMethod -Uri http://localhost:32249/api/v1/stats -TimeoutSec 5
```

**常见失败原因**：

| 现象 | 原因 | 解决 |
|------|------|------|
| `Copy-Item` 报 "being used by another process" | 服务未完全停止 | 再等几秒后重试，或用 `taskkill /F /IM wol-agent.exe` 强杀 |
| NSSM 报 "Can't open service! OpenService(): 拒绝访问" | 非管理员执行 | 用 `Start-Process powershell -Verb RunAs` 提权 |
| 替换后 API 返回旧数据格式 | 旧进程未完全退出 | `Get-Process wol-agent` 确认旧 PID 已消失 |
| `taskkill` "Access is denied" | 进程以 SYSTEM 账号运行 | 必须通过 NSSM 停服务，不能直接杀进程 |

### 更新批量脚本（推荐）

```powershell
# update-agent.ps1 — 以管理员身份运行
param([string]$NewBinary = ".\wol-agent.exe")

$nssm = "D:\tools\nssm-2.24\win64\nssm.exe"
$target = "D:\tools\wolplus\wol-agent.exe"

Write-Host "1/4 停止服务..."
& $nssm stop WolAgent 2>&1 | Out-Null
Start-Sleep -Seconds 4

Write-Host "2/4 替换二进制..."
Copy-Item -Force $NewBinary $target

Write-Host "3/4 启动服务..."
& $nssm start WolAgent 2>&1 | Out-Null
Start-Sleep -Seconds 3

Write-Host "4/4 验证..."
try {
    $r = Invoke-RestMethod -Uri "http://localhost:32249/api/v1/stats" -TimeoutSec 5
    Write-Host "CPU: $($r.cpu.model)" -ForegroundColor Green
    Write-Host "Memory: $($r.memory.ddr_type) $($r.memory.speed_mhz)MHz" -ForegroundColor Green
    Write-Host "OK" -ForegroundColor Green
} catch {
    Write-Host "FAILED: $_" -ForegroundColor Red
}
```

### 更新验证清单

部署后检查以下字段确认新版生效：

| 字段 | 预期 | 未更新的表现 |
|------|------|-------------|
| `memory.ddr_type` | `"DDR4"` / `"DDR5"` 等 | 空字符串 |
| `memory.speed_mhz` | 非 0 整数 | 0 |
| `disks[].partitions[].name` | 无末尾 `:`（如 `"C"`） | `"C:"` |
| `network[].desc` | 硬件描述（如 `"Realtek PCIe 2.5GbE Family Controller"`） | 空字符串 |

### 依赖

| 依赖 | 用途 |
|------|------|
| [gopsutil v4](https://github.com/shirou/gopsutil) | CPU / 内存 / 磁盘 / 网络信息采集 |
| `wmic` (Windows 内置) | GPU 信息、网卡硬件描述、内存 SMBIOS 类型 |
| WMI 关联类 (`Win32_DiskDriveToDiskPartition` 等) | 分区→物理磁盘映射 |

### 项目文件

```
wol-agent/
  main.go       — 全部 Go 源码（单文件）
  go.mod / go.sum
  install.bat   — NSSM 服务安装脚本
  wol-agent.exe — 编译产物
```

### 疑难排查

**服务启动后 API 不响应**：检查端口占用：

```powershell
netstat -ano | findstr :32249
```

如端口被旧实例占用，`taskkill /F /PID <PID>` 强杀后重启。

**stats 返回空或异常**：手动请求验证：

```powershell
Invoke-RestMethod http://localhost:32249/api/v1/stats | ConvertTo-Json -Depth 5
```

Agent 日志通过 NSSM 重定向查看，或直接前台运行 `.\wol-agent.exe -port 32249` 观察输出。

---

## EasyTier 集成

### 集成概览

EasyTier Android App 通过两种方式与 luci-app-wolplus 交互：

| 操作 | 协议 | 路由 |
|------|------|------|
| **唤醒** | HTTP POST → 路由器 CGI | `http://<router_ip>/cgi-bin/rapi/v1/wake`，`Bearer rtoken` |
| **会话创建** | HTTP POST → 路由器 CGI | `http://<router_ip>/cgi-bin/rapi/v1/session/create`，`Bearer rtoken` |
| **状态** | HTTP GET → Agent 直连 | `http://<pc_ip>:<agent_port>/api/v1/status`（经 SOCKS5 代理），`Bearer token` |
| **关机** | HTTP POST → Agent 直连 | `http://<pc_ip>:<agent_port>/api/v1/shutdown`（经 SOCKS5 代理） |
| **硬件监控** | HTTP GET → Agent 直连 | `http://<pc_ip>:<agent_port>/api/v1/stats`（经 SOCKS5 代理） |
| **远程命令** | HTTP POST/GET → Agent 直连 | `http://<pc_ip>:<agent_port>/api/v1/command/*` |

### 路由器代理 CGI (`/cgi-bin/rapi`)

独立 Lua CGI 脚本 (`root/www/cgi-bin/rapi`)，由 uhttpd 直接执行，**与 LuCI 会话体系完全解耦**：
只认 `Authorization: Bearer <rtoken>`（`wolplus.main.rtoken`，常量时间比较），因此 App 无需登录路由器后台。
旧的匿名 `wolplus-api`（`?action=...`，假设隧道可信）已在 52cd2ac 移除，postinst/uci-defaults 会顺手删掉残留文件。

| 方法 | 路径 | 参数 | 功能 |
|------|------|------|------|
| GET | `/v1/status` | — | 服务标记 + 版本 + 设备数 |
| POST | `/v1/wake` | `mac`, `iface` | etherwake 发送 Magic Packet |
| POST | `/v1/session/create` | `ip`, `user`, `pass`, `wait` | 后台 `flock` + `wol-rdp-login` 登录，立即返回 |
| GET | `/v1/session/log?ip=` | — | 取 `/tmp/wol-rdp-<ip>.log` 末尾 2000 字节 |

> 路径必须以 `/v1/` 开头（否则 404），方法不符返回 405，鉴权失败返回 401。入参做白名单正则校验后再单引号包裹。

### EasyTier 连接模式

| 模式 | 检测方式 | 代理 |
|------|---------|------|
| **ET 模式** (通过 EasyTier 隧道) | HTTP GET 路由器 CGI | SOCKS5 (`easytier-core socks5`) |
| **LAN 模式** (同局域网) | TCP ping 路由器 80 端口 | 直连 |

### 设备配置格式 (EasyTier TOML)

```toml
[[device]]
name = "3070"
mac = "AA:BB:CC:DD:EE:FF"
ip = "192.168.2.2"
interface = "br-lan"
router_ip = "192.168.2.1"
agent_port = 32249
token = "<与 Agent config.toml 一致的令牌>"
rdp_user = "<Windows 用户名>"
rdp_password = "<密码>"
```

`token` 用于电脑代理**全部** `api/v1` 接口（App 的 `devices.toml`）；`rtoken` 用于路由器代理 `rapi/v1`（App 的 `routers.toml`，即「路由器」页的配置入口）。
两者独立配置，互不替代。

每台电脑的自定义命令以 TOML 内联表数组存于各自的 `[[device]]` 块内（App 管理抽屉自动读写，
手工编辑亦可；命令内含引号/反斜杠时按 TOML 基础字符串转义）：

```toml
commands = [
  { name = "重启资源管理器", command = "taskkill /f /im explorer.exe & start explorer.exe", mode = "INSTANT" },
  { name = "静态网站", command = "node C:\\srv\\site.js", mode = "LONG_RUNNING" },
]
```

`mode` 为 `INSTANT`、`LONG_RUNNING` 或 `INTERACTIVE`；无 `commands` 字段的设备显示空列表。删除设备块时命令随之消失，
导出/导入（设置页）因命令内嵌于 devices.toml 而天然覆盖。

### EasyTier 轮询策略

- **全量轮询**：30 秒间隔，并行请求所有设备的 Agent status 端点
- **唤醒后追踪**：5 秒间隔，最多 150 秒（约 30 次），检测到在线后发 Snackbar 通知
- **关机后追踪**：5 秒间隔，最多 150 秒（约 30 次），连续 2 次连不上才判定离线并发 Snackbar 通知
- **路由器离线保护**：路由器不可达时所有设备显示"路由器离线"，不执行操作

### EasyTier App 架构要点

- 基于 Tauri v2 (Rust + Vue 3)
- WOL 请求通过 `reqwest` + SOCKS5 代理（`easytier-core` 提供）
- VPN 排除自身流量（`disallowedApplications`），避免 HTTP 请求被自己路由
- 设备配置持久化于 `localStorage.wolDevicesToml`

---

## 设计决策记录

### 为什么用 Template 而非 CBI

CBI 的 `tblsection` 表格渲染无法满足 Material Design 卡片布局需求。

- **优点**：完全控制 HTML/CSS/JS，支持卡片布局、折叠表单、自定义交互
- **代价**：失去 CBI 自动表单处理、需手动实现 XHR 封装、需显式引入 header/footer
- **数据层**：直接通过 UCI cursor 读写配置，add/delete 通过 controller 端点实现

### 为什么用内联 SVG 而非 emoji/iconfont

- emoji 跨平台渲染差异大（如 ⏻ 在某些浏览器显示为方框）
- iconfont 需要外部字体文件，OpenWrt 环境不支持
- 内联 SVG 零依赖、矢量无损、`currentColor` 自动匹配按钮状态色

### 为什么 MAC/IP 使用 Quick Pick select + input 组合

- `<datalist>` 在移动端 Safari 完全不显示建议列表
- `<select>` 在移动端有原生下拉 UI，兼容性最好
- 保留 `<input>` 允许手动输入不在列表中的值
- select 选中后自动填入 input，表单提交实际读取 input 值

### 为什么 Agent 下载放在表单顶部 + GitHub 外链

- Agent 是设备功能的前提，放在表单顶部符合「先装 Agent 再加设备」的心智模型
- 默认折叠，不影响表单简洁性
- 使用 GitHub raw URL 而非内置 exe，保持 ipk 轻量（~30KB）
- Agent 更新无需更新 Luci 包，推送 GitHub 即可

### 为什么设备排序用 ⋮ 菜单而非拖拽

- 拖拽在移动端实现复杂（双列网格下路径计算困难）
- ⋮ 菜单最小 UI 侵入，低频操作不外露
- 上下箭头在所有设备上均可点击

### 为什么 CGI 配置放在 uci-defaults 而非仅依赖 postinst

**问题**：跟随 OpenWrt 系统构建后，`/cgi-bin/rapi` 不可访问（历史同名问题出现在 `wolplus-api` 上）。

**根因**：Makefile `postinst` 中的 `[ -n "${IPKG_INSTROOT}" ] && exit 0` 会在固件镜像构建阶段直接退出（IPKG_INSTROOT 被设置）。postinst 理论上被保存并在首次启动时执行，但该机制在不同 OpenWrt 版本/构建配置下不一定可靠。

**解决**：CGI 配置逻辑（`chmod 755` + uhttpd interpreter 注册）直接写入 `root/etc/uci-defaults/luci-app-wolplus`，该脚本由 `/etc/init.d/uci_defaults` 在系统启动早期执行，执行后自动删除。这是 OpenWrt 官方保证的首次启动执行机制。同时保留 Makefile postinst 用于 `opkg install` 在线安装场景，双路径覆盖。

**CGI 访问所需条件**：
1. `/www/cgi-bin/rapi` 有执行权限（`chmod 755`）
2. uhttpd 已注册 `.lua` interpreter（`uci add_list uhttpd.main.interpreter='.lua=/usr/bin/lua'`）
3. uhttpd CGI 前缀配置正确（OpenWrt 默认 `/cgi-bin`）

> 注：CGI 脚本首行 `#!/usr/bin/lua` 的 shebang 在内核层面即可工作，uhttpd interpreter 注册为兜底保障。若 CGI 配置后仍不可访问，手动执行 `sh /etc/uci-defaults/luci-app-wolplus && /etc/init.d/uhttpd restart`。

---

## 构建与打包

### 构建脚本

使用 `scripts/build_ipk.py` 打包为标准 ipk，**无需 OpenWrt buildroot**。

```powershell
# 需要 Python 3.5+，纯 stdlib，零外部依赖
python scripts/build_ipk.py
```

输出在 `build/` 目录：
- `luci-app-wolplus_2.0-<date>_all.ipk` — 标准安装包
- `luci-app-wolplus_2.0-<date>_raw.tar.gz` — 裸 data.tar.gz，可选手动解压到 `/`

### ipk 格式

OpenWrt 24.10+ / ImmortalWrt 的 opkg 使用 **gzipped tar 格式**，不再是传统 ar 归档。

```
luci-app-wolplus_x.x-xxx_all.ipk  (gzipped tar)
├── ./debian-binary          "2.0\n"
├── ./control.tar.gz         控制文件（control, postinst, conffiles）
└── ./data.tar.gz            安装文件（映射到 /）
```

| 版本 | 格式 | 识别方式 |
|------|------|---------|
| 传统 OpenWrt (< 24.10) | ar 归档 | 文件头 `!<arch>\n` |
| ImmortalWrt 24.10+ | gzipped tar | 文件头 `1f 8b` (gzip magic) |

### 部署到路由器

```powershell
# 上传（PuTTY pscp，支持 -pw 密码认证）
pscp -pw "<pwd>" build/luci-app-wolplus_*.ipk root@<IP>:/tmp/

# 安装（PuTTY plink）
plink -pw "<pwd>" root@<IP> "opkg install /tmp/luci-app-wolplus_*.ipk"
```

首次安装或升级均使用 `opkg install`。若版本号未变需强制重装：

```sh
opkg remove --force-depends luci-app-wolplus && opkg install /tmp/luci-app-wolplus_*.ipk
```

### 问题记录

#### 1. Malformed package file（ar 格式不被识别）

**现象**：`opkg install` 报 `pkg_init_from_file: Malformed package file`。

**原因**：ImmortalWrt 24.10+ 的 opkg 期望 gzipped tar 格式，不接受传统 ar 归档格式。通过对比官方仓库的 `luci-app-acl` ipk 确认——其文件头为 `1f8b`（gzip magic），而非 `!<arch>\n`。

**解决**：`build_ipk.py` 外层容器从手写 ar 头改为 `tarfile.open(..., "w:gz")`，同时删除了 ~40 行 `write_ar()` 代码。Python stdlib 的 `tarfile` 直接支持 gzipped tar，无需额外依赖。

#### 2. postinst 中的 uhttpd restart 时机

**问题**：早期 postinst 仅在"新增 interpreter 条目"时重启 uhttpd。若系统已配置过 `.lua` interpreter（多数情况），跳过了 uhttpd 重启和 Luci 缓存清理，导致安装后 CGI 和 LuCI 页面不可立即可用。

**解决**：postinst 总是执行 `rm -f /tmp/luci-indexcache` + `/etc/init.d/uhttpd restart`。uhttpd 重启不影响 SSH（dropbear 独立运行），无需担心连接中断。

#### 3. postinst 逻辑分散在三个位置

| 位置 | 触发场景 | 用途 |
|------|---------|------|
| `Makefile` 的 `Package/.../postinst` | OpenWrt buildroot 构建 + opkg install | 在线安装路径 |
| `build_ipk.py` 的 `build_control_tar()` | 独立 ipk 构建 | 同上，独立构建路径 |
| `root/etc/uci-defaults/luci-app-wolplus` | 系统首次启动 | 固件镜像烧录后首次启动 |

三个 postinst 必须保持逻辑一致：chmod CGI → 注册 interpreter → 清理 Lua 缓存。Makefile 和 build_ipk.py 的版本还需额外执行 `uhttpd restart`（在线生效）。

#### 4. Windows 环境下 SSH 密码认证

PuTTY 套件（`pscp.exe` / `plink.exe`）支持 `-pw` 参数直接传密码，无需 sshpass。需用 `-hostkey` 指定主机密钥指纹避免交互式确认：

```powershell
ssh-keyscan -t ed25519 <IP>   # 获取主机密钥
pscp -pw "..." -hostkey "ssh-ed25519 <key>" ...
```

### 安装后验证清单

```sh
# 1. rapi 接口（Bearer rtoken）
T=$(uci -q get wolplus.main.rtoken)
curl -s -H "Authorization: Bearer $T" http://127.0.0.1/cgi-bin/rapi/v1/status
curl -s -i -H "Authorization: Bearer wrong" http://127.0.0.1/cgi-bin/rapi/v1/status | head -1   # 401
curl -s -H "Authorization: Bearer $T" http://127.0.0.1/cgi-bin/rapi/v2/status                    # 404
curl -s -X GET -H "Authorization: Bearer $T" http://127.0.0.1/cgi-bin/rapi/v1/wake               # 405

# 2. 入参校验（不得执行任何命令）
curl -s -X POST -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -d '{"mac":"not-a-mac"}' http://127.0.0.1/cgi-bin/rapi/v1/wake

# 3. 文件与权限
ls -l /www/cgi-bin/rapi /usr/share/wolplus/wol-rdp-login /usr/lib/lua/luci/i18n/wolplus.zh-cn.lmo
cat /etc/config/wolplus            # 期望含: config api 'main'

# 4. uhttpd interpreter
uci show uhttpd.main.interpreter   # 含 '.lua=/usr/bin/lua'

# 5. LuCI 页面（未登录应为 403 登录页，非 404）
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1/cgi-bin/luci/admin/services/wolplus

# 6. opkg 包状态
opkg status luci-app-wolplus
```

---

## 测试与验证

### Agent 测试

```bash
# 在线状态（-H 令牌为必需，否则 401）
curl -s -m 2 -H "Authorization: Bearer <token>" http://<PC_IP>:32249/api/v1/status

# 硬件性能监控
curl -s -m 5 -H "Authorization: Bearer <token>" http://<PC_IP>:32249/api/v1/stats

# 远程关机
curl -s -m 5 -X POST -H "Authorization: Bearer <token>" http://<PC_IP>:32249/api/v1/shutdown

# 执行命令（立即返回 RUNNING + taskId）
curl -s -m 5 -X POST -H "Authorization: Bearer <token>" -H "Content-Type: application/json" \
  -d "{\"command\":\"ping -n 2 127.0.0.1\",\"mode\":\"INSTANT\"}" \
  http://<PC_IP>:32249/api/v1/command/execute

# 轮询任务状态（每秒一次直到 SUCCESS/FAILED）
curl -s -m 5 -H "Authorization: Bearer <token>" \
  "http://<PC_IP>:32249/api/v1/command/status?taskId=<task_id>"
```

### Luci 接口测试

```bash
# vantage 主题下 /cgi-bin/luci/rpc/auth 已不再是 RPC 入口；用表单登录拿会话 Cookie：
rm -f /tmp/cj.txt
curl -s -c /tmp/cj.txt -o /dev/null \
  --data-urlencode "luci_username=root" --data-urlencode "luci_password=<PASS>" \
  http://<ROUTER_IP>/cgi-bin/luci/admin

# 取页面内嵌 CSRF token
curl -s -b /tmp/cj.txt http://<ROUTER_IP>/cgi-bin/luci/admin/services/wolplus \
  | grep -o "var token = .[a-f0-9]*" | head -1 | sed "s/.*= '//"

# 状态检测（token 只放 query；query 与 form-urlencoded body 同时放会被判 Form token mismatch）
curl -s -b /tmp/cj.txt -X POST \
  "http://<ROUTER_IP>/cgi-bin/luci/admin/services/wolplus/status/<section>?token=$TOKEN"

# 中文渲染验证（应无英文 msgid 残留）
curl -s -b /tmp/cj.txt -H 'Accept-Language: zh-CN' \
  http://<ROUTER_IP>/cgi-bin/luci/admin/services/wolplus \
  | grep -c '>添加设备<\|App API 令牌'
```

### 前端检查

1. 打开 F12 控制台，确认无 `ReferenceError` 或 403 错误
2. 状态圆点是否每 30 秒更新
3. 唤醒后是否进入 5 秒快速轮询（橙点闪烁）
4. 关机后是否有确认弹窗、1 分钟内红点保持闪烁
5. 暗色模式下卡片和表单是否正确适配
6. 移动端切后台再切回是否立即全量检测

---

## 相关文档

- `docs/路由器RDP登录组件.md` —— 会话创建客户端（ironrdp 静态二进制）的实现、构建与打包
- `docs/远程会话创建研究.md` —— 方案判决依据、pump 根因发现、RDPWrap 并发实测、判读方法论教训
- `docs/远程GUI启动.md` —— 计划任务式 GUI 启动
- `docs/从零安装测试.md` —— 全新安装验收记录：步骤结果矩阵、本次修复的 7 项问题、遗留建议、复现命令

用户向文档：`README.md`（中文）与 `README_en.md`（英文）覆盖功能一览、链路图、安装、devices.toml / routers.toml
参数说明、`rapi/v1` 与 `api/v1` 接口参考、构建方法与 FAQ。
