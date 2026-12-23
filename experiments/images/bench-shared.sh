# Shared cache on a bucket: fill it from one Job (FILL=1), read it from another. Bucket at /dev2 (rw to fill).
exec 2>&1; echo START; nproc
cp /dev2/images/sbx-image /sbx-image; chmod +x /sbx-image
S=/dev2/images/shared-$TAG
for i in ubuntu:24.04 python:3.12 node:22 alexgshaw/chess-best-move:20251031 pytorch/pytorch:latest; do
  rm -rf /c; echo "## $i"; time /sbx-image -shared $S $ARGS -cache /c $i | cut -c1-170 | grep -vE ' 0.[0-9] MB'
done
ls -l $S/layers | awk '{s+=$5}END{print s/1e6" MB in packs"}'
