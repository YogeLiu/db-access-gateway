# MCP 客户端与字段脱敏

Access Token 页面下方常驻 Claude Code / Codex 两份 MCP 配置，各有复制按钮。
配置始终只引用 DB_ACCESS_TOKEN 环境变量，不读取或嵌入真实 Token。
Token 列表通过眼睛图标切换明文 / 脱敏；开关仅影响列表。
页面创建 Token 不再选择有效期，新建默认永久有效；不修改旧 Token 的有效期。
删除会永久移除本人指定 Token 的数据库记录，删除后失效且不再展示，不自动清理其他 Token。
新 Token 使用 AES-GCM 加密保存，密钥由服务端 Token pepper 分离派生；认证仍使用摘要。
仅登录的所属用户能获取有效 Token 原文，返回禁止缓存，不在列表接口暴露原文。
密文绑定 Token 和用户 ID；必须妥善保管服务端 pepper，变更它会影响解密与认证。
升级前只有摘要的旧 Token 无法恢复原文，需要新建 Token 使用此功能；不自动撤销旧 Token。
复制按钮复制变量配置，客户端启动前需设置 DB_ACCESS_TOKEN 为完整 Token（不含 Bearer 前缀）。
Claude Code 使用 Authorization: Bearer ${DB_ACCESS_TOKEN}；Codex 使用 bearer_token_env_var = "DB_ACCESS_TOKEN"。
在同一终端设置变量后启动客户端，或由环境管理工具注入；GUI 启动的客户端也需要继承此变量。
网关地址默认使用浏览器当前来源，请按客户端实际可访问地址调整。
不要把含真实 Token 的环境文件或命令提交到代码仓库。

- Codex：合并到 ~/.codex/config.toml。
- Claude Code：合并到项目 .mcp.json。

配置格式参考：
https://developers.openai.com/codex/mcp/
https://code.claude.com/docs/en/mcp

管理员在“字段脱敏”依次选择数据库资源、数据表，之后才请求并展示该表字段。
支持搜索表名、搜索字段和字段分页。字段显示方式如下：

| 模式 | 返回值 |
| --- | --- |
| 明文 | 原始值，未配置字段的默认方式 |
| 半脱敏 | 自定义保留前后 Unicode 字符数（各 0–64），中间固定四个星号；长度不超过保留位数总和时全隐藏 |
| 姓名（按字数） | 两字保留第二字，三字及以上保留首尾；隐藏部分固定一个星号，少于两个字时全隐藏 |
| 内容脱敏 | 对指定报文列中的可识别姓名、手机号、身份证及明确字段标识的银行卡逐项处理；异常或超限时整段隐藏 |
| 全脱敏 | 固定六个星号 |

NULL 始终保持 NULL；脱敏的非空数字等值返回字符串。
新增半脱敏规则默认手机号格式：前 3 后 4，例如 13812345678 → 138****5678。
半脱敏还提供首尾（前 1 后 1）、证件号（前 6 后 4）快捷格式与样例预览；姓名自动规则单独选择“姓名（按字数）”。
历史规则升级后仍保留前 1 后 1，不自动改变已有策略。
规则作用于该逻辑资源所有 MCP 用户，不修改目标数据库数据。
同一物理数据库登记为不同资源时，各资源需分别配置。

原 SQL 直接在目标数据库执行，WHERE、JOIN 条件、排序和分组使用原始值。
网关按输出列的字段来源，在读取结果行后脱敏；支持别名、星号、子查询、
UNION 和允许的内置函数。引用敏感字段的表达式结果也脱敏，COUNT 计数保持原值。
同一输出涉及不同脱敏策略时使用全脱敏；无法确定输出来源时拒绝返回数据。
暂不支持 USING 和 NATURAL JOIN。
包含非明文规则的资源拒绝写入、视图和非白名单函数；
无法解析、未知表和无法加载规则/元数据时拒绝返回数据。
这是字段显示控制，不是差分隐私或防止所有统计推断的系统。

