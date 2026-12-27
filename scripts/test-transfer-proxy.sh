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
      test "$response" = "received $((size * 1048576))"
    done
    # The higher limit must not apply to other endpoints.
    printf "POST /api/other HTTP/1.1\\r\\nHost: localhost\\r\\nContent-Length: 5242880\\r\\nConnection: close\\r\\n\\r\\n" |
      nc -w 5 127.0.0.1 8080 | grep -q "HTTP/1.1 413"
  '
