<p align="center">
  <img src="./assets/readme/hero.svg" width="100%" alt="ClanReach：外贸、批发和 B2B 小团队的自托管开发信 CRM。每日上限与预热，永久退信自动停发，换邮箱回信也认得，A/B 测试按回复率检验。">
</p>

<p align="center">
  <a href="#界面预览">界面预览</a> ·
  <a href="#为什么选-clanreach">为什么选它</a> ·
  <a href="#核心能力">核心能力</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#文档导航">文档导航</a>
</p>

**ClanReach 是面向外贸、批发和 B2B 小团队的自托管开发信 CRM。**

把客户名单、询盘记录和发信域名留在自己手里——无需按席位/邮箱给海外 SaaS 交月费，也不用拿做订阅群发（Newsletter）的工具硬凑冷开发信流程。它就是一个 Go 程序加一个 SQLite 文件，**不依赖 Postgres、Redis 或消息队列**，一台普通 VPS 就能稳跑；AI 直接接你自己的密钥（DeepSeek、OpenAI 兼容接口、Gemini 等）。

## 界面预览

以下界面均使用虚构演示数据，截取自 ClanReach 实际 Web 页面：

<p align="center">
  <img src="./assets/readme/screen-replies.png" width="100%" alt="回信收件箱：自动识别客户换采购邮箱回信、垃圾箱捞回询盘、AI 意图分类与疑似回信人工确认">
</p>
<p align="center"><sub><b>不漏回信：</b>每 5 分钟只读扫描收件箱和垃圾箱；客户换采购邮箱回信自动归到原店，AI 标出「要价格/样品」等意向分类，拿不准的同域名来信单独等你确认。</sub></p>

<p align="center">
  <img src="./assets/readme/screen-campaign.png" width="100%" alt="活动与 A/B 测试复盘：按真实回复率做统计显著判定，自动统计永久退信与转销售结果">
</p>
<p align="center"><sub><b>发得稳、测得准：</b>A/B 测试只按真实回复率做显著性检验（不被苹果预加载污染的打开率误导），胜出版本自动发给剩余收件人；永久退信自动停发。</sub></p>

<p align="center">
  <img src="./assets/readme/screen-customers.png" width="100%" alt="客户档案与跟进提醒：AI 评级、调研报告、负责人分工与到期跟进提醒">
</p>
<p align="center"><sub><b>线索接得住：</b>AI 自动评级与调研结论直接带入写信和起草回复，配合负责人分工、到期提醒与一键转销售，整个团队接得住每一条询盘。</sub></p>

## 为什么选 ClanReach

| 维度 | 商用冷邮件 SaaS | 开源订阅群发工具（Newsletter） | ClanReach |
|---|---|---|---|
| **费用与数据归属** | 按邮箱/席位按月付费，客户名单和询盘存在云端 | 自托管免费 | **自托管免费（AGPL-3.0）**，客户与往来记录全在本机 |
| **冷开发信机制** | 有预热、退信和跟进 | 面向已订阅用户群发，缺少冷邮件控量与对话匹配 | **专为 B2B 冷开发信设计**：预热、退信停发、换邮箱回信归因、A/B 显著检验 |
| **AI 找客与协同** | 线索库和 AI 写作常另收高额套餐费 | 通常不带 | **自带密钥（BYOK）**：按地区找客评分 + 调研写信 + 原生 MCP 两步确认 |
| **部署运维** | 免部署 | 常依赖外部数据库/队列 | **单机零中间件**：Go + SQLite，每天不停机自动备份 |

- **适合**：1–20 人的外贸 SOHO、工厂外贸部、B2B 批发与品牌出海小团队，用自有企业邮箱精准开发海外客户、需要把询盘稳稳接住。
- **不适合**：百万级订阅群发（Newsletter / 促销 EDM），或靠大批临时域名暴力群发垃圾邮件的场景。

## 核心能力

<p align="center">
  <img src="./assets/readme/workflow.svg" width="100%" alt="五步工作流：找客评分，控量外发，只读收信，销售协同，单机运维。客户和往来记录都在本机，下一轮接着用。">
