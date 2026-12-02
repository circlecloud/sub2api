.PHONY: build build-backend build-frontend build-frontend-sync sync-local-container docker-build-c5mc docker-push-c5mc docker-prune-local test test-backend test-slow test-frontend test-frontend-critical

FRONTEND_CRITICAL_VITEST := \
	src/i18n/__tests__/localeKeyCompleteness.spec.ts \
	src/api/__tests__/client.spec.ts \
	src/api/__tests__/tokenRefresh.spec.ts \
	src/api/__tests__/keys.bulkUpdate.spec.ts \
	src/composables/__tests__/useModelWhitelist.spec.ts \
	src/components/account/__tests__/OpenAIReferralCell.spec.ts \
	src/components/account/__tests__/OpenAIReferralCell.transport.spec.ts \
	src/components/account/__tests__/OpenAIQuotaResetCell.spark_shadow.spec.ts \
	src/constants/__tests__/platforms.spec.ts \
	src/components/account/__tests__/credentialsBuilder.platformCatalog.spec.ts \
	src/components/account/__tests__/CNProviderQuotaCell.spec.ts \
	src/components/account/__tests__/CreateAccountModal.spec.ts \
	src/components/account/__tests__/EditAccountModal.spec.ts \
	src/components/account/__tests__/credentialsBuilder.spec.ts \
	src/components/account/__tests__/OpenCodeGoProtocolRulesEditor.spec.ts \
	src/components/keys/__tests__/BulkEditKeysModal.spec.ts \
	src/components/admin/user/__tests__/UserPlatformQuotaModal.spec.ts \
	src/views/user/__tests__/KeysView.spec.ts \
	src/api/__tests__/channelMonitorV2.spec.ts \
	src/views/auth/__tests__/LinuxDoCallbackView.spec.ts \
	src/views/auth/__tests__/WechatCallbackView.spec.ts \
	src/views/user/__tests__/PaymentView.spec.ts \
	src/views/user/__tests__/PaymentResultView.spec.ts \
	src/views/user/__tests__/ChannelStatusView.mode.spec.ts \
	src/components/user/profile/__tests__/ProfileInfoCard.spec.ts \
	src/components/user/profile/__tests__/ProfileIdentityBindingsSection.spec.ts \
	src/views/admin/__tests__/SettingsView.spec.ts \
	src/features/channel-monitor-v2/__tests__/designSystem.structure.spec.ts \
	src/features/channel-monitor-v2/__tests__/monitorFormat.spec.ts \
	src/features/channel-monitor-v2/__tests__/monitorZoom.spec.ts \
	src/components/admin/channel/__tests__/PricingEntryCard.modelDefaultPrice.spec.ts

LOCAL_CONTAINER ?= sub2api-local
LOCAL_TMPDIR ?= /data/tmp
LOCAL_BINARY ?= $(LOCAL_TMPDIR)/sub2api-local-hot
LOCAL_HEALTH_URL ?= http://127.0.0.1:18081/health
LOCAL_GOCACHE ?= $(LOCAL_TMPDIR)/sub2api-gocache/sync-local-container
LOCAL_FRONTEND_STAMP ?= $(LOCAL_TMPDIR)/sub2api-frontend-sync.stamp
FORCE_FRONTEND ?= 0
DOCKER_REPO ?= docker.c5mc.cn/weishaw/sub2api
DOCKER_VERSION ?= $(shell backend/scripts/resolve-version.sh)
DOCKER_COMMIT ?= $(shell git rev-parse --short=8 HEAD)
DOCKER_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
DOCKER_TIME ?= $(shell date +%y%m%d%H%M%S)
DOCKER_VERSION_TAG ?= $(DOCKER_VERSION)-local
DOCKER_COMMIT_TAG ?= $(DOCKER_VERSION)-$(DOCKER_COMMIT)-local
DOCKER_TIME_TAG ?= $(DOCKER_VERSION)-$(DOCKER_TIME)-local
DOCKER_VERSION := $(DOCKER_VERSION)
DOCKER_COMMIT := $(DOCKER_COMMIT)
DOCKER_DATE := $(DOCKER_DATE)
DOCKER_TIME := $(DOCKER_TIME)
DOCKER_VERSION_TAG := $(DOCKER_VERSION_TAG)
DOCKER_COMMIT_TAG := $(DOCKER_COMMIT_TAG)
DOCKER_TIME_TAG := $(DOCKER_TIME_TAG)
DOCKER_HUB_MIRROR ?= m.daocloud.io/docker.io
NODE_IMAGE ?= $(DOCKER_HUB_MIRROR)/library/node:24-alpine
PNPM_VERSION ?= 9.15.9
PNPM ?= corepack pnpm@$(PNPM_VERSION)
GOLANG_VERSION ?= $(shell awk '/^go[[:space:]]+/ { print $$2; exit }' backend/go.mod)
GOLANG_IMAGE ?= $(DOCKER_HUB_MIRROR)/library/golang:$(GOLANG_VERSION)-alpine
ALPINE_IMAGE ?= $(DOCKER_HUB_MIRROR)/library/alpine:3.21
POSTGRES_IMAGE ?= $(DOCKER_HUB_MIRROR)/library/postgres:18-alpine
GOPROXY ?= https://goproxy.cn,direct
GOSUMDB ?= sum.golang.google.cn
DOCKER_BUILDX_MAX_USED_SPACE ?= 15gb
DOCKER_SKIP_LOCAL_TAG_PRUNE ?= 0
DOCKER_SKIP_BUILDX_PRUNE ?= 0
# 默认使用 BuildKit 内置解析器，仅在需要时指定外部解析器。
BUILDKIT_SYNTAX ?=

