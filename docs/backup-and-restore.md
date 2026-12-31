# 备份与恢复

[返回 README](../README.md)

## 自动备份

程序每天凌晨 3:30（系统时区）自动备份一次，不用停。那时电脑没开，下次启动后会补做。

在「设置 › 自动备份」里能改时间和保留份数、马上备份一次、下载备份。没成功时，首页会提示能改设置的人。

- 每份备份是一个 `clanreach-backup-日期-时间.zip`，里面有数据库、`uploads/` 和 `attachments/`（有附件时）。做好后会打开检查一遍，通过了才算成功。
- 用 `ATTACHMENTS_DIR` 把附件放到别处的，备份里照样有，都在 `attachments/` 里。
- 默认放在数据库旁边的 `backups/`，Docker 里就是 `data/backups/`，保留最近 7 份。只会清理程序自己做的备份。
- 备份和数据库放在同一块硬盘，坏了会一起丢。请定期下载一份，或用环境变量 `BACKUP_DIR` 指到别的硬盘。用 Docker 时，这个文件夹要先挂载进容器。不能放在 `uploads/` 或 `web/` 里。
- 备份里有客户资料。Linux 和 macOS 上只有运行程序的用户能读；Windows 上沿用所在文件夹的权限，请自己确认别人打不开。

## 保管主密钥

**主密钥不在备份里，要单独保管。** 请复制一份，不要和备份放在一起。

邮箱密码和 API 密钥在数据库里是加密的。主密钥在 `data/master.key`，也可以用环境变量 `MASTER_KEY` 指定。丢了它，存过的密码就解不开，只能重新填。

## 从备份恢复

下面按默认的 Docker 安装写。不用 Docker 时，把 `data/` 换成数据库所在的文件夹。

1. 停掉程序：`docker compose down`。
2. 把现在的 `data/data.db`、`data/data.db-wal`、`data/data.db-shm`、`uploads/` 和 `data/attachments/` 移到别的地方，先不要删。没有的就跳过。`data.db-wal` 和 `data.db-shm` 一定要移走，留着会弄坏恢复的数据库。
3. 解压备份，把 `data.db` 放到 `data/`，`uploads/` 放回原处，`attachments/` 放到 `data/` 里；设了 `ATTACHMENTS_DIR` 的，放到它指的文件夹里。只恢复数据库的话，带附件的信会发不出去。
4. 确认 `data/master.key` 是备份那时用的那一个。换了新机器，就把单独保管的那份放回来；用环境变量的，确认 `MASTER_KEY` 没变。
5. 启动：`docker compose up -d`。打开「我的邮箱」和「设置」，看看数据和密钥都在。找不到主密钥时，程序会停下来并说明原因，不会乱改数据。

恢复后，备份之后发出的信在系统里没有记录。**先别急着重发或启动排期**，对照邮箱的「已发送」看一遍，免得给同一个人发两次。

## 升级

升级前先在「设置 › 自动备份」里备份一次。然后运行 `docker compose pull && docker compose up -d`，拉取新镜像并重启。从源码构建的，更新代码后运行 `docker compose up -d --build`。

如果要改表结构，程序会先在 `data/` 里存一份 `data.db.before-upgrade-日期-时间`。从没有加密的旧版本升级时，这份副本里的密码是明文，确认没问题后请删掉。
