# 验证记录

## 2026-12-23

| 检查 | 结果 |
|---|---|
| `TEST_MYSQL_DSN=... go test -race ./...` | MySQL 8.4.11 与 5.7 均通过，含端到端、取消、脱敏、审计分页和迁移升级测试 |
| `go vet ./...` | 通过 |
| `npm run build`、`node tests/audits.mjs`、`node tests/mcp-config.mjs` | 通过 |
| `node tests/audits-browser.mjs`（Chrome） | 通过 |
| 旧版程序建库后启动新版程序（MySQL 8.4） | 迁移版本 18 → 21，原账号可登录，SIGTERM 正常退出 |

未执行：`npm audit`（当前 registry 不支持）、`govulncheck`、镜像构建，以及经过反向代理的断连取消。

## 2026-09-21

| 检查 | 结果 |
|---|---|
| `go test -race ./...` | 通过；除权限/SQL 语料外，覆盖连接缓存的 32 并发冷启动合并、资源更新时在途连接拒绝、加密数据库密码和单资源凭据解析 |
| `go vet ./...` | 通过 |
| `CGO_ENABLED=0 go build ... ./cmd/gateway` | 通过；生成静态、strip 后的 linux/amd64 二进制 |
| `npm run build` | 通过；TypeScript project build 与 Vite production build 成功 |
| `npm audit --omit=dev` | 0 vulnerabilities |
| `govulncheck ./...` | 升级两个间接依赖后重跑，No vulnerabilities found |
| Compose / CI YAML 解析 | 通过 |
| 派生代码归属 | `LICENSE`、`NOTICE`、`THIRD_PARTY_NOTICES.md` 与源文件修改标记齐全 |

### 当时未执行

当前工作容器没有 Docker，且权限策略禁止安装 MySQL/MariaDB 守护进程，所以没有在此环境启动 Compose 做真实网络集成测试。当前 Compose 只管理 Gateway 的 Control MySQL；业务数据所在的目标 MySQL 需要使用已有实例，应在有 Docker 和目标数据库访问权限的环境执行：

```bash
docker compose \
  --env-file .env.prod \
  -f docker-compose.prod.yml \
  up --build -d
```

然后在管理台添加一个已有目标 MySQL 资源，直接填写连接账号和密码，并在添加资源弹窗的 Database 区域登记多个数据库，测试连接；再在“授权判定测试”中核对 Gateway 的读写授权矩阵。这一项是发布前必须完成的验证门禁。
