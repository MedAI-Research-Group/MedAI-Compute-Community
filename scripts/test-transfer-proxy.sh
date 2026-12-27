#!/usr/bin/env bash
# Exercise the deployment template with Nginx and a loopback-only test backend.
set -euo pipefail
config=$(mktemp)
trap 'rm -f "$config"' EXIT
# Keep the API locations and inherited directives intact. No TLS keys needed.
sed -e 's/listen 443 ssl;/listen 127.0.0.1:8080;/' \
    -e '/^[[:space:]]*ssl_certificate/d' deploy/medai-tianqi/nginx.conf > "$config"
cat >> "$config" <<'NGINX'
server {
    listen 127.0.0.1:18880;
    # This is only the synthetic upstream. The deployment server must be
    # the one accepting or rejecting the request size.
    client_max_body_size 0;
    location = /instance/transfers { return 200 "received $content_length"; }
    location / { return 404; }
}
NGINX

docker run --rm --network none --entrypoint sh \
  -v "$config:/etc/nginx/conf.d/default.conf:ro" nginx:alpine -ec '
    nginx -t
    nginx
    url=http://127.0.0.1:8080/api/instance/transfers
    # A 9 MiB file in two chunks, then a manifest larger than the default.
    for size in 8 1 5 32; do
      dd if=/dev/zero bs=1048576 count="$size" 2>/dev/null | tr "\\000" x >/tmp/payload
      response=$(wget -qO- --post-file=/tmp/payload "$url?id=10")
      echo "Transfer response for $size MiB: $response"
      test "$response" = "received $((size * 1048576))"
    done
    # Trigger the real size checks with headers only. An upstream 404
    # would indicate that the request escaped the proxy size limit.
    expect_413() {
      status=$(printf "POST %s HTTP/1.1\\r\\nHost: localhost\\r\\nContent-Length: %d\\r\\nConnection: close\\r\\n\\r\\n" "$1" "$2" |
        nc -w 5 127.0.0.1 8080 | head -n 1)
      echo "$1 $2 bytes $status"
      case "$status" in "HTTP/1.1 413 "*) ;; *) exit 1 ;; esac
    }
    expect_413 /api/other 5242880
    expect_413 /api/instance/transfers 33554433
  '
