# CLAUDE.md — luci-app-wolplus

OpenWrt 远程开机 LuCI 插件 + Windows 后台 Agent，支持 Wake-on-LAN 唤醒、在线状态检测、远程关机、
硬件性能监控、远程命令执行（即时/长期 + 任务台账）以及**经路由器内置 RDP 客户端远程创建桌面会话**。
用户向文档见 `README.md` / `README_en.md`，深度资料见 `docs/`。
**安装步骤的权威描述只在本仓 README**；EasyTier App 的「关于 / 帮助」只做简要介绍并给出入口链接，
两处若冲突以 README 为准（App 侧负责模块认知与操作，不负责部署细节）。

## 架构

```
                    Bearer rtoken                         Bearer token
EasyTier App ────────────────────────┐        ┌─────────────────────────────
                                     ▼        ▼
┌──────────────── OpenWrt Router ────────────────────────┐   ┌──── Windows PC ─────────────┐
│ /admin/services/wolplus   (index.htm template 渲染)     │   │ wol-agent.exe (nssm 服务)    │
│   controller/wolplus.lua  11 个页面端点（CSRF token）    │   │   listen :32249 (0.0.0.0)    │
│ /www/cgi-bin/rapi  (Lua CGI, rapi/v1, Bearer rtoken)    │   │   GET  /api/v1/status        │
│   ├─ GET  v1/status         → 设备数/版本               │   │   GET  /api/v1/stats         │
│   ├─ POST v1/wake           → etherwake 魔术包           │   │   POST /api/v1/shutdown      │
│   ├─ POST v1/session/create → flock + wol-rdp-login ────┼──▶│   GET  /api/v1/session/state │
│   └─ GET  v1/session/log    → /tmp/wol-rdp-<ip>.log     │3389│  POST /api/v1/command/*     │
│ /usr/share/wolplus/wol-rdp-login (Rust/Go 静态二进制，二选一)       │   │   （全部端点 withAuth）       │
│ /usr/lib/lua/luci/i18n/wolplus.zh-cn.lmo（随包内置）     │   └─────────────────────────────┘
└────────────────────────────────────────────────────────┘
```


## 项目结构

```
luci-app-wolplus/
├── Makefile                          # OpenWrt 构建系统描述（LUCI_PKGARCH=all；wol-rdp-login 由构建方注入）
├── README.md / README_en.md          # 用户向：功能、安装、devices.toml、接口参考、FAQ
├── luasrc/
│   ├── controller/wolplus.lua        # 路由与页面端点（11 个）
│   ├── model/cbi/wolplus.lua         # CBI 数据模型（向后兼容，模板模式不使用）
│   └── view/wolplus/
│       ├── index.htm                 # 主页面：卡片 UI + CSS + JS（含 Agent 下载/rtoken 卡片）
│       └── awake.htm                 # 按钮模板（CBI 模式遗留，模板模式不使用）
├── po/zh_Hans/wolplus.po             # 简体中文翻译源（打包时编译为 .lmo 一并入包）
├── root/
│   ├── etc/config/wolplus            # UCI 默认配置（config api 'main'）
│   ├── etc/uci-defaults/…            # 首启兜底（CGI 权限、lua 解释器、api 节）
│   ├── usr/share/rpcd/acl.d/…        # rpcd ACL
│   └── www/cgi-bin/rapi              # 路由器代理 CGI（rapi/v1，Bearer rtoken）
├── wol-agent/                        # 电脑端代理（Go），6.8 MB 单文件
│   ├── main.go                       # status/stats/shutdown/session/state + withAuth
│   ├── commands.go                   # config.toml + 命令执行 + 任务台账
│   ├── process_windows.go            # DETACHED_PROCESS 启动 / 进程树终止
│   ├── sessions_windows.go           # WTS 会话枚举
│   ├── install.bat                   # nssm 服务注册脚本
│   └── wol-agent.exe                 # 构建产物（不入库，由 Release 资产提供）
├── wol-rdp/                          # 路由器内置 RDP 客户端（Rust + ironrdp，静态 musl）
│   ├── src/main.rs
│   └── build.sh
├── wol-rdp-go/                       # 同上功能的 Go 实现（grdp，纯 Go 交叉编译，可覆盖 mips）
│   ├── main.go                       # CLI/输出/退出码与 Rust 版逐字对齐
│   └── grdp-fork/                    # tomatome/grdp 补丁副本（见其 PATCH.md）
├── scripts/
│   ├── build_rdp_login.ps1           # Docker 交叉编译 → root/usr/share/wolplus/wol-rdp-login
│   ├── build_rdp_login_go.ps1        # Go 版交叉编译（-Arch arm64|mipsle|...，无需 Docker）
│   ├── build_ipk.py                  # 免构建系统打包 ipk（自动生成 .lmo、稳定别名文件）
│   └── lmo.py                        # 纯 Python LMO 读写 + .po 解析（索引必须按 key 哈希升序）
├── docs/
│   ├── project.md                    # 详细设计、演进、变更清单
│   ├── 路由器RDP登录组件.md          # wol-rdp-login 实现与构建
│   ├── 远程会话创建研究.md           # 方案判决矩阵、根因发现、实测数据
│   └── 从零安装测试.md              # 全新安装验收记录
└── CLAUDE.md                         # 本文件 — 关键参考
```

