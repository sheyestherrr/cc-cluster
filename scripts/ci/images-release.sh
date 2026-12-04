#!/bin/sh
# 算出镜像版本：最近一次修改 images/ 的提交首次发布的版本。发布工作流据此决定是否构建镜像，并把它注入二进制。
#
#   sh scripts/ci/images-release.sh v0.0.12
#
# 在本次版本之前发布、且 images/ 与当前提交完全相同的版本中，取最早的一个；本次是正式版时不考虑预发布版。
# 找不到时，本次改动了镜像，镜像版本就是本次的版本。需要完整的历史与标签（检出时 fetch-depth: 0）。
# 输出两行，可直接追加到 GITHUB_OUTPUT：images=<镜像版本>、build=true|false（需要构建镜像时为 true）。
set -eu

release=${1:?用法：images-release.sh <本次的版本>}
if [ -z "$(git tag --list 'v*')" ]; then
	echo "没有版本标签，无法确定镜像版本：检出时需设置 fetch-depth: 0" >&2
	exit 1
fi
last=$(git log -1 --format=%H -- images/)
if [ -z "$last" ]; then
	echo "images/ 没有提交记录" >&2
	exit 1
fi

images=
for t in $(git tag --list 'v*' --merged HEAD --contains "$last" --sort=creatordate); do
	[ "$t" = "$release" ] && continue
	printf '%s' "$t" | grep -Eqx 'v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?' || continue
	case $release in
	*-*) ;;
	*) case $t in *-*) continue ;; esac ;;
	esac
	git diff --quiet "$t" HEAD -- images/ || continue
	images=$t
	break
done

if [ -n "$images" ]; then
	echo "images=$images"
	echo "build=false"
else
	echo "images=$release"
	echo "build=true"
fi
