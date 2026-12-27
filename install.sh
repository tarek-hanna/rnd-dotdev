#!/bin/sh
set -eu

OWNER="tarek-hanna"
REPO="rnd-dotdev"
BINARY="dotdev"
INSTALL_DIR="${INSTALL_DIR:-${HOME}/.local/bin}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "${OS}" in
  darwin|linux) ;;
  *)
    echo "error: unsupported OS: ${OS}" >&2
    exit 1
    ;;
esac

case "${ARCH}" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "error: unsupported architecture: ${ARCH}" >&2
    exit 1
    ;;
esac

# Prefer native arm64 binary on Apple Silicon even when running under Rosetta 2.
if [ "${OS}" = "darwin" ] && [ "${ARCH}" = "amd64" ]; then
  if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = "1" ]; then
    ARCH="arm64"
  fi
fi

ASSET="${BINARY}-${OS}-${ARCH}"
if [ -n "${DOTDEV_VERSION:-}" ]; then
  BASE_URL="https://github.com/${OWNER}/${REPO}/releases/download/${DOTDEV_VERSION}"
else
  BASE_URL="https://github.com/${OWNER}/${REPO}/releases/latest/download"
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

echo "Downloading ${ASSET}..."
curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMP_DIR}/${ASSET}"
curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMP_DIR}/checksums.txt"

EXPECTED="$(grep "  ${ASSET}\$" "${TMP_DIR}/checksums.txt" | awk '{print $1}')"
if [ -z "${EXPECTED}" ]; then
  echo "error: checksum entry not found for ${ASSET}" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "${TMP_DIR}/${ASSET}" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "${TMP_DIR}/${ASSET}" | awk '{print $1}')"
else
  echo "error: neither sha256sum nor shasum found to verify download" >&2
  exit 1
fi

if [ "${EXPECTED}" != "${ACTUAL}" ]; then
  echo "error: checksum mismatch for ${ASSET}" >&2
  echo "  expected: ${EXPECTED}" >&2
  echo "  actual:   ${ACTUAL}" >&2
  exit 1
fi

mkdir -p "${INSTALL_DIR}"
if [ -w "${INSTALL_DIR}" ]; then
  install -m 755 "${TMP_DIR}/${ASSET}" "${INSTALL_DIR}/${BINARY}"
else
  sudo install -m 755 "${TMP_DIR}/${ASSET}" "${INSTALL_DIR}/${BINARY}"
fi

echo "Installed ${BINARY} (${OS}/${ARCH}) to ${INSTALL_DIR}/${BINARY}"

case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    echo "note: add ${INSTALL_DIR} to your PATH to run '${BINARY}' directly."
    ;;
esac