## Luci App — Controller API

主页面从 CBI Map 模式改为纯 Template 模式：

```lua
-- controller/wolplus.lua
entry({"admin", "services", "wolplus"}, template("wolplus/index"), ...)
-- 而非 cbi("wolplus")
```

**关键影响**：模板模式不加载 `cbi.js` → `XHR` 类不可用 → 需自行实现。也不带 admin 框架 → 需显式 `<%+header%>` / `<%+footer%>`。

### API 端点一览

| 方法 | 路径 | 功能 | 参数来源 |
|------|------|------|---------|
| POST | `/awake/<section>` | 发送 Magic Packet (etherwake) | URL segment |
| POST | `/status/<section>` | 查询单台在线状态 (curl agent) | URL segment |
| POST | `/status_all` | 批量查询所有在线状态 | — |
| POST | `/shutdown/<section>` | 远程关机 (curl agent) | URL segment |
| POST | `/add` | 添加设备 (UCI write + 自动排序) | formvalue |
| POST | `/delete/<section>` | 删除设备 (UCI delete) | URL segment |
| POST | `/move_up/<section>` | 上移设备 (交换 order) | URL segment |
| POST | `/move_down/<section>` | 下移设备 (交换 order) | URL segment |
| POST | `/set_token/<section>` | 写入/清除该设备的 Agent 令牌 | formvalue `agent_token` |
| GET/POST | `/get_rapi_token` | 读取 `wolplus.main.rtoken`（`call`，无 CSRF） | — |
| POST | `/set_rapi_token` | 写入/清除 `wolplus.main.rtoken` | formvalue `rtoken` |

## 路由器代理 rapi/v1（`/cgi-bin/rapi`，Bearer `rtoken`）

| 方法 | 路径 | 功能 |
|------|------|------|
| GET | `/v1/status` | 服务在线标记 + 版本 + 设备数 |
| POST | `/v1/wake` | `{mac, iface}` → `etherwake -D -i <iface> -b <MAC>` |
| POST | `/v1/session/create` | `{ip, user, pass, wait}` → 后台 `flock` + `wol-rdp-login`，立即返回 |
| GET | `/v1/session/log?ip=` | 取 `/tmp/wol-rdp-<ip>.log` 末尾 2000 字节 |

`rtoken` 未设置时全部 401；路径必须以 `/v1/` 开头否则 404；方法不符 405。鉴权比较使用常量时间循环。

**Token 验证**：POST 端点有自动 CSRF 检查。在 `template()` 模式下 token 必须出现在 query string 中；
实测补充（2026-11-29 从零安装测试）：**query string 与 form-urlencoded body 同时带 `token=` 会被判
"Form token mismatch"（403）**，只放 body 或只放 query（JSON body + query token）都正常 —— 页面 XHR shim
的做法是 JSON body 带 token 且把它追加到 query，属合法组合，改动 shim 时勿再往 body 里塞 form 字段。

