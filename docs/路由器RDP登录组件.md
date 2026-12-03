# 路由器侧 RDP 登录组件（wol-rdp-login）

> `POST rapi/v1/session/create` 在**不改动 PC 任何安全设置**的前提下为指定用户创建会话，
> 供桌面会话（「应用」模式与远程桌面）挂载。连接由路由器发起，等价于人工 mstsc。
>
> 研究过程、判决依据与判读教训见 `docs/远程会话创建研究.md`；本文只讲实现。

## 1. 为什么需要它

WolAgent 以 `LocalSystem` 跑在 **Session 0**，冷开机时无用户会话，交互式计划任务无处挂载；
Windows 禁止服务用 `SetTokenInformation(TokenSessionId)` 跨会话投递（Vista 起硬限制）。
所以**凭空创建会话只能靠一次真正的 RDP 登录**。

## 2. 形态

| 项 | 值 |
|---|---|
| 源码 | `wol-rdp/`（Rust + [IronRDP](https://github.com/Devolutions/IronRDP) 0.17） |
| 产物 | `root/usr/share/wolplus/wol-rdp-login`，**3.2 MB，aarch64，statically linked, stripped** |
| 构建 | `scripts/build_rdp_login.ps1`（Docker 交叉编译，约 60–90 s） |
| 打包 | 产物不入 git；`build_ipk.py` 缺产物即失败；版本号含时间戳避免 opkg 跳过安装；同时输出稳定别名 `luci-app-wolplus_<arch>.ipk` 供 `releases/latest/download` 长期链接使用；简体中文 `.lmo` 由 `scripts/lmo.py` 从 po 生成并随包内置 |
| 运行时依赖 | **零**。不需要 python / pip / lua-openssl，不依赖 musl 版本 |
| NLA | **保留**（CredSSP），PC 侧 `UserAuthentication` 全程为 1 |

只用 4 个叶子 crate：`ironrdp-connector` / `ironrdp-async` / `ironrdp-tokio` /
`ironrdp-tls(rustls-ring)`。**不用 `ironrdp-client`**（0.1.0 与 0.17 依赖树版本错配，编译不过，
且会拖进 reqwest）。`NetworkClient` 由本仓库空实现顶掉，二进制内无 HTTP 客户端。

## 3. 关键实现要点（缺任何一个都会失败）

### 3.1 必须排空 socket —— 本组件最容易踩的坑

`connect_finalize()` 返回之后**不能只是干等**，必须持续 `read_pdu()` 把服务端数据读走：

```
pumped 344 PDUs / 2288857 bytes (342 fast-path) in 10116ms
```

不读的后果（实测）：桌面一起来就猛发显示更新，客户端不消费 → TCP 窗口填满 → 服务端显示子系统
阻塞 → **Winlogon 登录被卡住**，表现为"登录总是在客户端断开的那一刻才完成"，随后 shell 从未启动，
Windows 在 30 秒后把这个空会话回收：

```
（无 pump，hold=60）18:27:44 仲裁开始 → 18:28:42 登录成功 → 18:28:43 我们断开 → 18:29:13 会话注销
（有 pump，hold=10）18:43:00 仲裁开始 = 结束 = 登录成功 = Shell 启动通知   ← 全部同一秒
```

判据是 LSM 事件 **id=22「已收到 Shell 启动通知」**：有它会话就长存，没它 30 秒必被回收
（`MaxDisconnectionTime=0`，即并非策略，而是空会话清理）。**加大 hold 无法替代读取**——4 次
不同 hold（5/20/45/60 秒）都证明登录完成时刻恒等于断开时刻。

### 3.2 能力集不能退化

`client_build: 0` + `platform: UNSPECIFIED` + `bitmap: None` 会让服务端判定
「客户端操作系统类型是 (0, 0)」「客户端支持 RDP 7.1 或更低版本」，登录直接在服务端失败：

```
SendLogonErrorInfoToClient(WinlogonStatus: 0x9)  /  LSM id=36 ErrorCode=0x800708ca
```

必须填：`client_build: 26100`、`platform: WINDOWS`、`bitmap: Some(BitmapConfig{ color_depth: 32,
lossy_compression: true, codecs: client_codecs_capabilities(&[]) })`（空配置即库默认 RemoteFx）。
修复后 `id=36` 与 `WinlogonStatus` 彻底消失。

### 3.3 总超时必须以 hold 为基础

内部 `timeout` 若写成常量（曾为 40 s）且小于 `--hold`，会在登录刚成功的瞬间把连接掐掉并报
`FAILED ... Elapsed`。现为 `hold + 150` 秒。

## 4. 参数与退出码

| 参数 | 说明 |
|---|---|
| `--pass-file` | 口令仅此途径传入，读取后**立即 unlink**，不落命令行与日志 |
| `--wait` | WOL 唤醒后等待 3389 就绪（TCP 轮询） |
| `--hold` | 排空 socket 的秒数，默认 **10**（实测 5/10/20 均通过，取 10 留慢盘余量） |
| `--no-nla` | 退化为 TLS-only（无 CredSSP），仅供排障，需 PC 关 NLA，不推荐 |
| 退出码 | `0` 会话已确保 / `1` 等端口超时 / `2` 连接或认证失败 |

## 5. 实测结论（2026-11-29，ImmortalWRT(aarch64) + Windows 10 Pro 22H2 (19045.6466)）

| 场景 | 结果 |
|---|---|
| 生产路径 `App→rapi→二进制`，冷创建 | ✅ **+2 秒**检出会话，>45 秒仍存活 |
| 冷创建（profile 已存在、无会话） | ✅ 5/5，每次 `id=21 登录成功` + `id=22 Shell 启动` |
| **连 profile 都没有的首次登录** | ✅ 同样成功（此前的"不稳定"结论是未读 socket 造成的假象） |
| PC 侧设置 | ✅ 全程 `UserAuthentication=1` `SecurityLayer=2`，未重启任何服务 |
| NLA 密码学在 aarch64 上的正确性 | ✅ ring/ARMv8 认证通过（算错即失败） |

典型成功序列：

```
18:43:00 id41 开始仲裁 → id42 结束 → id21 会话登录成功 → id22 Shell 启动通知
18:43:19 id24 会话已断开连接（我们主动结束 hold）
（此后无 id23 注销 —— 会话存活）
```

## 6. 收益

路由器 overlay **189.2 MB → 106.1 MB，回收 83 MB**；删除 46 个 `python3-*` 包 + `libpython3`
+ 4 个 pip 包 + 手工拷入的 `rdpy3`，**9 处 py2→py3 手工补丁一并消失**，不再有"刷机即丢且无法
重放"的隐患。

## 7. 已知系统限制

- **Home 版 Windows 无 RDP 服务端**，任何方案都建不了会话。
- **多用户并发会话与 RDPWrap 实测兼容**（本机 `C:\Program Files\RDP Wrapper`，含 `RDP_CnC.exe`，
  `TermService\Parameters\ServiceDll` 指向 `rdpwrap.dll`）。2026-11-29 压测：一次性账户的 RDP 会话
  保持 Active 的 40 秒内，`console`(otheruser) 与远端会话**同时 Active 共 27/45 次采样，console 从未
  变为 Disconnected**。本组件只走标准 RDP 协议：不改 termsrv.dll、不改许可、不写任何注册表，
  因此不会让多会话配置失效。`fSingleSessionPerUser=1` 仅约束"同一用户单会话"，与本功能无关。
  注意 RDPWrap 本身会因 Windows 更新替换 termsrv.dll 而失效，需另行维护 ini，与本组件无关。
- **rustls 后端仅 TLS 1.2+**：Win7/2008R2 未打 TLS1.2 补丁会失败。
- **不可把 TLS 配成 1.3-only**。此条来自公开资料与厂商实现者反馈（Win11 / Server 2022 及更早
  的 RDP listener 不接受 TLS 1.3，Server 2025 才支持）；**本机是 Win10 22H2，未在本机验证**。
  同理，上文 TLS/协议矩阵中涉及 Win11 与 Server 的表述均属外部信息，不是本机实测。
- 域策略强制 NLA 时本组件正好契合（本就不需要关 NLA）。
- Windows 客户端 SKU 的并发会话上限会限制"多用户同时建会话"；同一用户重复创建为复用。

## 8. 构建踩坑（勿再犯）

1. `messense/rust-musl-cross:aarch64-musl` 的 `/root/.cargo/config.toml` 里 linker 名
   `aarch64-linux-musl-gcc` 在该镜像**不存在**（真实前缀 `aarch64-unknown-linux-musl-*`）。必须显式
   覆盖 linker/CC/CXX/AR/RANLIB，否则退回宿主 `ld` 并报 `Relocations in generic ELF (EM: 183)`。
2. **不要**把 `CARGO_HOME` 指到共享卷：屏蔽镜像配置，且复用他工具链的 artifact 会触发
   `the linked deriver requires the __rustc_version_hash flag`。
3. **不要**用 `--platform linux/arm64` 走 qemu 全模拟（20+ 分钟）；交叉 gcc 约 70 秒。
4. **不要**加 `RUSTFLAGS=-C target-feature=+crt-static`：rustflags 也作用于 proc-macro 并破坏其
   ABI；musl target 本就静态链接。
5. 同日重复构建必须递增版本号，否则 `opkg install` 静默跳过，路由器仍跑旧二进制。
6. 判读 Windows 侧行为时**不要相信 LSM 的「源网络地址」**——它会被后续事件继承。用通道集合
   （mstsc 会开 cliprdr/rdpdr/rdpsnd/DisplayControl）或 RdpCoreTS 的连接事件来归属连接。

## 9. Go 版本（wol-rdp-go）

> 2026-12-02 新增。目的：**覆盖 Rust 版编不了的 mips/mipsle 机型**（ring 的汇编后端仅支持
> x86/x86_64/arm/aarch64），并且构建不再依赖 Docker。Rust 版（`wol-rdp/`）**保留**，
> 两者产物同名同路径（`root/usr/share/wolplus/wol-rdp-login`），二选一构建即可。

| 项 | 值 |
|---|---|
| 源码 | `wol-rdp-go/`（Go + [grdp](https://github.com/tomatome/grdp)） |
| 依赖 | `grdp-fork/`（本仓内补丁副本，改动清单见 `grdp-fork/PATCH.md`；go.mod 用 replace 指向它） |
| 产物 | 4.8–5.9 MB（strip + `-s -w`；UPX 可压回 ~2 MB） |
| 构建 | `scripts/build_rdp_login_go.ps1 -Arch arm64`（纯 Go 交叉编译，`CGO_ENABLED=0`，秒级，无需 Docker） |
| 已验证架构 | linux/arm64、arm、386、amd64、mips、mipsle 全部编译通过 |
| 接口 | CLI 参数、stdout 前缀、退出码与 Rust 版逐字对齐，rapi / session/log 零改动 |

### 与 Rust 版的行为差异

- 无 fast-path 泵统计行（grdp 不暴露 PDU 计数），hold 期间由 grdp 内部读循环排空 socket，等价 3.1；
- NLA 失败传播已在 fork 中修复（x224/tpkt 原来只 `glog.Error` 不发事件，会挂到总超时）；
- 剪贴板/文件流为 no-op 桩（无头登录不需要）；
- Kerberos 域账号同样不支持（CredSSP 走 NTLMv2，与 Rust 版一致）；
- `--no-nla` 请求 PROTOCOL_SSL，凭据经 ClientInfo 自动登录。

### 验证记录

- [x] 2026-12-03：京东云亚瑟（qualcommax/ipq60xx，aarch64）真机替换 Rust 版二进制，
  NLA 会话创建实测成功（`SESSION READY ... result=0`）。原 Rust 版备份于设备 `/root/wol-rdp-login.rust.bak`。
- [x] 2026-12-03：`Makefile` 已恢复 `LUCI_PKGARCH:=all`（见 wolplus commit 6977d60）。
- [x] 2026-12-03：wrt_release 方式一集成通过 GitHub Actions 实测（run 46926138908，
  `jdcloud_ipq60xx_immwrt_mini`）：update 阶段自动 `go build linux/arm64` 注入并成功出固件。
- [x] 2026-12-03：全链路闭环——RE-SS-01 真机刷入 CI 产出的 mini 固件（包版本 2.2-20261203，
  Go 版组件由 CI 自动注入），rtoken 配置、rapi CGI、NLA 会话创建全部正常。
- [x] 2026-12-03：amd64 分支 CI 注入路径验证（run 47016237587，x64_immwrt + wolplus fragment）：
  `wol-rdp-login 编译完成：linux/amd64 5.1M`。该 run 整体失败系 x64 配置的 host rustc 工具链编译问题，与本组件无关。
- [ ] mipsle 真机实测：待矩阵中出现启用 wolplus 的 mips 机型时进行（编译已验证）。
