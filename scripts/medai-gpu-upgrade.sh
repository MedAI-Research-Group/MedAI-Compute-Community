#!/bin/bash
# Only started by the guardian after an administrator schedules a paired update.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
driver=$(cat /sys/module/nvidia/version)
[[ $driver =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
lib=$(readlink -f /usr/lib/x86_64-linux-gnu/libnvidia-ml.so.1)
[[ $lib == "/usr/lib/x86_64-linux-gnu/libnvidia-ml.so.$driver" ]]
# Keep the previous NVML private to the unprivileged diagnostic subprocess.
install -d -m 0755 "/usr/local/lib/medai-gpu-guardian/$driver"
install -m 0644 "$lib" "/usr/local/lib/medai-gpu-guardian/$driver/libnvidia-ml.so.1"
packages=(linux-generic linux-modules-nvidia-620-server-open-generic
          nvidia-headless-no-dkms-620-server-open nvidia-utils-620-server
          nvidia-compute-utils-620-server libnvidia-compute-620-server
          libnvidia-cfg1-620-server linux-firmware-nvidia-graphics)
for pkg in "${packages[@]}"; do
    [[ $(dpkg-query -W -f='${Status}' "$pkg") == "install ok installed" ]]
done
apt-get -y --no-remove --only-upgrade --no-install-recommends install "${packages[@]}"
[[ -z $(dpkg --audit) ]]
touch /run/medai-gpu-guardian/updated