规则与资源版本在同一事务更新，旧版本的在途查询会在返回结果前被拒绝。
审计继续记录用户提交的原始 SQL，不记录查询结果；
SQL 文本中的用户输入字面量并不由字段脱敏规则清洗。

验证：go test ./...；MySQL 集成测试需设置 TEST_MYSQL_DSN，
运行 go test ./internal/masking -run TestMySQLMasking -v。
测试仅建立会话级临时表并写入合成数据，不修改业务表。

## 姓名按字数自动脱敏

列表/保存接口路径不变：GET/PUT `/api/v1/admin/resources/{id}/masking`。
新增 `mode: "name"`，按 Unicode 字符计数，不使用 keep_prefix / keep_suffix 调整保留位置。

```json
{"table_name":"member_insured","column_name":"name","mode":"name"}
```

- 两字：`张三` → `*三`。
- 三字：`张小明` → `张*明`。
- 四字及以上：`欧阳小明` → `欧*明`。
- 一个字或空文本 → `******`；NULL 保持 NULL。
- 姓名隐藏部分固定一个星号，不按隐藏字符数补齐。
- 同一输出合并不同模式仍使用全脱敏；name 与 name 的组合不受无关的前后保留位数影响。

启动迁移会把 `masking_rules.mode` 的 ENUM 扩展为包含 name 和 content，已有规则不变。
历史 partial 规则不自动转为 name；需在页面重新选择“姓名（按字数）”并保存。
先完成新版本部署、确认旧实例退出，再启用 name 规则；旧程序不识别新模式，会拒绝相关资源查询。


## JSON 与长文本内容脱敏

管理员对具体报文列选择 `content`，该单元格中的全部已识别实体应用固定规则：姓名两字保留末字、多字保留首尾；手机前 3 后 4；身份证、银行卡前 6 后 4。姓名隐藏部分固定 `*`，手机号、身份证和银行卡隐藏部分固定 `****`，非空值长度不足时为 `******`。手机号空字符串保持空字符串且不计入命中数，NULL 保持 NULL。不会默认扫描所有字符串列，也不会自动修改已有 full/name/partial 配置。

```json
{"table_name":"request_log","column_name":"request_body","mode":"content"}
```

JSON 对象、数组和字符串内嵌 JSON 可递归处理。字段按完整词段识别，支持下划线、短横线、点、空格以及 camelCase / PascalCase / 连续大写缩写。大小写不影响显式别名识别；任意业务前缀需要明确词段边界，不从连续小写串中猜词（例如 `crm_holder_name` 可识别，`crmholdername` 不保证识别）。

- 手机：phone、mobile、phone_no、mobile_no、mobile_phone、telephone、tel、cellphone、手机号、手机号码、联系电话等；支持 `crm_customer_mobile_no` 等业务前缀以及 no/number/num 后缀。
- 证件：id_card、id_card_no、id_number、idno、identity_card、identity_no、certif_id、certif_no、cert_no、certificate_no、certificate_id、cred_no、sfz、zjhm、身份证号/号码、证件号/号码等；支持 `legal_person_id_card`、`crmHolderIDCardNo` 等词段组合。
- 姓名：real_name、full_name、account_name、customer_nm、insuredName1 等显式别名，以及人员角色后跟 name/names/nm/full_name 的字段。支持 applicant、insured、insurant、policyholder、beneficiary、member、customer、contact、proposer、claimant、payee、payer、pay_man、patient、recipient、guardian、operator、owner、holder、reviewer、auditor、handler、entrust、self、oneself、real、legal_person、agent。
- 人员对象中的 name/names/nm 和 card_no/card_number/card_num 分别按姓名和证件处理；数组、带业务前缀的角色及常见复数角色沿用同样规则。`company_applicant` 是企业投保人，普通 name 不按个人姓名处理。product.name、company.name、channel.name 及无人员语义的裸 name 不因名字长度被猜测为人名。
- 银行卡：bank_card、bank_account、debit_card、credit_card、settlement_card_no、pay_card_no、bank_num、yhk、银行卡号、银行账号及带词段边界的业务前缀、no/number/num 后缀。裸 cardNo 在人员对象外不直接判定为银行卡，避免把产品卡号等业务字段误脱敏；不增加无标签银行卡数字猜测。

