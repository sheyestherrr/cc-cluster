# 在本机构建 worker 镜像，其中的 tmux 与宿主同一版本；用于宿主 tmux 桥接，见 docs/tmux-bridge.md。只需要 docker 和 make。
DOCKER       ?= docker
WORKER_IMG   ?= cc-cluster-worker:dev
# 取宿主 tmux -V 的版本号；宿主没有 tmux 时为空，镜像中只有发行版自带的 tmux。
TMUX_VERSION ?= $(shell tmux -V 2>/dev/null | awk '{print $$2}')

.PHONY: image-worker
image-worker:
	$(DOCKER) build --build-arg TMUX_VERSION=$(TMUX_VERSION) -t $(WORKER_IMG) images/worker
