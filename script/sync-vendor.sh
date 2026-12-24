#!/bin/bash
#
# 按 go.mod 中固定的版本重新生成 vendor/（第三方代码固化）。
#
# go.mod 直接锁定与 go1.10 兼容的版本（不使用 replace，否则 `go install pkg@version`
# 会拒绝该模块）：
#   github.com/sirupsen/logrus   v1.4.2
#   golang.org/x/sys             v0.0.0-20190425145619-16072639606e
#   gopkg.in/ini.v1              v1.46.0
# 升级依赖前务必确认其不使用 go1.10 之后引入的语法/标准库 API，否则 make build 会失败。
#
# 注意：不要用新版 go 的 `go mod tidy`，它会抬高 go 指令与依赖版本。
#
# 用法: script/sync-vendor.sh
set -e

PRJ_ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$PRJ_ROOT"

unset GOROOT GOPATH GOFLAGS GOBIN

export GO111MODULE=on
export GOSUMDB=off
export GOPROXY=${GOPROXY:-https://goproxy.cn,direct}

go mod vendor

echo "--- vendor/modules.txt ---"
grep -E '^# ' vendor/modules.txt
