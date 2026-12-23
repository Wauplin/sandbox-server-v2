# Pull each image into an empty cache, then again from the cache. Runs in a Job: see run.sh.
exec 2>&1; echo START; nproc
cp /dev2/images/sbx-image /sbx-image; chmod +x /sbx-image
for i in ${IMAGES:-ubuntu:24.04 python:3.12 node:22 alexgshaw/chess-best-move:20251031 pytorch/pytorch:latest}; do
  rm -rf /c; echo "## $i"
  /sbx-image $ARGS -cache /c $i | cut -c1-170
  /sbx-image -cache /c $i | grep -v manifest | cut -c1-60; du -sh /c | cut -f1
done
if [ -z "$IMAGES" ]; then rm -rf /c; echo "## three at once"; time /sbx-image -q -cache /c ubuntu:24.04 python:3.12 node:22; fi
