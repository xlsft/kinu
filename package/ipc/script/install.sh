#!/usr/bin/env bash
# Builds kinu and installs the IPC broker as a systemd user service.
set -euo pipefail

pkg_dir="$(cd "$(dirname "$0")/.." && pwd)"
bin_dir="$HOME/.local/bin"
unit_dir="$HOME/.config/systemd/user"

echo ">> building kinu"
mkdir -p "$bin_dir"
go build -C "$pkg_dir" -o "$bin_dir/kinu" ./cmd/kinu

echo ">> installing user unit"
mkdir -p "$unit_dir"
cp "$pkg_dir/script/kinu-ipc.service" "$unit_dir/"

systemctl --user daemon-reload
systemctl --user enable --now kinu-ipc.service

echo ">> done; check with: systemctl --user status kinu-ipc && kinu ping"
