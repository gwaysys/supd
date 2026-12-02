#!/bin/bash
#
# 用 go1.10.8 以 GOPATH + vendor 模式构建 supd。
#
# go1.10 没有 module 支持，必须把仓库放进 $GOPATH/src/github.com/gwaysys/supd。
# 本脚本用 $PRJ_ROOT/var/gopath 下的符号链接满足该要求，第三方代码全部取自
# 仓库内的 vendor/（由 script/sync-vendor.sh 固化），构建过程不访问网络。
#
# 用法:
#   script/build-go110.sh                # 构建 -> bin/supd
#   script/build-go110.sh --static       # 静态链接构建 -> bin/supd
#   script/build-go110.sh [go build 参数...]
#
# 环境变量:
#   GO110     go1.10.8 的 GOROOT，默认 /usr/local/go1.10.8
#   GOCACHE   构建缓存目录，默认 $PRJ_ROOT/var/gocache
set -e

PRJ_ROOT=$(cd "$(dirname "$0")/.." && pwd)
GO110=${GO110:-/usr/local/go1.10.8}

if [ ! -x "$GO110/bin/go" ]; then
    echo "go1.10 toolchain not found at: $GO110 (set GO110 to its GOROOT)" >&2
    exit 1
fi

GOPATH_DIR=$PRJ_ROOT/var/gopath
SRC_LINK=$GOPATH_DIR/src/github.com/gwaysys/supd
mkdir -p "$(dirname "$SRC_LINK")"
ln -sfn "$PRJ_ROOT" "$SRC_LINK"

export GOROOT=$GO110
export PATH=$GOROOT/bin:$PATH
export GOPATH=$GOPATH_DIR
export GOBIN=$GOPATH_DIR/bin
export GOCACHE=${GOCACHE:-$PRJ_ROOT/var/gocache}
# go1.10 不认识 module，显式关闭；仅用于说明意图，旧工具链本身会忽略该变量。
export GO111MODULE=off

ldflags=
case "$1" in
    --static)
        shift
        ldflags="-linkmode external -extldflags -static"
        ;;
esac

cd "$SRC_LINK"
go version
if [ -n "$ldflags" ]; then
    go build -o "$PRJ_ROOT/bin/supd" -ldflags "$ldflags" "$@" .
else
    go build -o "$PRJ_ROOT/bin/supd" "$@" .
fi
echo "built: $PRJ_ROOT/bin/supd"
"$PRJ_ROOT/bin/supd" version
