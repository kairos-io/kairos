#!/bin/bash
set -ex
IMAGE=quay.io/kairos/hadron:v0.6.3-standard-amd64-generic-v4.9.3-k3s-v1.37.3-k3s1
pushd image-bundle
    docker build -t bundle .
popd

if [ ! -d data ]; then
 mkdir data
fi

pushd data
    docker save bundle -o bundle.tar
popd

docker pull $IMAGE

docker run -v "$PWD"/config.yaml:/config.yaml \
             -v "$PWD"/build:/tmp/auroraboot \
             -v /var/run/docker.sock:/var/run/docker.sock \
             -v "$PWD"/data:/tmp/data \
             --rm -ti quay.io/kairos/auroraboot:v4.9.3 \
             --set "disable_http_server=true" \
             --set "disable_netboot=true" \
             --set "container_image=oci://$IMAGE" \
             --set "iso.overlay_iso=/tmp/data" \
             --cloud-config /config.yaml \
             --set "state_dir=/tmp/auroraboot"

echo "Custom ISO ready at:"
ls "$PWD"/build/*.iso
