#!/bin/sh
# Post-install hook for synapse (.deb / .rpm):
# Creates the unprivileged synapse user and 0700 /var/lib/synapse + 0600 /etc/synapse/synapse.env
# WITHOUT starting the service automatically (ADR-025).
set -eu

if [ -x /usr/bin/synapse ] && { command -v useradd >/dev/null 2>&1 || command -v adduser >/dev/null 2>&1; }; then
  /usr/bin/synapse install --no-start >/dev/null
else
  install -d -m 0700 /var/lib/synapse
  install -d -m 0755 /etc/synapse
fi