## Windows Agent

### 构建

```powershell
# 需要 Go 1.23+（go.mod 声明 1.23），安装 https://go.dev/dl/
cd wol-agent
go build -ldflags="-s -w" -o wol-agent.exe   # 6.8 MB（Release 资产即此产物）
upx --best wol-agent.exe                       # 可选压缩
```

### API

```
# withAuth 覆盖除 status 外的全部端点；/api/v1/status 免鉴权（路由器据此判在线）
GET  /api/v1/status    → 200 {"online":true,"hostname":"DESKTOP-XX","os":"windows",
                              "uptime":3600,"system_uptime_secs":432000}
GET  /api/v1/stats     → CPU/内存/GPU/磁盘/网卡实时性能
POST /api/v1/shutdown  → 执行 shutdown /s /t 5（5 秒后，无取消接口）
GET  /api/v1/session/state → {"has_interactive":bool,"sessions":[{id,name,user,state}]}

# App 远程命令执行
POST /api/v1/command/execute  → body {"command":"ping 127.0.0.1","mode":"INSTANT"|"LONG_RUNNING"}
GET  /api/v1/command/status?taskId=task-xxxx   → App 每秒轮询，直到 SUCCESS/FAILED
GET  /api/v1/command/tasks     → {tasks:[{taskId,command,mode,pid,startedAt,elapsedSecs}]} 存活台账
POST /api/v1/command/stop      → body {taskId}，taskkill /T /F 杀整棵进程树
```

命令由 EasyTier App 全局本地保存（id/name/command/mode），Agent 直接执行命令字符串
（Windows 走临时 .bat + `cmd /c`，Unix 走 `sh -c`），无黑名单、无目录限制。
INSTANT 捕获 stdout/stderr，15 秒超时强杀整棵进程树；LONG_RUNNING 以分离进程启动，
Agent 观察 3 秒宽限期：进程提前退出 → FAILED（附 stderr），存活 → SUCCESS，且进程
在 Agent 退出后仍存活。无并发数量限制；台账只记录存活进程（含运行中的 INSTANT），
进程退出/被停止即从台账销账，终态结果保留 10 分钟供 status 轮询读取。
鉴权覆盖 `api/v1` 端点，**`/api/v1/status` 是唯一免鉴权端点**（设计如此：未配置令牌的电脑
也要能判在线，返回的只有 hostname/os/uptime）。关机、性能、命令、会话态仍需令牌，不匹配一律 401。
LuCI 页面里未填令牌的设备**关机按钮置灰**（`syncShutdownBtn`）；空心橙环只可能来自旧版 Agent。

**配置优先级**：命令行 > 环境变量 > 配置文件 > 默认值。

| 项 | 命令行 | 环境变量 | config.toml | 默认 |
|----|--------|----------|-------------|------|
| 端口 | `--port` | — | `port` | `32249` |
| 令牌 | `--token` | `WOL_AGENT_TOKEN` | `token` | 空（此时除 `/api/v1/status` 外全部 401） |

`config.toml` 查找顺序：`--config` → exe 同目录 → 进程工作目录；解析器只认顶层 `key = "value"`
（`scripts` 见 `parseFlatToml`，注释与表头忽略）。

### 安装为 Windows 服务

```batch
# 需要 nssm (https://nssm.cc)
nssm install WolAgent "C:\path\to\wol-agent.exe" --port 32249
nssm set WolAgent Start SERVICE_AUTO_START
nssm start WolAgent

# 必须在 exe 同目录放 config.toml，否则除 status 外的接口全部 401：
#   port = "32249"
#   token = "与 App devices.toml 的 token、LuCI 设备 Agent 令牌一致的字符串"
```

或直接运行 `install.bat`（管理员权限）。

## 状态检测与轮询逻辑

### 轮询策略

