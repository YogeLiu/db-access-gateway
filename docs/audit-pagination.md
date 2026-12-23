# 审计列表的有界查询

`GET /api/v1/admin/audits` 使用主键倒序游标分页，不再返回全历史总数或支持深页码跳转。前后端须一起发布。

- 首页：`?page_size=20`。
- 下一页：`?page_size=20&cursor=<上次响应的 next_cursor>`。
- 响应：`{"items":[],"page_size":20,"next_cursor":""}`。空游标表示没有下一页。
- `cursor` 是正整数 ID 的字符串，客户端应原样传递，不能转换为 JavaScript Number。
- `page_size` 默认 20，允许 1～100。旧 `page=1` 参数仍可用于首页；其他页码返回 400。原 `page`、`total`、`total_pages` 响应字段已删除。
- 列表保留每个 `request_id` 只显示最大 ID 记录的语义。并发插入不会使后续页发生 OFFSET 位移；浏览不是历史快照，新状态可能影响后续结果。刷新回到最新记录。

## 查询和资源边界

查询从主键倒序读取，使用 `(request_id, id)` 覆盖索引排除历史重复记录，仅取 `page_size+1` 条结果。没有全表计数、全历史分组或 OFFSET。不是物化全历史列表后再截取 20 行。

MySQL `MAX_EXECUTION_TIME(2000)` 限制 SELECT 执行时间，Go Context 的 3 秒预算还包括连接池等待与结果读取。超时返回 503 / `audit_timeout`，不回退到昂贵的旧查询。大量历史重复记录等异常分布仍可能达到预算；超时不是自动重试信号。

覆盖索引 `idx_audit_request (request_id, id)` 由启动迁移自动创建。审计表很大时，首次启动会在建索引上花费时间，建议在低峰期升级。

前端仅在概览或审计页读取审计记录。用户、资源、授权等变更后的工作区刷新不再读取审计列表。审计加载失败不会阻止其他管理数据展示。离开页面、翻页或刷新时取消旧请求，避免过期响应覆盖新页。

## 验证

```sh
go test ./internal/control ./internal/api
cd web && node tests/audits.mjs && npm run build
# 使用已安装的 Chrome，验证真实浏览器中的按需加载、翻页、取消及错误隔离：
CHROME_BIN=/path/to/chrome node tests/audits-browser.mjs
```

在可丢弃的 MySQL 测试实例上设置 `TEST_MYSQL_DSN`，再执行：

```sh
go test ./internal/control -run TestAuditCursorMySQL -v -count=1
```

该测试创建并删除独立的临时命名数据库，需要 CREATE/DROP DATABASE 权限。严禁连接生产。测试生成 30,000 行含重复请求的历史数据，检查去重、并发新增后的翻页、末页和空页，并通过会话 `Handler_read%` 增量检查首页及深页没有扫描全历史。

## 生产发布检查

1. 确认迁移完成、覆盖索引存在。
2. 前后端一起发布；使用页码的外部管理 API 客户端需要改为游标。
3. 对首页、连续翻页和末页检查耗时、慢查询和 `audit_timeout`。
