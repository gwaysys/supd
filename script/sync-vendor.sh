#!/bin/bash
#
# 按 go.mod 中固定的版本重新生成 vendor/（第三方代码固化）。
#
# go.mod 中的 replace 把三个依赖锁在 go1.10 可编译的版本上：
#   golang.org/x/sys        -> v0.0.0-20190425145619-16072639606e
#   gopkg.in/ini.v1         -> v1.46.0
#   github.com/gwaylib/errors -> v0.0.0-20190718041537-e442aeb61900
# 升级依赖前务必确认其不使用 go1.10 之后引入的语法/标准库 API，
# 否则 build-go110.sh 会失败。
#
# 用法: script/sync-vendor.sh
set -e

PRJ_ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$PRJ_ROOT"

export GO111MODULE=on
export GOSUMDB=off
export GOPROXY=${GOPROXY:-https://goproxy.cn,direct}

go mod tidy
go mod vendor

echo "--- vendor/modules.txt ---"
grep -E '^# ' vendor/modules.txt
