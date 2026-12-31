# 集成

[返回 README](../README.md)

## MCP 接口

让 AI 助手查询和操作系统。接口是 `POST /mcp`，用 Streamable HTTP，返回普通 JSON，不保持会话。

### 接入

1. 管理员在「设置 › AI 助手接入（MCP）」里点「生成令牌并启用」。令牌只显示一次，重新生成后旧的立即失效。
2. 在 AI 助手里添加远程 MCP 服务器，选 Streamable HTTP，地址填 `https://你的域名/mcp`。
3. 加上请求头 `Authorization: Bearer 令牌`。

每人一个令牌。用它做的事都算在令牌主人名下，权限也和他一样。

想确认令牌能用，可以列出全部工具：

```bash
curl -X POST https://crm.example.com/mcp \
  -H "Authorization: Bearer 令牌" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

令牌不对时返回 401。

### 工具

| 工具 | 作用 |
|---|---|
| `list_campaigns` | 列出活动和发送、已读、回复数 |
| `get_campaign` | 看一个活动的内容、统计和收件人状态 |
| `find_customers` | 按邮箱、店名、网站或联系人搜索客户 |
| `list_replies` | 列出客户回信和分类 |
| `get_reply` | 看一封回信的全文和已发过的回复 |
| `get_recent_logs` | 看最近的系统日志 |
| `check_email` | 给一封开发信打分，不调用 AI |
| `rewrite_email_for_replies` | 用系统里配置的 AI 改写开发信，不保存也不发送 |
| `create_campaign_draft` | 新建草稿活动，一次最多 2000 个收件人 |
| `send_campaign` | 发送一个活动，要两步确认 |
| `reply_to_customer` | 回复一封客户回信，要两步确认 |

没有删除操作。

### 两步确认

`send_campaign` 和 `reply_to_customer` 会把信发出去，所以要调用两次：

1. 第一次不带 `confirm_token`，只返回预览和确认码，不发信。
2. 你看过预览并同意后，带上 `confirm_token` 和完全相同的参数再调用一次，才会发出。

第二次调用的参数是这样的，`confirm_token` 换成第一次返回的值：

```json
{
  "jsonrpc": "2.0",
  "id": 2,
  "method": "tools/call",
  "params": {
    "name": "send_campaign",
    "arguments": { "id": 12, "confirm_token": "第一次返回的确认码" }
  }
}
```

确认码 10 分钟内有效，只能用一次。参数和预览时不同、换了用户，或程序重启过，都要重新预览。

服务器只检查确认码，没法知道你有没有真的看过预览。请在 AI 助手里保留工具调用的人工确认。

## 网页电话（HiDeck）

可选功能。接上以后，在客户页能直接打电话，带实时文字稿。

网页电话用的是另一个项目 [HiDeck](https://github.com/yibaiba/hideck)。本项目只通过网络接口连它，不包含它的代码。没配置时，页面上不会出现打电话的按钮。

**先看许可证**：HiDeck 用的是 PolyForm Noncommercial 1.0.0，只允许非商业使用。拿它给生意打电话前，请先向 HiDeck 的作者取得授权。

### 接入步骤

1. **准备硬件**：一台能装 Docker 的 Linux 主机、一个 HiDeck 支持的 4G/5G 模块，和一张能打电话的 SIM 卡。支持哪些模块以 HiDeck 的说明为准。
2. **部署 HiDeck**：照 [HiDeck 的安装说明](https://github.com/yibaiba/hideck#readme)做。默认地址是 `http://主机IP:7575`，默认账号和密码都是 `admin`，装好后马上改掉。
3. **先在 HiDeck 自己的页面上打通一个电话**，确认模块和 SIM 卡没问题。
4. **填到本系统**：打开「设置 › 网页电话（HiDeck）」，填地址、用户名和密码，点「测试连接」，再保存。也可以用下面的环境变量。
5. **用 HTTPS 打开本系统**。浏览器只在 HTTPS 或 `localhost` 下允许网页用麦克风。

### 环境变量

| 变量 | 说明 |
|---|---|
| `HIDECK_URL` | HiDeck 地址，要从本系统所在的机器能访问到 |
| `HIDECK_USER`、`HIDECK_PASSWORD` | HiDeck 的登录账号 |
| `HIDECK_DEVICE` | 用哪个模块打；不填就用第一个能打电话的 |
| `HIDECK_TEST_ALLOWLIST` | 填了以后始终只许拨名单里的号码，多个用逗号隔开。在「设置 › 试用模式」里填过名单的，以页面上的名单为准 |

### 网络

- 本系统装在 Docker 里时，`HIDECK_URL` 不要写 `localhost`，那会指向容器自己，要写 HiDeck 主机的局域网 IP。
- HiDeck 不需要暴露到公网：声音和拨号都由本系统转发，浏览器不会直接连它，也拿不到它的密码。
- 前面有 Nginx 时，要转发 WebSocket，见[部署](deployment.md#nginx)。