</p>

### 1. AI 按地区找客评分，中断续跑不重复烧钱

- 按国家和地区搜索目标店铺，AI 逐家评估品牌契合度与商业价值并写出调研摘要，合格的直接入库并分配负责人。
- 找客任务可随时取消、服务重启后接着跑，评过的店不会重复花 AI 额度。
- 支持 **DeepSeek、OpenAI 兼容接口、Azure OpenAI、Gemini 和 Vertex AI**，写信和调研分析可以分开配不同模型。

### 2. 防烧域名的可控外发与统计显著 A/B 测试

- **独立限额 + 自动顺延**：每个邮箱单独设每日发信上限；当天发满后剩下的人自动留到第二天同一时间接着发。
- **新邮箱预热**：第 1 天最多 10 封，之后每个发过开发信的日子自动 +5 封，平滑爬升到你设的上限。
- **不骗自己的 A/B 测试**：只按回复率判定胜负（每版至少 30 封、合计至少 6 封回复且 Fisher 精确检验 `p < 0.05`）；样本不够或差距可能是碰巧时，如实写「没比出明显差别」。
- **发前自检与安全试跑**：内置 SPF / DKIM / DMARC 域名检查。正式发给客户前，在 `.env` 加一行即可安全演练全流程：

```dotenv
# 所有外发邮件只投递到这个地址，网页电话也只许拨白名单
TEST_REDIRECT_ALL_MAIL_TO=me@example.com
```

规则细节见 [发信与 A/B 测试](docs/outreach-and-ab.md)。

### 3. 每 5 分钟只读收信：不漏询盘，不错发跟进

程序每 5 分钟通过 IMAP 只读扫描收件箱和垃圾箱，不改动原邮箱里的邮件状态：

| 收到的信 | 系统怎么做 |
|---|---|
| 地址永久无效的退信（`5.x.x`） | 标为退信，立即停止后续跟进；临时拒收（`4.x.x`）不算 |
| 客户换了个人/采购邮箱，或同事帮着回 | 按邮件对话线索自动归到原来那家店，并支持一键加为新联系人 |
| 只有公司域名对得上 | 放进「可能是客户回信」，等你人工确认后再停跟进 |
| 对方要求退订或外出自动回复 | 退订自动停发，自动回复归入「系统已处理」不干扰主收件箱 |