# 一键编译前后端：先构建前端产物，再构建后端 embed 二进制
build: build-frontend build-backend

# 编译后端（复用 backend/Makefile）
build-backend:
	@$(MAKE) -C backend build-embed

# 编译前端（完整校验 + 打包）
build-frontend:
	@$(PNPM) --dir frontend run build

# 本地容器同步使用的快速前端打包（跳过 vue-tsc）
build-frontend-sync:
	@$(PNPM) --dir frontend run build:sync

# 本地构建并同步到运行中的本地容器，不额外保留容器备份
sync-local-container:
	@set -eu; \
	mkdir -p "$(LOCAL_TMPDIR)" "$(LOCAL_GOCACHE)"; \
	mkdir -p "$$(dirname "$(LOCAL_BINARY)")" "$$(dirname "$(LOCAL_FRONTEND_STAMP)")"; \
	export TMPDIR="$(LOCAL_TMPDIR)" GOTMPDIR="$(LOCAL_TMPDIR)"; \
	cleanup() { \
		rm -f "$(LOCAL_BINARY)"; \
	}; \
	trap cleanup EXIT INT TERM; \
	FRONTEND_HASH="$$( { find frontend/src frontend/public -type f -print 2>/dev/null; printf '%s\n' frontend/index.html frontend/package.json frontend/pnpm-lock.yaml frontend/vite.config.ts frontend/tsconfig.json frontend/tsconfig.node.json | while read -r file; do [ -f "$$file" ] && printf '%s\n' "$$file"; done; } | sort | xargs sha256sum | sha256sum | awk '{print $$1}')"; \
	PREV_FRONTEND_HASH="$$(cat "$(LOCAL_FRONTEND_STAMP)" 2>/dev/null || true)"; \
	FRONTEND_STATUS="cached"; \
	if [ "$(FORCE_FRONTEND)" = "1" ] || [ ! -f backend/internal/web/dist/index.html ] || [ "$$FRONTEND_HASH" != "$$PREV_FRONTEND_HASH" ]; then \
		$(PNPM) --dir frontend run build:sync; \
		printf '%s\n' "$$FRONTEND_HASH" > "$(LOCAL_FRONTEND_STAMP)"; \
		FRONTEND_STATUS="rebuilt"; \
	fi; \
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOCACHE="$(LOCAL_GOCACHE)" go -C backend build -tags embed -trimpath -ldflags "-s -w -X main.Commit=$$(git rev-parse --short HEAD) -X main.Date=$$(date -u +%Y-%m-%dT%H:%M:%SZ) -X main.BuildType=local" -o "$(LOCAL_BINARY)" ./cmd/server; \
	if [ "$$(docker inspect -f '{{.State.Running}}' "$(LOCAL_CONTAINER)")" = "true" ]; then \
		docker stop "$(LOCAL_CONTAINER)" >/dev/null; \
	fi; \
	docker cp "$(LOCAL_BINARY)" "$(LOCAL_CONTAINER):/app/sub2api"; \
	docker cp backend/resources/. "$(LOCAL_CONTAINER):/app/resources/"; \
	docker start "$(LOCAL_CONTAINER)" >/dev/null; \
	STATUS=""; \
	for i in $$(seq 1 60); do \
		STATUS="$$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(LOCAL_CONTAINER)")"; \
		if [ "$$STATUS" = "healthy" ]; then \
			break; \
		fi; \
		if [ "$$STATUS" = "exited" ] || [ "$$STATUS" = "dead" ]; then \
			docker logs --tail 100 "$(LOCAL_CONTAINER)"; \
			exit 1; \
		fi; \
		sleep 2; \
	done; \
	test "$$STATUS" = "healthy"; \
	HTTP_CODE="$$(curl -s -o /dev/null -w '%{http_code}' "$(LOCAL_HEALTH_URL)")"; \
	test "$$HTTP_CODE" = "200"; \
	printf 'container=%s\nfrontend=%s\nstatus=%s\nurl=%s\nhttp_code=%s\n' "$(LOCAL_CONTAINER)" "$$FRONTEND_STATUS" "$$STATUS" "$(LOCAL_HEALTH_URL)" "$$HTTP_CODE"

