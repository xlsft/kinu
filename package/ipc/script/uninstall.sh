#!/usr/bin/env bash
# Stops and removes the kinu IPC broker user service and the kinu binary.
set -euo pipefail

systemctl --user disable --now kinu-ipc.service 2>/dev/null || true
rm -f "$HOME/.config/systemd/user/kinu-ipc.service"
systemctl --user daemon-reload

rm -f "$HOME/.local/bin/kinu"

echo ">> removed; stale sockets are cleaned on next broker start"