| 场景 | 间隔 | 行为 |
|------|------|------|
| 页面空闲 | 30s | 全量轮询所有设备 |
| 点击唤醒后 | 5s | 快速轮询该设备，最多 150s（约 30 次） |
| 点击关机后 | 5s | 快速轮询该设备，最多 150s（约 30 次） |
| 等待期间 | — | 状态保持闪烁，即使 Agent 无响应也**不降级为灰色** |

### 关键 JS 状态机

```
g_waking[section] = true          → 黄点闪烁，保护不被 pollOne 覆盖为灰色
g_shutting[section] = true        → 红点闪烁，保护不被 pollOne 覆盖为绿色
g_authWarned                      → 401 提示每页只 toast 一次（非认证状态复位）
setDot(section, state)            → 更新圆点样式；state==auth 时挂 title 提示，其余清除
clearWaking / clearShutting       → 检测到在线/离线后提前结束等待

状态色：online 绿 #4caf50 / offline 灰 #bdbdbd / waking 橙闪 / shutting 红闪 /
**auth 空心橙环**（`border: 3px solid #ef6c00; background: transparent`，表示电脑可达但令牌不匹配）
```

**pollOne 保护规则**：

| 状态 | agent 在线 | agent 离线 |
|------|-----------|-----------|
| `g_waking` | 变绿 + clearWaking | **忽略**（保持橙闪） |
| `g_shutting` | **忽略**（保持红闪） | 变灰 + clearShutting |
| 空闲 | 变绿 | 变灰 |
| 空闲且 agent 返回 `error:"unauthorized"` | — | 变空心橙环 + 一次性 toast（唤醒/关机进行中忽略，避免抢占闪烁态） |

关机期间即使 agent 短暂仍在线（关机未完成），红点持续闪烁不跳变。

## 常见问题与解决方案

### 1. Template 页面 403 Forbidden

**现象**：所有 POST 端点返回 403。
**原因**：CSRF token 在 JSON body 中未被 Luci dispatcher 识别（template 模式 vs CBI 模式解析差异）。
**解决**：XHR shim 自动将 token 拼接到 URL query string 中：

```javascript
if (url.indexOf('token=') === -1) {
    url += (url.indexOf('?') === -1 ? '?' : '&') + 'token=' + encodeURIComponent(token);
}
```

### 2. XHR is not defined

**现象**：控制台报 `ReferenceError: XHR is not defined`。
**原因**：`template()` 页面不加载 `/luci-static/resources/cbi.js`。
**解决**：在 JS 开头添加 XHR shim：

```javascript
function XHR() {}
XHR.prototype.post = function(url, data, callback) {
    var x = new XMLHttpRequest();
    x.open('POST', url, true);
    if (data && typeof data === 'object') {
        x.setRequestHeader('Content-Type', 'application/json');
        data = JSON.stringify(data);
    }
    x.onload = function() { callback(x); };
    x.send(data || null);
};
```

### 3. OpenWrt 框架（菜单栏/标题）不显示

**现象**：页面只显示自定义内容，左侧菜单和顶部栏消失。
**原因**：`template()` 不带 admin 主题壳。
**解决**：在模板 HTML 最外层加 `<%+header%>` 和 `<%+footer%>`。

### 4. Lua 模板语法错误

**现象**：`Syntax error ... ')' expected (to close '(' at line X) near 'local'`
**原因**：`uci:foreach(...)` 或类似函数调用中，内联 function 的 `end` 之后缺少关闭 `)`。
**检查**：确认 `end)` 而非 `end`（`end` 关闭函数体，`）` 关闭外层函数调用）。

### 5. 翻译不生效 / 只有部分词条被翻译

**现象**：页面部分或全部显示英文 msgid。
**原因**：LuCI 读的是编译后的 `.lmo`（`/usr/lib/lua/luci/i18n/wolplus.zh-cn.lmo`），不是 `.po`。
**解决**：`py -3 scripts/lmo.py po/zh_Hans/wolplus.po build/wolplus.zh-cn.lmo` 生成后随 ipk 打包
（`build_ipk.py` 已自动执行）；`scripts/build_ipk.py` 每次打包都会重新生成，改 `.po` 后直接重打包即可。
**关键坑**：LMO 索引表**必须按 key 哈希升序排列**——`lmo.c:lmo_find_entry()` 是二分查找，
未排序时表现为"一部分词条偶然命中、一部分回退英文"，与文件是否加载无关（本项目踩过）。
`lmo.py --check`（`lmo.py in.po out.lmo` 自校验模式）会用同一套二分查找回放每个 key，打包前务必让它零失败。
新增页面字符串时必须同步补 `.po` 条目（模板里 `<%:%>` 与 controller/model 的 `_()` 都算），
覆盖率可用一次性脚本比对：列出模板 msgid 集合与 `parse_po()` 结果求差，应为空。

### 6. 卡片间距异常

**现象**：卡片间距过大或与 Add Device 卡片间距不一致。
**原因**：CSS Grid `gap` 与 `.md-card` 的 `margin-bottom` 叠加。
**解决**：Grid 容器内的卡片去掉 `margin-bottom`，仅靠 grid `gap` 控制；Grid 外的 `.md-add-card` 单独设置 `margin-bottom`。

### 7. Luci 主题色覆盖链接样式

**现象**：自定义 `<a>` 标签的颜色在 Luci 页面上被覆盖为主题色。
**原因**：Luci 全局 CSS 使用 `var(--primary)` 为链接设置颜色，优先级高于内联样式。
**解决**：Agent 下载按钮不设置 `background` 和 `border`，作为纯文字链接，让 Luci 主题自然控制颜色。按钮仅保留 `padding` + `border-radius` 作为点击区域。

### 8. 暗色模式下按钮/下拉菜单出现意外边框

**现象**：暗色模式下菜单项出现灰色边框。
**原因**：Luci 暗色模式 CSS 有全局规则 `button { border: 1px solid #3c3c3c !important; }`，覆盖了自定义的 `border: none`。
**解决**：自定义按钮必须用 `border: none !important` 反制，只作用于精确的 class 选择器下（如 `.md-dropdown button`）。
同类：`<button>` 在 `display:flex` 下还会被继承来 `justify-content:center`，于是菜单每一行的"图标+文字"整组各自居中，图标列左右错位。凡是自己拼 flex 布局的按钮，**必须显式写 `justify-content:flex-start`**。

### 9. 清除令牌（rtoken / Agent 令牌）时保存失败

**现象**：LuCI 页面把 App API 令牌或某台设备的 Agent 令牌清空后点保存，前端提示"保存失败"，后台其实是 HTTP 500，异常为 `attempt to call method 'del' (a nil value)`。
**原因**：`luci.model.uci.cursor` 只有 `delete`，**没有 `del`**。填写走 `x:set` 一切正常，只有"留空即清除"的 else 分支会炸——所以只测"填写并保存"必然漏掉。
**解决**：用 `x:delete(...)`，并且先 `x:get(...)` 判断存在再删，让"重复清空"保持幂等（`set_token` / `set_rapi_token` 已按此实现）。
**教训**：任何"留空 / 删除 / 取消"分支都必须单独跑一次，不能只测正向路径。

### 10. 内联 onclick 调不到函数

**现象**：App API 令牌卡片点不开、设备菜单里的 Agent 令牌项点了没反应，页面上没有任何可见报错。
**原因**：`toggleRapi / editToken / saveRapiToken` 曾被写在 `window.addEventListener('load', function(){…})` 回调**内部**，属于函数局部作用域；而 HTML 内联 `onclick=` 只能解析全局函数 → `ReferenceError` 静默失败。
**解决**：凡是被内联 `onclick` 引用的函数，必须定义在 `<script>` 顶层。自检方法：列出 markup 里所有 `on*="fn("` 的函数名，再确认每个 `function fn` 的定义位置都不在任何 addEventListener 回调的花括号内。

## 部署清单

### Luci App 部署

**正式路径 = 安装 ipk**（依赖、CGI 权限、uci-defaults、翻译都由包负责）：

```bash
wget -O /tmp/wolplus.ipk \
  https://github.com/lymwhen/luci-app-wolplus/releases/latest/download/luci-app-wolplus_aarch64_cortex-a53.ipk
opkg install /tmp/wolplus.ipk          # 或 scp build/luci-app-wolplus_2.2-*.ipk 后本地安装
```

**开发热调试**（只改 lua/htm，不重打包；改完记得清缓存）：

```bash
scp luasrc/controller/wolplus.lua root@<IP>:/usr/lib/lua/luci/controller/
scp luasrc/view/wolplus/index.htm root@<IP>:/usr/lib/lua/luci/view/wolplus/
ssh root@<IP> "rm -f /tmp/luci-indexcache*; /etc/init.d/uhttpd restart"
# 本地自检：luac 不可用时用 lua -e "local f,e=loadfile(...)" 验证语法
# 翻译改动需另推 lmo：
py -3 scripts\lmo.py po\zh_Hans\wolplus.po build\wolplus.zh-cn.lmo
scp build/wolplus.zh-cn.lmo root@<IP>:/usr/lib/lua/luci/i18n/
```

> 手工 scp 不会走 postinst，CGI 权限与 uhttpd 解释器需已在位（首次用 ipk 安装即已配好）。

### Windows Agent 部署

```powershell
cd wol-agent
go build -ldflags="-s -w" -o wol-agent.exe
# 管理员运行 install.bat（需预先安装 nssm）
```

### 前置依赖

- **路由器**：`etherwake`（魔术包）、`curl`（调用 Agent API）、`lua-cjson`（rapi CGI）；
  三者由 opkg 依赖自动解析，**不再需要 Python/pip/任何解释器改动**；会话创建所需二进制已内置在 ipk 内
- **Windows**：nssm（服务化）；Go 1.23+ 仅编译 Agent 时需要

### Commit

- **格式**：`type: description`，type = `feat` / `fix` / `docs` / `chore` / `refactor`
- **禁止**以 `@` 开头，禁止在 commit message 两端使用 `@'...'@` 包裹
- **推送前**检查 `git log --oneline -1` 确认格式正确

## 从零安装测试（2026-11-29）

全新安装/卸载链路已按用户视角完整验收，过程、结果矩阵与暴露的问题见 `docs/从零安装测试.md`。
复现要点：

```bash
opkg remove luci-app-wolplus            # 配置作为 conffile 保留
opkg remove luci-i18n-wolplus-zh-cn     # 老的手工翻译子包，现由主包内置
ssh root@<IP> "rm -f /etc/config/wolplus"   # 模拟真正的全新机器
opkg install /tmp/luci-app-wolplus_*.ipk
```

验收清单：`opkg list-installed` 有包 → `/www/cgi-bin/rapi` 与 `/usr/share/wolplus/wol-rdp-login` 为 755 →
`/etc/config/wolplus` 含 `config api 'main'` → 未设 rtoken 时 rapi 返回 401 → 设 rtoken 后 `v1/status` 200 →
页面 200 且中文全覆盖（无英文 msgid 残留）→ 设备增删改 + `status` 200/401 分支 → 唤醒实际发包。

## Tag 与 Release 规范

版本号格式：`v` + 包版本 + `.` + 构建日期，如 `v2.2.20261129`（同一天多次发布再追加序号）。
与 ipk 内部的 `PKG_VERSION`/`PKG_RELEASE`（`2.2` / `YYYYMMDD.HHMM`）保持前缀一致。

### Tag

- 必须是 **annotated tag**（`git tag -a`），且指向**已推送的 HEAD**；发布后用
  `git ls-remote --tags origin` 确认 `refs/tags/<tag>` 与 `^{}` 两行都在（`^{}` 应等于 HEAD 的 commit）
- 多行 message 在 Windows 下必须写文件后 `git tag -a <tag> -F <file>`，`-m` 会被截成首行
- **Tag Message 采用"总—分"结构**，内容描述**上一个 Tag 到本次 Tag 之间的 commit**（`git log <上次tag>..<新tag> --oneline`），
  因为 GitHub Release 页面直接展示它，读者只想知道"这次比上次多了什么"：

```
luci-app-wolplus 2.2 — 路由器 luci app（含 rapi 路由器代理）+ 电脑端代理

<一句话总述本次发布的主题与形态>

本 Tag 相对 <上一个 Tag> 的更新内容：

新增能力
- 分点：对应 commit，写清接口/字段/行为，必要时给出键名与默认值

<按主题分节……>

已知限制
- 分点：架构适配范围、系统版本要求等
```

### Release

- 每个 Tag 都发 Release（`gh release create <tag> -F <notes> <assets>`），notes 与 Tag Message 同源，
  同样"总—分"、同样覆盖上个 Tag 至今的变更
- **固定资产两个**：
  1. ipk —— 用 `build_ipk.py` 生成的**稳定别名** `luci-app-wolplus_<PKGARCH>.ipk`（内部版本号仍带时间戳，
     保证 `opkg` 认升级），这样 README 与 LuCI 页面的 `releases/latest/download/...` 链接永不 404
  2. `wol-agent.exe` —— 与本机实测通过的那一份（先核对 md5，再上传）
- 上传后**从远端下载回来校验**（`gh release download --pattern <asset>` 后比对 sha256/md5），
  并确认 `releases/latest/download/<name>` 可 200 命中
- 已分享的 Release 资产默认**不覆盖重传**；确需改名/换包时新建 Tag，避免历史链接指向内容漂移

### 提交与推送授权（单次有效）

- 默认不执行 `git commit` / `git push` / 发布 Release，改完并本地验证后停下汇报，等用户明确指示
- 用户对提交 / 推送 / 发布的授权仅对当次操作有效，后续需重新取得

## 安全与脱敏规范（强制，对人与 AI 代理同样生效）

任何代码、文档、示例配置、测试数据、提交信息、Release notes 中**禁止**出现真实凭据与个人标识，包括：

| 类别 | 禁止项 | 文档/测试应使用 |
|------|--------|-----------------|
| 用户名 | Windows/Linux 真实登录名，含 `C:\Users\...` 路径中的真名 | 文档 `<用户名>`；测试数据 `myuser` / `otheruser` |
| 密码 | LuCI、RDP、EasyTier network_secret 等真实口令 | `<OpenWrt 登录密码>`、`<Windows 登录密码>` 类占位符 |
| MAC 地址 | 真实网卡地址 | `AA:BB:CC:DD:EE:FF` |
| 域名 | 个人/私有域名 | `example.com` / `example.net`（RFC 2606） |
| 公网 IP | 个人服务器、路由器 WAN 地址 | `198.51.100.x` / `203.0.113.x`（RFC 5737） |
| Token/密钥 | agent token、rtoken、API key、私钥 | `<wol-agent 令牌>`、`<rapi 令牌>`、`your-secret-token` |

补充条款：

1. 设备主机名等可识别个人的信息同样脱敏（如 `DESKTOP-EXAMPLE`）；内网示例 IP 可用 `192.168.x.x`。
2. 路径示例优先 `C:\Users\myuser` / `%USERPROFILE%` / `~`，不写死真实用户目录。
3. 提交前自查：对 `git diff --cached` 输出做脱敏 grep（真实用户名、主机名、12 位以上随机 token、完整 MAC 均不得命中）。
4. 发现真实凭据已进公开仓库时处置顺序固定：**①先在设备上轮换真实凭据 → ②修 HEAD 提交 → ③ git filter-repo 清洗全历史 → ④ force push 分支与全部受影响 tag → ⑤通知协作者/清 CI 缓存**。历史清洗不能替代轮换（GitHub GC 滞后、fork 与搜索缓存不受控）。
5. 本仓库代理指令入口为 `AGENTS.md`（引用本文件）；对读不到 `CLAUDE.md` 的代理工具，本节同样生效。
