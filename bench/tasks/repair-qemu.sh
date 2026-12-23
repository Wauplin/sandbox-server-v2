# The verifiers of the two qemu tasks cannot install curl any more: the bullseye security
# archive answers 404. For run.py --before-tests: curl from wget, same for both settings.
apt-get update -qq; apt-get install -y -qq wget sshpass expect
cat > /usr/local/bin/curl <<'S'
#!/bin/bash
o=-; while [ $# -gt 0 ]; do case "$1" in -o|--output) o=$2; shift;; http*) u=$1;; -w|--proto|-H|--retry) shift;; esac; shift; done
exec wget -q -O "$o" "$u"
S
chmod +x /usr/local/bin/curl
