# supd 构建入口（取代旧的 env.sh / sup build 与 script/build-go110.sh）
#
# 目标:
#   make build          用 go1.10.8 以 GOPATH+vendor 构建 bin/supd
#   make build-static   静态链接构建 bin/supd
#   make install        构建并安装 supd 到 $GOBIN（默认 $HOME/go/bin）
#   make toolchain      确保 go1.10.8 可用（缺失时自动下载安装到 var/toolchain）
#   make test           运行全部测试（go1.10.8）
#   make clean          清理构建产物与本地缓存
#   make help           显示本说明
#
# 说明:
#   - 第三方代码全部取自仓库内 vendor/，构建过程不访问网络（toolchain 下载除外）。
#   - go1.10 必须把仓库放进 $GOPATH/src/github.com/gwaysys/supd，本文件用
#     var/gopath 下的符号链接满足该要求。
#   - 每条 recipe 都会屏蔽宿主残留的 GOROOT/GO111MODULE/GOFLAGS/GOBIN/GOPATH，
#     避免旧环境变量干扰旧工具链或模块模式。
#   - 自定义 go1.10.8 位置: make GO110=/path/to/go1.10.8 build

PRJ_ROOT := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
MOD_PATH := github.com/gwaysys/supd
MOD_DOMAIN := github.com/gwaysys

BIN_DIR := $(PRJ_ROOT)/bin
BIN := $(BIN_DIR)/supd

GO110_VERSION := 1.10.8
TOOLCHAIN_DIR := $(PRJ_ROOT)/var/toolchain
GO110_TARBALL := go1.10.8.linux-amd64.tar.gz
GO110_URLS := https://go.dev/dl/$(GO110_TARBALL) https://golang.google.cn/dl/$(GO110_TARBALL)
GO110_SHA256 := d8626fb6f9a3ab397d88c483b576be41fa81eefcec2fd18562c87626dbb3c39e

# 探测顺序: 显式 GO110 -> var/toolchain -> /usr/local
GO110_ROOT := $(shell for d in "$(GO110)" "$(TOOLCHAIN_DIR)/go$(GO110_VERSION)" "/usr/local/go$(GO110_VERSION)"; do \
	if [ -n "$$d" ] && [ -x "$$d/bin/go" ]; then echo "$$d"; exit 0; fi; \
done)
ifeq ($(strip $(GO110_ROOT)),)
GO110_ROOT := $(TOOLCHAIN_DIR)/go$(GO110_VERSION)
endif
GO110_BIN := $(GO110_ROOT)/bin/go

GOPATH_DIR := $(PRJ_ROOT)/var/gopath
SRC_LINK := $(GOPATH_DIR)/src/$(MOD_PATH)
GOCACHE_DIR := $(PRJ_ROOT)/var/gocache

GOENV_CLEAN := env -u GOROOT -u GO111MODULE -u GOFLAGS -u GOBIN -u GOPATH
GO110_ENV := $(GOENV_CLEAN) GOROOT="$(GO110_ROOT)" GOPATH="$(GOPATH_DIR)" GOCACHE="$(GOCACHE_DIR)"
# 允许 make GOOS=linux GOARCH=amd64 build 这样交叉编译
CROSS_ENV := $(if $(GOOS),GOOS="$(GOOS)") $(if $(GOARCH),GOARCH="$(GOARCH)")

# make install 的目标目录，遵循 go install 约定
INSTALL_BIN ?= $(shell echo "$${GOBIN:-$$HOME/go/bin}")

.PHONY: all help toolchain gopath-link build build-static install test clean

all: build

help:
	@sed -n '2,16p' "$(PRJ_ROOT)/Makefile" | sed 's/^# \{0,1\}//'

toolchain:
	@if [ -x "$(GO110_BIN)" ]; then \
		echo "go$(GO110_VERSION) ready: $(GO110_ROOT)"; \
	else \
		set -e; \
		mkdir -p "$(TOOLCHAIN_DIR)/dl"; \
		tgz="$(TOOLCHAIN_DIR)/dl/$(GO110_TARBALL)"; \
		if [ ! -f "$$tgz" ]; then \
			for u in $(GO110_URLS); do \
				echo "downloading $$u"; \
				if curl -fL --retry 2 -o "$$tgz.part" "$$u"; then mv "$$tgz.part" "$$tgz"; break; fi; \
			done; \
		fi; \
		echo "$(GO110_SHA256)  $$tgz" | sha256sum -c -; \
		rm -rf "$(TOOLCHAIN_DIR)/.extract"; mkdir -p "$(TOOLCHAIN_DIR)/.extract"; \
		tar -C "$(TOOLCHAIN_DIR)/.extract" -xzf "$$tgz"; \
		rm -rf "$(GO110_ROOT)"; mv "$(TOOLCHAIN_DIR)/.extract/go" "$(GO110_ROOT)"; \
		rm -rf "$(TOOLCHAIN_DIR)/.extract"; \
		echo "go$(GO110_VERSION) installed: $(GO110_ROOT)"; \
	fi

gopath-link:
	@mkdir -p "$(GOPATH_DIR)/src/$(MOD_DOMAIN)"
	@ln -sfn "$(PRJ_ROOT)" "$(SRC_LINK)"

build: gopath-link toolchain
	@mkdir -p "$(BIN_DIR)"
	$(GO110_ENV) $(CROSS_ENV) "$(GO110_BIN)" build -o "$(BIN)" $(MOD_PATH)
	@echo "built: $(BIN)"

build-static: gopath-link toolchain
	@mkdir -p "$(BIN_DIR)"
	$(GO110_ENV) $(CROSS_ENV) "$(GO110_BIN)" build -o "$(BIN)" -ldflags "-linkmode external -extldflags -static" $(MOD_PATH)
	@echo "built: $(BIN)"

install: build
	@mkdir -p "$(INSTALL_BIN)"
	@cp -f "$(BIN)" "$(INSTALL_BIN)/supd"
	@echo "installed: $(INSTALL_BIN)/supd"

test: gopath-link toolchain
	cd "$(SRC_LINK)" && $(GO110_ENV) "$(GO110_BIN)" test ./...

clean:
	rm -f "$(BIN)"
	rm -rf "$(GOPATH_DIR)" "$(GOCACHE_DIR)"
