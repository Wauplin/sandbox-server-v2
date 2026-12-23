#!/bin/bash
# Docker and Compose inside a sandbox: what Harbor's compose tasks need.
apt-get update -qq; apt-get install -y -qq docker.io docker-compose-v2 docker-buildx iptables curl >/dev/null
# gVisor has the iptables tables of the legacy interface, not nftables.
update-alternatives --set iptables /usr/sbin/iptables-legacy; update-alternatives --set ip6tables /usr/sbin/ip6tables-legacy
echo 1 > /proc/sys/net/ipv4/ip_forward
mkdir -p /var/lib/docker
mount -t tmpfs docker /var/lib/docker # overlay on overlay is refused, a tmpfs below is fine
if [ ! -d /sys/fs/cgroup/memory ]; then # Docker wants cgroups; gVisor has its own v1 controllers
  mount -t tmpfs cgroup /sys/fs/cgroup
  for c in cpu cpuacct cpuset devices memory pids; do mkdir /sys/fs/cgroup/$c; mount -t cgroup -o $c none /sys/fs/cgroup/$c; done
fi
nohup dockerd ${DOCKERD_FLAGS:---ip6tables=false} > /var/log/dockerd.log 2>&1 &
for i in $(seq 40); do docker info >/dev/null 2>&1 && break; sleep 1; done
docker info | grep -E "Storage|Cgroup|Version"
mkdir -p /c && cd /c
cat > Dockerfile <<'D'
FROM python:3.12-alpine
RUN apk add --no-cache curl && pip install --no-cache-dir psycopg[binary]
CMD ["sleep", "infinity"]
D
cat > compose.yaml <<'Y'
services:
  main:
    build: .
    depends_on:
      db: {condition: service_healthy}
  db:
    image: postgres:17-alpine
    environment: {POSTGRES_PASSWORD: x}
    healthcheck: {test: pg_isready -U postgres, interval: 1s, retries: 40}
  web:
    image: nginx:alpine
    ports: ["8080:80"]
Y
time docker compose up -d --build
docker compose ps -a
mount | grep -E 'cgroup|docker'; grep -vE 'level=info' /var/log/dockerd.log | cut -c1-300 | head -25