业务 ID（request_id/user_id/policy_id 等）和敏感字段的元数据（例如 phone_type、customer_mobile_no_status、bank_card_no_count）仅对原子标量跳过数值兜底匹配。字符串必须只含 ASCII 字母、数字、下划线、短横线、点或星号；对象、数组、内嵌 JSON、包含敏感值的描述仍递归扫描。明确的敏感值字段优先脱敏。

已知敏感键的字符串/数字整体按语义处理，异常对象、数组和布尔值整段隐藏，null 保留。其他字符串叶子继续识别文本。JSON 重新序列化，未命中的数字保持原始精度，敏感数字转为字符串；结果单元格仍是字符串，不能用于字节级签名比对。

自由文本支持独立 11 位手机（1[3-9] 开头）和通过出生日期、校验位检查的 18 位身份证。候选两侧不能紧邻 ASCII 字母或数字，不从长订单号中截取手机。裸手机/有效身份证优先按文本处理，其他合法 JSON 标量保留其 JSON 含义。

带标签文本支持：姓名、投保人姓名、被保人姓名、投保人、被保人；手机号、手机号码、手机、联系电话；身份证号、身份证号码、身份证。标签后需要冒号、全角冒号或等号，值到中英文逗号/分号、换行或引号为止；也支持单双引号包裹的标量。已标识的异常值仍保护，结构化敏感值整体隐藏。全部候选从原文提取，同区间去重，重叠区间保守合并隐藏，不对替换后的结果再匹配。

单元格上限 256 KiB，嵌套上限 16 层，查询累计内容扫描上限 2 MiB（按处理前原始内容字节计）。超限、重复 JSON 键、损坏的疑似 JSON、无效 UTF-8 都整段返回 `******`；超过查询累计预算的当前及后续非空内容列全部隐藏，空字符串作为零扫描成本例外保持空串。查询取消/超时则整次查询失败，不返回部分结果。

内容列原列、别名和星号输出可以处理；引用内容列的拼接、截取、编码、算术、CASE 或标量子查询表达式全隐藏。直接列通过派生表别名传递仍使用内容脱敏，COUNT 沿用计数例外，不开放 JSON_EXTRACT。与其他非明文策略混用取全脱敏。

只读预览接口：`POST /api/v1/admin/resources/{id}/masking/preview`，参数 `{"mode":"content","sample":"合成样例"}`。仅管理员可访问，检查资源存在，不连接业务数据库，不保存样例、不更新版本、不记录样例审计。请求体最大 2 MiB，解码后样例最大 256 KiB，超限返回 400 或 413；10 秒处理上限。响应包含 masked_sample、matches（name/phone/id_card/bank_card）、fully_hidden、reason；整段隐藏时命中数归零。页面只有主动点击才发送，输入或字段变更后废弃旧请求结果。

未知别名、无标签姓名、百分号/Base64 编码、XML/HTML 和压缩载荷不保证识别，要求严格不暴露个人信息的字段应选择全脱敏。原始 SQL 的字面量和其他系统日志不在此功能保护范围内。

`content` 与 name 使用同一次启动迁移。所有服务实例完成升级后再对少量指定列启用；异常回退为 full，不回退为 plain。

### 不处理的内容

明确证件字段无需通过身份证校验码检查，字符串及数字均按字段语义保护。银行卡命中单独计入 `matches.bank_card`，不混入身份证计数。不做姓名词典推断、无标签银行卡猜测、XML/HTML 处理，也不脱敏生日、地址、邮箱和保单号。回归样例全部为合成数据。
