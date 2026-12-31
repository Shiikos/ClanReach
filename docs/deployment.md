# 部署

[返回 README](../README.md)

## 安装

默认直接用预构建镜像 `ghcr.io/shiikos/clanreach:latest`，支持 `linux/amd64` 与 `linux/arm64`，不用克隆源码，不建 `.env` 也能启动。

需要 Docker Compose v2（`docker compose` 命令），旧版 `docker-compose` v1 不支持。

新建一个目录，把 [README 快速开始](../README.md#快速开始)里的 `docker-compose.yml` 或仓库自带的 [`docker-compose.yml`](../docker-compose.yml) 存进去，然后运行：

```bash
docker compose up -d
```

默认只监听本机的 `127.0.0.1:8080`，外网访问要经过反向代理。数据存在同目录的 `data/` 和 `uploads/`。

### 调整环境变量

需要改 `BOOTSTRAP_TOKEN`、`TRUSTED_PROXIES`、`TEST_REDIRECT_ALL_MAIL_TO` 等变量时，在 `docker-compose.yml` 同目录新建 `.env`，只写要改的项，再运行 `docker compose up -d` 生效。全部变量见[环境变量](#环境变量)。

仓库自带的 `docker-compose.yml` 已经会读取 `.env`。用 README 里精简版的，先在 `clanreach` 服务下加上这几行，否则 `.env` 不会传进容器：

```yaml
    env_file:
      - path: .env
        required: false
```

这种写法需要 Docker Compose 2.24 或更新的版本。

### 注册管理员

打开 `http://localhost:8080`，第一个注册的人就是管理员，注册完入口就关闭。

先注册，再开放外网，否则别人可能抢先成为管理员。必须先开放的话，在 `.env` 里设 `BOOTSTRAP_TOKEN`，注册时要填对它才行。

## 放到公网

真实发信前要有一个 HTTPS 域名，收件人才能打开追踪图片和退订链接。

1. 用反向代理把域名转到 `127.0.0.1:8080`，做法见下面两节。
2. 把「设置 › 公网地址和发送速度」里的公网地址改成 `https://你的域名`。
3. 在「设置 › 登录和安全」里填反向代理的 IP 或网段，例如 `172.16.0.0/12`。不设的话，所有访客看起来都来自代理的 IP，登录限速会互相影响。
4. 如果反向代理前面还有别的登录验证，要放行 `/track/`、`/c/` 和 `/u/`。收件人没有账号，拦住的话打开、点击和退订都会失效。
5. 在「设置 › 退订和寄件地址」里填寄件地址。一次发给一个以上的人时，信末一定会带退订链接和这个地址，没填就不能群发。

AI 助手要从外网连 MCP 接口时，`/mcp` 也要放行。它用自己的令牌验证，见[集成](integrations.md#mcp-接口)。

### Nginx

例子在 [`deploy/nginx.conf`](../deploy/nginx.conf)。把 `your-domain.com` 换成你的域名，配好证书后取消 HTTPS 那一段的注释。

这个例子只有基本的转发，有两处要按需要补上：

- Nginx 默认只收 1 MB 以内的请求。要上传更大的附件，请调大 `client_max_body_size`。
- 网页电话的声音走 WebSocket。要用网页电话，请按 Nginx 的文档加上 WebSocket 转发。

### Caddy

没有现成的反向代理时，可以用附带的 Caddy，它会自动申请证书。

没有克隆仓库的，先把仓库自带的 `docker-compose.yml`、`deploy/Caddyfile` 和 `deploy/docker-compose.caddy.yml` 按原来的目录结构下载下来。

1. 让域名指向这台服务器，放行 80 和 443 端口。
2. 把 [`deploy/Caddyfile`](../deploy/Caddyfile) 里的 `crm.example.com` 换成你的域名。
3. 运行：

   ```bash
   docker compose -f docker-compose.yml -f deploy/docker-compose.caddy.yml up -d
   ```

[`deploy/docker-compose.caddy.yml`](../deploy/docker-compose.caddy.yml) 里已经设好 `TRUSTED_PROXIES`，上面第 3 步可以跳过。

## 先试用，不打扰客户

打开「设置 › 试用模式」，填自己的邮箱。之后所有信只会发到这个邮箱，电话只能拨你列出的号码。号码空着，就一个都不能拨。

试用模式不要求公网地址和寄件地址，本机就能走一遍群发流程。

也可以在 `.env` 里打开，这样在页面上关不掉：

```dotenv
TEST_REDIRECT_ALL_MAIL_TO=me@example.com
```

## 环境变量

都可以不填，默认值就能启动。样例见 [`.env.example`](../.env.example)。

`BASE_URL`、`TIMEZONE`、`TRUSTED_PROXIES`、`DEEPSEEK_*`、`AUTO_GRADE_DAILY`、`SEND_INTERVAL_MS` 和 HiDeck 的连接信息也能在「设置」里填。在页面上填过的，以页面为准。

### 地址和安全

| 变量 | 默认值 | 说明 |
|---|---|---|
| `BASE_URL` | `http://localhost:8080` | 收件人能打开的公网地址，追踪和退订链接都用它。真实发信必须是 HTTPS |
| `BIND_HOST` | `0.0.0.0` | 监听地址。`docker-compose.yml` 里已设好 |
| `PORT` | `8080` | 监听端口。`docker-compose.yml` 里已设好 |
| `BOOTSTRAP_TOKEN` | 空 | 设了以后，注册第一个管理员要填对它 |
| `TRUSTED_PROXIES` | 空 | 反向代理的 IP 或网段，多个用逗号隔开 |
| `WEBAUTHN_RP_ID` | 空 | Passkey 绑定的域名，不填就用公网地址的域名。设了以后页面上改不了 |
| `WEBAUTHN_ORIGINS` | 空 | Passkey 允许的网址，多个用逗号隔开 |

### 数据和密钥

| 变量 | 默认值 | 说明 |
|---|---|---|
| `DATABASE_PATH` | `data.db` | 数据库文件。`docker-compose.yml` 里设为 `/app/data/data.db` |
| `MASTER_KEY` | 空 | 主密钥，32 字节随机值的 base64。不填就读主密钥文件 |
| `MASTER_KEY_FILE` | 数据库旁边的 `master.key` | 主密钥文件，没有时自动生成 |
| `BACKUP_DIR` | 数据库旁边的 `backups` | 自动备份放在哪里 |
| `ATTACHMENTS_DIR` | 数据库旁边的 `attachments` | 附件放在哪里，不能放在 `uploads/` 或 `web/` 里 |
| `ATTACHMENT_MAX_MB` | `10` | 单个附件最多多少 MB |
| `ATTACHMENT_TOTAL_MAX_MB` | `20` | 一封信的附件合计最多多少 MB。很多邮箱最多只收 25 MB 的信 |

用 Docker 时，这些路径都是容器里的路径。指到 `data/` 以外的文件夹，要先把它挂载进容器。

### 发信、AI 和时区

| 变量 | 默认值 | 说明 |
|---|---|---|
| `TIMEZONE` | `Asia/Shanghai` | 页面和排期用的时区，IANA 名字 |
| `SEND_INTERVAL_MS` | `2000` | 每封信间隔多少毫秒 |
| `SMTP_HOST`、`SMTP_PORT`、`SMTP_USER`、`SMTP_PASS`、`SMTP_FROM` | 端口 `587`，其余为空 | 只在第一次启动时交给第一个管理员，之后以「我的邮箱」为准 |
| `DEEPSEEK_API_KEY` | 空 | DeepSeek 的密钥 |
| `DEEPSEEK_MODEL` | `deepseek-chat` | 分析用的模型 |
| `AUTO_GRADE_DAILY` | `0` | 每天自动给没评级的客户评级的上限，会花 AI 费用。`0` 表示不自动评 |
| `TEST_REDIRECT_ALL_MAIL_TO` | 空 | 打开试用模式，所有外发邮件只投递到这个地址 |

`HIDECK_*` 见[网页电话](integrations.md#网页电话hideck)。

## 从源码构建

只有自己改代码时才需要，平时部署用上面的预构建镜像即可。

### 自己打包镜像

克隆仓库，在根目录新建 `docker-compose.override.yml`：

```yaml
services:
  clanreach:
    build: .
    image: clanreach:local
```

然后运行 `docker compose up -d --build`。以后每次改完代码，再运行一次这条命令。

### 不用 Docker

装好 Go 1.26，在仓库根目录运行 `go run .`。要改环境变量，同样在根目录建 `.env`。

- 程序运行时要读 `web/` 里的模板和静态文件。自己编译后换地方运行，要把 `web/` 一起带上，并在它的上级目录启动。
- 数据库默认是当前目录的 `data.db`，主密钥、附件和备份都放在它旁边。
- 默认监听所有网卡。只想让本机访问，在 `.env` 里加 `BIND_HOST=127.0.0.1`。
