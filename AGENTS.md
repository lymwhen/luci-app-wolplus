# AGENTS.md — AI 编码代理须知

修改本仓库任何代码或文档之前，**必须先完整阅读 [CLAUDE.md](./CLAUDE.md)**。

## 强制红线（详见 CLAUDE.md「安全与脱敏规范」）

禁止将**真实用户名、密码、MAC 地址、个人域名、公网 IP、Token/密钥、设备主机名**写入仓库
（代码、文档、示例、测试数据、提交信息、Release notes 均包括）。
一律使用占位符或 RFC 保留示例：`AA:BB:CC:DD:EE:FF`、`example.com`、`198.51.100.x`、`<用户名>`、`your-secret-token`。

- 若发现真实凭据已入库：先在设备上轮换真实凭据，再用 `git filter-repo` 清洗历史，最后 force push 分支与 tag；只清洗历史是不够的。
- 未获用户明确授权不执行 commit / push / 发布。

## For agents

Read CLAUDE.md in full before changing anything. Credential hygiene is mandatory: never commit
real usernames, passwords, MAC addresses, domains, public IPs, tokens or hostnames; use placeholders
and RFC-reserved example values instead. If a secret was ever pushed: rotate the real credential
first, then rewrite history with git filter-repo and force-push branches and tags.