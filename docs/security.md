# 安全边界与生产检查单

## 防线

1. 身份：控制台使用账号密码和 HttpOnly 会话 Cookie；密码使用 bcrypt 哈希保存。每个 MCP 用户使用随机 256-bit access token；控制库只存 `HMAC-SHA256(pepper, token)`，禁用账号或撤销令牌立即阻止新请求。
2. 授权：资源和动作都必须匹配，默认拒绝。高层动作只向下包含，`query_read` 永远不能满足 `query_write`。
3. SQL：单语句守卫允许受控的 SELECT/INSERT/UPDATE/DELETE、当前资源内的 SHOW INDEX，以及固定 TRADITIONAL 格式的 EXPLAIN SELECT。EXPLAIN 内部 SELECT 继续通过 AST、WHERE、LIMIT 和 IN 数量检查；ANALYZE 和其他输出格式不开放。DDL、锁、危险函数、多语句、跨库和系统库均拒绝。
4. 凭据：客户端看不到数据库位置和凭据；每个资源使用一套受控连接凭据，读写动作由 Gateway 授权、SQL AST 守卫和资源限制共同控制。
5. TOCTOU：资源带版本号；读结果返回前和写事务提交前重新读取当前策略。资源更新使旧连接池失效。
6. 资源限制：最多 1000 行、1 MiB 结果、10 秒语句超时和最多 1000 行写影响量；部署值与授权值取最严格值。
7. 审计：保存 SQL 文本和指纹，但不记录参数/结果。读取审计失败时不返回结果；同一 request 由控制台按最终状态展示。

## 明确不保证的事项

- 这是资源级 RBAC 首版，字段脱敏只作用于已配置的列，不做行级过滤或通用 DLP。敏感数据仍应通过数据库视图、独立 schema 或目标账号权限隔离。
- 管理端已支持管理员/用户账号密码、角色隔离和会话；仍没有企业 SSO、MFA、CSRF 防护和细粒度管理员角色，生产应放在 HTTPS 和受限管理网络，并接入身份代理。
- 目标数据库密码由管理台直接提交，使用 `TOKEN_PEPPER` 派生的 AES-GCM 密钥加密后写入控制库，不通过资源列表或 API 返回；旧版环境变量 Secret 解析器仍作为兼容回退，不等于完整 Secret Manager。生产应建立密码轮换流程并保护 `TOKEN_PEPPER`。
- 控制库审计表可被拥有写权限的 DBA 修改；需要防篡改审计时，应同步导出到 WORM/对象锁存储或专用审计系统。
- 使用的 MySQL parser 是保守白名单的一部分，但不能替代目标数据库最小权限。升级 parser 后必须重新运行攻击语料测试。
- `affected_rows` 限制发生在事务内，超限会回滚；它不限制语句扫描成本，所以仍必须设置索引、超时和目标库级资源治理。

## 生产检查单

- [ ] HTTPS 终止、可信代理和管理/MCP 分域或分网
- [ ] 修改默认 `admin/admin_123`，并配置强 Token Pepper 与目标数据库密码
- [ ] 控制库账号只拥有自己的 schema 权限
- [ ] 每个资源使用独立、受控的目标库连接账号；账号只拥有业务 schema 所需权限，不拥有 DDL、FILE、PROCESS、SUPER 等额外权限
- [ ] 目标 MySQL 使用 TLS `required`，避免 `skip_verify` 和 `disabled`
- [ ] Secret Manager 注入和轮换演练
- [ ] 管理端 SSO/MFA、速率限制与来源限制
- [ ] 控制库备份、审计导出、保留期限和告警
- [ ] 针对业务视图的敏感字段隔离与导出限制
- [ ] 在生产等价 MySQL 版本上运行集成与故障注入测试
