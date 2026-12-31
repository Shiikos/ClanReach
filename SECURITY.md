# 安全

## 报告漏洞

请不要在公开的 Issue 里写漏洞细节。用本仓库 **Security › Report a vulnerability** 私下报告，写清楚版本、怎么重现和影响。

只修最新版本。

## 系统怎么保护账号

- 默认都要登录。公开的地址逐个列在 `internal/handlers/routes.go`，漏写的接口会让程序启动失败。
- 密码用 Argon2id 保存。登录失败一律提示「账号或密码错误」，连续失败要等越来越久。
- 会话存在服务端，停用用户、强制下线、改密码后立即失效。Cookie 是 HttpOnly 和 SameSite=Lax，HTTPS 下加 Secure。
- 第三方登录用授权码加 PKCE（S256），检查 state 和 nonce。只按「身份源 + 对方的用户编号」认人，邮箱相同不会自动合并。
- Passkey 要求验证本人（指纹、面容或 PIN），挑战只能用一次。发现签名计数倒退会停用这个 Passkey。
- 邮箱密码、API 密钥和 Client Secret 加密后存进数据库，主密钥单独存在 `data/master.key`。
- 登录、改密码、绑定、解绑和管理用户都有安全记录，里面不写密码和令牌。

## 部署时要注意

- 对外一定要用 HTTPS。
- 先注册管理员，再开放外网；或者设 `BOOTSTRAP_TOKEN`。
- 反向代理后面要填「反向代理的 IP」，否则登录限速会把所有人算成一个。
- 备份里有客户资料，请和主密钥分开保管。
