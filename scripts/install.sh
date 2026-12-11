#!/bin/sh
# Polaris CLI (polaris-cli) 安装脚本。
#
# 用法：
#   curl -fsSL https://raw.githubusercontent.com/polarismesh/polaris-cli/main/scripts/install.sh | sh
#
# 环境变量：
#   POLARIS_CLI_VERSION      要安装的版本，如 v1.0.0 / 1.0.0；默认 latest
#   POLARIS_CLI_INSTALL_DIR  安装目录；默认 $HOME/.local/bin（不需要 root）
#   POLARIS_CLI_REPO         GitHub 仓库 owner/name；默认 polarismesh/polaris-cli（待确认）
#   POLARIS_CLI_BASE_URL     GitHub（或镜像）地址；默认 https://github.com
#
# 支持平台：linux / darwin × amd64 / arm64。Windows 请从 Release 页面手动下载 zip。

set -eu

BINARY="polaris-cli"
REPO="${POLARIS_CLI_REPO:-polarismesh/polaris-cli}"
VERSION="${POLARIS_CLI_VERSION:-latest}"
INSTALL_DIR="${POLARIS_CLI_INSTALL_DIR:-${HOME:?HOME is not set}/.local/bin}"
BASE_URL="${POLARIS_CLI_BASE_URL:-https://github.com}"
BASE_URL="${BASE_URL%/}"

TMP_DIR=""

log() {
	printf '%s\n' "$*" >&2
}

fail() {
	printf 'polaris-cli install: error: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
		rm -rf "$TMP_DIR"
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

has() {
	command -v "$1" >/dev/null 2>&1
}

detect_os() {
	os_raw="$(uname -s 2>/dev/null || echo unknown)"
	case "$os_raw" in
		Linux) echo linux ;;
		Darwin) echo darwin ;;
		MINGW* | MSYS* | CYGWIN* | Windows_NT)
			fail "Windows is not supported by this script; download the .zip from ${BASE_URL}/${REPO}/releases" ;;
		*) fail "unsupported operating system: ${os_raw} (supported: Linux, Darwin)" ;;
	esac
}

detect_arch() {
	arch_raw="$(uname -m 2>/dev/null || echo unknown)"
	case "$arch_raw" in
		x86_64 | amd64) arch=amd64 ;;
		aarch64 | arm64) arch=arm64 ;;
		*) fail "unsupported architecture: ${arch_raw} (supported: amd64, arm64)" ;;
	esac
	# Apple Silicon 上用 Rosetta 运行的 shell 会报告 x86_64，优先安装原生 arm64。
	if [ "$1" = "darwin" ] && [ "$arch" = "amd64" ]; then
		if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = "1" ]; then
			arch=arm64
		fi
	fi
	echo "$arch"
}

# download <url> <output-file>
download() {
	if has curl; then
		curl -fsSL --retry 3 -o "$2" "$1" || fail "download failed: $1"
	elif has wget; then
		wget -q -O "$2" "$1" || fail "download failed: $1"
	else
		fail "neither curl nor wget is available"
	fi
}

# 通过 GitHub 的 releases/latest 重定向解析最新 tag。
resolve_latest_tag() {
	latest_url="${BASE_URL}/${REPO}/releases/latest"
	effective=""
	if has curl; then
		effective="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null)" || effective=""
	elif has wget; then
		effective="$(wget -S --spider --max-redirect=0 "$latest_url" 2>&1 | awk 'tolower($1) == "location:" { print $2 }' | tail -n 1 | tr -d '\r')" || effective=""
	else
		fail "neither curl nor wget is available"
	fi
	case "$effective" in
		*/releases/tag/*) tag="${effective##*/releases/tag/}" ;;
		*) fail "cannot resolve latest release from ${latest_url} (no published release? set POLARIS_CLI_VERSION explicitly)" ;;
	esac
	[ -n "$tag" ] || fail "cannot resolve latest release from ${latest_url}"
	echo "$tag"
}

# sha256_of <file>
sha256_of() {
	if has sha256sum; then
		sha256sum "$1" | awk '{ print $1 }'
	elif has shasum; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	else
		fail "neither sha256sum nor shasum is available; cannot verify checksum"
	fi
}

main() {
	has tar || fail "tar is required"
	has uname || fail "uname is required"

	os="$(detect_os)"
	arch="$(detect_arch "$os")"

	if [ "$VERSION" = "latest" ]; then
		log "Resolving latest release of ${REPO} ..."
		tag="$(resolve_latest_tag)"
	else
		case "$VERSION" in
			v*) tag="$VERSION" ;;
			*) tag="v${VERSION}" ;;
		esac
	fi
	ver="${tag#v}"

	archive="${BINARY}_${ver}_${os}_${arch}.tar.gz"
	release_url="${BASE_URL}/${REPO}/releases/download/${tag}"

	TMP_DIR="$(mktemp -d 2>/dev/null || mktemp -d -t polaris-cli)" || fail "cannot create temp directory"

	log "Downloading ${archive} (${tag}) ..."
	download "${release_url}/${archive}" "${TMP_DIR}/${archive}"
	download "${release_url}/checksums.txt" "${TMP_DIR}/checksums.txt"

	expected="$(awk -v f="$archive" '$2 == f || $2 == "*" f { print $1; exit }' "${TMP_DIR}/checksums.txt")"
	[ -n "$expected" ] || fail "checksum for ${archive} not found in checksums.txt"
	actual="$(sha256_of "${TMP_DIR}/${archive}")"
	if [ "$expected" != "$actual" ]; then
		fail "checksum mismatch for ${archive}: expected ${expected}, got ${actual}"
	fi
	log "Checksum verified (sha256 ${actual})."

	mkdir -p "${TMP_DIR}/extract"
	tar -xzf "${TMP_DIR}/${archive}" -C "${TMP_DIR}/extract" || fail "failed to extract ${archive}"
	bin_src="${TMP_DIR}/extract/${BINARY}"
	[ -f "$bin_src" ] || fail "binary '${BINARY}' not found in ${archive}"

	mkdir -p "$INSTALL_DIR" || fail "cannot create install directory ${INSTALL_DIR} (set POLARIS_CLI_INSTALL_DIR to a writable directory)"
	[ -w "$INSTALL_DIR" ] || fail "install directory ${INSTALL_DIR} is not writable (set POLARIS_CLI_INSTALL_DIR to a writable directory)"

	dest="${INSTALL_DIR}/${BINARY}"
	# 先复制到同目录临时文件再 rename，避免覆盖正在运行的旧二进制时出错。
	cp "$bin_src" "${dest}.tmp.$$" || fail "cannot write ${dest}"
	chmod 0755 "${dest}.tmp.$$"
	mv -f "${dest}.tmp.$$" "$dest" || { rm -f "${dest}.tmp.$$"; fail "cannot install to ${dest}"; }

	log ""
	log "polaris-cli ${tag} installed to ${dest}"
	if installed_version="$("$dest" --version 2>/dev/null)"; then
		log "  ${installed_version}"
	fi

	case ":${PATH:-}:" in
		*":${INSTALL_DIR}:"*) ;;
		*)
			log ""
			log "NOTE: ${INSTALL_DIR} is not in your PATH. Add it, e.g.:"
			log "  echo 'export PATH=\"${INSTALL_DIR}:\$PATH\"' >> ~/.profile   # or ~/.bashrc / ~/.zshrc"
			;;
	esac
}

main "$@"