客户发来的附件可直接下载，能直接运行的危险文件默认不保存；附件路径和大小限制见 [部署与环境变量](docs/deployment.md#数据和密钥)。

### 4. 团队分工、单机运维与 AI 助手（MCP 两步确认）

- **多人协作与隐私隔离**：每人用自己的邮箱收发信，管理员与成员权限分开，**回信正文只有收信人本人能看**；支持给客户设到期提醒、把高意向询盘一键转给销售。
- **轻量安全运维**：每天不停机自动备份数据库、图片和附件；加密邮箱密码与 API 密钥的主密钥 `master.key` **不进备份**，单独保管。支持密码、Passkey 和 OIDC / OAuth2 登录。
- **原生 MCP（Streamable HTTP）接入 AI 助手**：支持让外部 AI 助手在 `POST /mcp` 上查客户、看回信、改写文案和新建草稿。真正触达外部客户的「发送活动」和「回复客户」强制走**两步确认**——第一次调用只返回预览和一次性 `confirm_token`（10 分钟有效），人工核对后再带上确认码二次调用才会发出，防止 AI 幻觉把公司域名发废：

```json
// 第 1 步（tools/call -> send_campaign）：只返回预览与 confirm_token，不会发信
{"id": 12}

// 第 2 步：人工确认后带上一次性确认码，才真正发出
{"id": 12, "confirm_token": "第一步返回的确认码"}
```

完整工具列表、鉴权请求头与接入示例见 [集成：MCP](docs/integrations.md#mcp-接口)。

## 快速开始

直接使用预构建镜像 `ghcr.io/shiikos/clanreach:latest`（支持 `linux/amd64`、`linux/arm64`），无需克隆源码，默认零配置即可启动。

### Docker Compose（推荐）

需要 Docker Compose v2（`docker compose` 命令），旧版 `docker-compose` v1 不支持。

新建目录，保存以下 `docker-compose.yml`：

```yaml
services:
  clanreach:
    image: ghcr.io/shiikos/clanreach:latest
    container_name: clanreach
    restart: unless-stopped
    ports:
      - 127.0.0.1:8080:8080
    environment:
      DATABASE_PATH: /app/data/data.db
    volumes:
      - ./data:/app/data
      - ./uploads:/app/uploads
```

启动：

```bash
docker compose up -d
```

打开 `http://localhost:8080` 注册。**第一个注册的人就是管理员**，注册完成入口即关闭——请先完成注册，再开放外网访问。

登录后在「我的邮箱」填收发信、在「设置」填 AI 密钥就能试跑。

- **升级镜像**：`docker compose pull && docker compose up -d`
- **公网部署与环境变量**：见 [部署指南](docs/deployment.md)（`deploy/` 自带 Nginx 与 Caddy 示例）。

### 一条命令直接试跑

```bash
docker run -d --name clanreach --restart unless-stopped \
  -p 127.0.0.1:8080:8080 \
  -e DATABASE_PATH=/app/data/data.db \
  -v ./data:/app/data \
  -v ./uploads:/app/uploads \
  ghcr.io/shiikos/clanreach:latest
```

## 文档导航

| 想做什么 | 看这里 |
|---|---|
| 放到公网、配 Nginx/Caddy、查全部环境变量与试用模式 | [部署](docs/deployment.md) |
| 设每日发信上限、预热节奏、A/B 检验规则、附件限制、行业与时区 | [发信与 A/B 测试](docs/outreach-and-ab.md) |
| 邀请同事、分配邮箱、忘记密码重置命令、OIDC/OAuth2 与 Passkey | [团队与登录](docs/team-and-auth.md) |
| **备份与恢复**、保管主密钥 `master.key`、版本升级 | [备份与恢复](docs/backup-and-restore.md) |
| 接 AI 助手（MCP 工具列表与两步确认细则） | [集成：MCP](docs/integrations.md#mcp-接口) |
| **HiDeck 网页电话**（可选，在客户页一键拨号） | [集成：HiDeck](docs/integrations.md#网页电话hideck) |
| 反向代理与容器编排示例 | [`deploy/nginx.conf`](deploy/nginx.conf)、[`deploy/Caddyfile`](deploy/Caddyfile)、[`deploy/docker-compose.caddy.yml`](deploy/docker-compose.caddy.yml) |
| 报告安全漏洞、了解账号与凭据保护 | [SECURITY.md](SECURITY.md) |

## 开发与测试

需要 Go 1.26。克隆仓库后，在根目录执行：

```bash
go run .
go vet ./...
go test ./...
```

`go run .` 在本地启动程序。自动化测试全部在本地隔离运行，不会连接真实的邮箱、AI 或电话接口。

改了代码要自己打包镜像，见 [从源码构建](docs/deployment.md#从源码构建)。

## 使用须知与许可证

- **合规发信**：发送开发信请遵守收件人所在地法规（如美国 CAN-SPAM、欧盟 GDPR），保留退订链接并在对方要求停止时立即停发。
- **外部服务与统计边界**：使用 AI 与搜索功能时，相关内容会发往你配置的服务商；部分邮箱客户端会预加载图片，打开率仅作参考。
- **可选网页电话说明**：如接入外部项目 [HiDeck](docs/integrations.md#网页电话hideck)，请注意其许可证仅允许非商业使用（用于商业外呼需先取得其作者授权），通话录音与转写需遵守当地事先告知法规。
- **开源协议**：本项目采用 [AGPL-3.0](LICENSE) 协议，修改代码并对外提供网络服务时须同样公开改动。第三方组件许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
