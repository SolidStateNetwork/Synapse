#!/bin/sh
# Pre-remove hook for synapse (.deb / .rpm):
# Stops synapse.service if systemd is active while preserving /var/lib/synapse data (ADR-025).
set -eu

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
  systemctl stop synapse.service >/dev/null 2>&1 || true
  systemctl disable synapse.service >/dev/null 2>&1 || true
fi
