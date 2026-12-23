#!/bin/bash
# What agents and Harbor do: a second user, root commands, tmux as terminus-2 drives it.
apt-get update -qq; apt-get install -y -qq tmux sudo asciinema util-linux openssh-server >/dev/null
useradd -m -s /bin/bash agent; mkdir -p /app; chown agent:agent /app
echo "agent ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/agent
