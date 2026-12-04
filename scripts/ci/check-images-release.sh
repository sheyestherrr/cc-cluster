#!/bin/sh
# 核对镜像版本：internal/update/images.go 中的 ImagesRelease，即程序默认使用、提示更新时对照的网关镜像与 worker 镜像的版本。
# 镜像只在 images/ 有改动的版本中重新构建；其余版本发布时，为镜像版本的镜像加上该版本的标签。
#
#   sh scripts/ci/check-images-release.sh           日常检查
#   sh scripts/ci/check-images-release.sh v0.0.12   发布时，传入本次的版本
#
# 规则：
# - 镜像版本已发布（有同名标签）时，images/ 自该标签起不得有改动；有改动时须将镜像版本改为待发布的版本。
# - 发布时，镜像版本须等于本次的版本，或已发布且符合上一条。
# 需要完整的标签（检出时 fetch-depth: 0）。
# 成功时输出两行，可直接追加到 GITHUB_OUTPUT：images=<镜像版本>、build=true|false（镜像版本等于本次的版本时为 true）。
set -eu

file=internal/update/images.go
release=${1:-}

images=$(sed -n 's/^const ImagesRelease = "\(.*\)"$/\1/p' "$file")
if ! printf '%s' "$images" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?'; then
	echo "$file 中缺少 ImagesRelease，或其值不符合 v主.次.修订[-预发布] 格式" >&2
	exit 1
fi
if [ -z "$(git tag --list 'v*')" ]; then
	echo "没有版本标签，无法核对镜像版本：检出时需设置 fetch-depth: 0" >&2
	exit 1
fi

build=false
if [ "$images" = "$release" ]; then
	build=true
elif git rev-parse --quiet --verify "refs/tags/$images^{commit}" >/dev/null; then
	# 与工作区比较：本机提交前运行时也包括尚未提交的改动（CI 中工作区即提交的内容）。
	if ! git diff --quiet "$images" -- images/; then
		echo "images/ 自 $images 起有改动，请将 $file 中的 ImagesRelease 改为待发布的版本：" >&2
		git diff --stat "$images" -- images/ >&2
		exit 1
	fi
elif [ -n "$release" ]; then
	echo "镜像版本 $images 尚未发布，与本次的版本 $release 不同，请将 $file 中的 ImagesRelease 改为 $release" >&2
	exit 1
fi

echo "images=$images"
echo "build=$build"