# 构建 docker.c5mc.cn 镜像，并在构建后清理旧的本地标签与过量 BuildKit 缓存
docker-build-c5mc:
	@docker build \
		-t "$(DOCKER_REPO):$(DOCKER_VERSION_TAG)" \
		-t "$(DOCKER_REPO):$(DOCKER_COMMIT_TAG)" \
		-t "$(DOCKER_REPO):$(DOCKER_TIME_TAG)" \
		-t "$(DOCKER_REPO):latest" \
		$(if $(strip $(BUILDKIT_SYNTAX)),--build-arg BUILDKIT_SYNTAX="$(BUILDKIT_SYNTAX)") \
		--build-arg NODE_IMAGE="$(NODE_IMAGE)" \
		--build-arg GOLANG_IMAGE="$(GOLANG_IMAGE)" \
		--build-arg ALPINE_IMAGE="$(ALPINE_IMAGE)" \
		--build-arg POSTGRES_IMAGE="$(POSTGRES_IMAGE)" \
		--build-arg GOPROXY="$(GOPROXY)" \
		--build-arg GOSUMDB="$(GOSUMDB)" \
		--build-arg VERSION="$(DOCKER_VERSION)" \
		--build-arg COMMIT="$(DOCKER_COMMIT)" \
		--build-arg DATE="$(DOCKER_DATE)" \
		-f Dockerfile \
		.

# 推送 docker.c5mc.cn 镜像，按版本标签、提交标签、时间标签、latest 顺序推送
docker-push-c5mc: docker-build-c5mc
	@set -eu; \
	for tag in "$(DOCKER_VERSION_TAG)" "$(DOCKER_COMMIT_TAG)" "$(DOCKER_TIME_TAG)" latest; do \
		docker push "$(DOCKER_REPO):$$tag"; \
	done

# 清理当前仓库的悬空镜像，并给 BuildKit 缓存设置软上限
docker-prune-local:
	@docker image prune -f --filter "label=org.opencontainers.image.source=https://github.com/Wei-Shaw/sub2api" >/dev/null || true
	@docker buildx prune -f --max-used-space "$(DOCKER_BUILDX_MAX_USED_SPACE)" >/dev/null || true
	@docker system df

# 运行测试（后端 + 前端）
test: test-backend test-frontend

test-backend:
	@$(MAKE) -C backend test

# 手动运行大输入边界、完整矩阵与真实轮询测试
test-slow:
	@$(MAKE) -C backend test-slow

test-frontend:
	@$(PNPM) --dir frontend run lint:check
	@$(PNPM) --dir frontend run typecheck
	@$(MAKE) test-frontend-critical

test-frontend-critical:
	@$(PNPM) --dir frontend exec vitest run $(FRONTEND_CRITICAL_VITEST)
