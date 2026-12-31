#!/bin/sh
# 检查有没有把数据库、密钥文件或内网地址提交进来。提交前可以自己跑一次。
bad=0
files=$(git ls-files | grep -E '(^|/)(\.env|master\.key|id_[a-z0-9]+)$|\.(db|db-wal|db-shm|pem|p12|pfx)$|\.db\.before-')
if [ -n "$files" ]; then echo "不该提交的文件："; echo "$files"; bad=1; fi
hits=$(git grep -nIE '(^|[^0-9.])(192\.168\.[0-9]+\.[0-9]+|10\.[0-9]+\.[0-9]+\.[0-9]+)' -- . ':!*_test.go' ':!web/static/vendor' ':!scripts/check-private.sh')
if [ -n "$hits" ]; then echo "内网地址（文档示例请用 192.0.2.x）："; echo "$hits"; bad=1; fi
[ $bad = 0 ] && echo "没有发现问题"
exit $bad
