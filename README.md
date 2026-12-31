# ClanReach

面向外贸、批发和 B2B 小团队的自托管开发信 CRM：一个 Go 程序加一个 SQLite 文件，不依赖外部数据库和队列；管得住发信量，认得出退信和换了邮箱的回信，AI 用你自己的密钥，客户数据存在自己的服务器上。

## 快速开始

需要 Docker：

```bash
cp .env.example .env
docker compose up -d --build
```

打开 `http://localhost:8080` 注册。**第一个注册的人就是管理员**，注册完入口就关闭。请先注册，再开放外网。

不用 Docker 时，装好 Go 1.26，同样先复制 `.env`，再在仓库根目录运行：

```bash
go run .
```

进去以后，在「我的邮箱」填发信和收信的邮箱，在「设置」里填 AI 密钥。真实群发还需要 HTTPS 域名和寄件地址，见[部署](docs/deployment.md)。

## 能做到什么

### 发得出去，也不伤域名

- 每个邮箱单独设每天上限。发满后剩下的人留着，第二天同一时间自动接着发。
- 新邮箱可以预热：第 1 天最多 10 封，之后每个发过开发信的日子加 5 封，直到你设的上限。
- A/B 测试按回复率判定，样本不够或差距可能是碰巧时，如实写「没比出明显差别」。
- 能检查发信域名的 SPF、DKIM 和 DMARC。

先试用、不打扰客户，在 `.env` 里加一行：

```dotenv
# 所有外发邮件只投递到这个地址，网页电话也只许拨白名单
TEST_REDIRECT_ALL_MAIL_TO=me@example.com
```

规则细节见[发信与 A/B 测试](docs/outreach-and-ab.md)。

### 不漏回信，不错发跟进

程序每 5 分钟读一次收件箱，垃圾箱也看，全程只读：

| 收到的信 | 系统怎么做 |
|---|---|
| 地址永久无效的退信 | 标成退信，不再跟进；暂时没送到的不算 |
| 客户换了邮箱，或同事帮着回 | 按邮件对话对上，算原来那家店的回信 |
| 只有公司域名对得上 | 放进「可能是客户回信」，等你确认 |
| 对方要求退订 | 停止发信 |

客户发来的附件可以直接下载，能直接运行的危险文件不保存。大小和存放位置可以改，下面是默认值：

```dotenv
ATTACHMENTS_DIR=data/attachments
ATTACHMENT_MAX_MB=10
ATTACHMENT_TOTAL_MAX_MB=20
```

### 从找客户到转给销售

```text
按国家和地区找新客户 → AI 逐家评分 → 入库、分配负责人 → 发开发信 → 收到回信 → 设提醒或转给销售
```

- 找客户的任务可以随时取消，重启后接着做，评过的不会重复花钱。
- AI 支持 DeepSeek、OpenAI 兼容接口、Azure OpenAI、Gemini 和 Vertex AI。写信和分析可以用不同的服务商。
- 每人用自己的邮箱收发信。管理员和成员权限分开，回信正文只有收信人自己能看。

### 一台机器就能运维，也能接 AI 助手

- 每天自动备份数据库、图片和附件，不用停机。主密钥 `master.key` 不进备份，要单独保管。
- 支持密码、Passkey 和第三方账号（OIDC、OAuth2）登录。
- 自带 MCP 接口（Streamable HTTP）。发送活动和回复客户都分两步：第一次调用只返回预览和 `confirm_token`，你同意后带上它再调用一次才会发出。

```http
POST /mcp HTTP/1.1
Host: crm.example.com
Authorization: Bearer <在「设置」里生成的令牌>
Content-Type: application/json

{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_campaign","arguments":{"id":12}}}
```

工具列表和确认规则见[集成](docs/integrations.md)。

## 文档导航

| 想做什么 | 看这里 |
|---|---|
| 放到公网、配反向代理、查环境变量 | [部署](docs/deployment.md) |
| 设每天上限、预热、A/B 测试、行业和时区 | [发信与 A/B 测试](docs/outreach-and-ab.md) |
| 邀请同事、分配邮箱、重置密码、第三方登录、Passkey | [团队与登录](docs/team-and-auth.md) |
| **备份与恢复**、保管主密钥、升级 | [备份与恢复](docs/backup-and-restore.md) |
| 接 AI 助手（MCP） | [集成：MCP](docs/integrations.md#mcp-接口) |
| **HiDeck 网页电话** | [集成：HiDeck](docs/integrations.md#网页电话hideck) |
| 反向代理示例文件 | [`deploy/nginx.conf`](deploy/nginx.conf)、[`deploy/Caddyfile`](deploy/Caddyfile)、[`deploy/docker-compose.caddy.yml`](deploy/docker-compose.caddy.yml) |
| 报告漏洞、了解账号保护 | [SECURITY.md](SECURITY.md) |

## 开发与测试

```bash
go vet ./...
go test ./...
```

测试不会连接真实的邮箱、AI 或电话接口。

## 使用须知

- 发开发信要遵守收件人所在地的法律，例如美国的 CAN-SPAM 和欧盟的 GDPR。请保留退订链接，对方要求停止时就停。
- 用 AI 和搜索功能时，相关内容会发给你选的服务商。
- 有些邮箱会提前加载图片，打开记录会有误差。
- 通话文字稿和录音在有些地区要先告知对方。
- HiDeck 是另一个项目，许可证只允许非商业使用，用它打生意电话前要先取得作者授权。

## 许可证

[AGPL-3.0](LICENSE)。改了代码再对外提供服务时，也要公开你的改动。第三方组件见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

by xlclan
