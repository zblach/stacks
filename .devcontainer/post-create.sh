#!/usr/bin/env bash
# Tooling for developing and testing `stacks`: shellcheck, bats, yq, gum, freeze (the last three pinned).
set -euo pipefail
YQ_VERSION=4.54.3   # keep in step with mise.toml
GUM_VERSION=2.0.2   # keep in step with mise.toml
FREEZE_VERSION=0.2.2   # docs screenshots only (docs/screenshots.sh); keep in step with mise.dev.toml
arch=$(dpkg --print-architecture)   # amd64 | arm64
sudo apt-get update -qq
sudo apt-get install -y -qq shellcheck bats
sudo curl -fsSL -o /usr/local/bin/yq "https://github.com/mikefarah/yq/releases/download/v${YQ_VERSION}/yq_linux_${arch}"
sudo chmod +x /usr/local/bin/yq
case $arch in amd64) gum_arch=x86_64 ;; arm64) gum_arch=arm64 ;; *) echo "unsupported arch $arch" >&2; exit 1 ;; esac
tmp=$(mktemp -d)
curl -fsSL "https://github.com/charmbracelet/gum/releases/download/v${GUM_VERSION}/gum_${GUM_VERSION}_Linux_${gum_arch}.tar.gz" | tar -xz -C "$tmp"
sudo install -m 755 "$(find "$tmp" -name gum -type f | head -n1)" /usr/local/bin/gum
rm -rf "$tmp"
tmp=$(mktemp -d)
curl -fsSL "https://github.com/charmbracelet/freeze/releases/download/v${FREEZE_VERSION}/freeze_${FREEZE_VERSION}_Linux_${gum_arch}.tar.gz" | tar -xz -C "$tmp"
sudo install -m 755 "$(find "$tmp" -name freeze -type f | head -n1)" /usr/local/bin/freeze
rm -rf "$tmp"
yq --version && gum --version && bats --version && freeze --version
