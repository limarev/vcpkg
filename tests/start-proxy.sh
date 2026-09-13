#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 3 ]]; then
    echo "usage: $0 <routes.txt> <https://local-address[:port]> <nginx-directory>" >&2
    exit 2
fi

routes="$1"
proxy_url="${2%/}"
nginx_dir="$3"
if [[ ! -f "$routes" ]]; then
    echo "Route file does not exist: $routes" >&2
    exit 2
fi
if [[ ! "$proxy_url" =~ ^https://(localhost|[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+|\[[0-9a-fA-F:]+\])(:([0-9]+))?$ ]]; then
    echo "Proxy URL must use HTTPS and a local IP address or localhost, with an optional port." >&2
    exit 2
fi
host="${BASH_REMATCH[1]}"
port="${BASH_REMATCH[3]:-8443}"
proxy_url="https://$host:$port"
if [[ ${#port} -gt 5 ]] || (( 10#$port < 1 || 10#$port > 65535 )); then
    echo "Proxy port must be between 1 and 65535." >&2
    exit 2
fi
bind_host="$host"
if [[ "$host" == localhost ]]; then
    bind_host=127.0.0.1
fi
mkdir -p "$nginx_dir"
nginx_dir="$(cd "$nginx_dir" && pwd)"
container_id=""
cleanup() {
    exit_code=$?
    trap - EXIT
    if [[ -n "$container_id" ]]; then
        docker logs "$container_id" >&2 || true
        docker rm -f "$container_id" >/dev/null 2>&1 || true
    fi
    exit "$exit_code"
}
trap cleanup EXIT

resolver="$(docker run --rm --entrypoint awk nginx:alpine \
    '/^nameserver[[:space:]]+/{print $2; exit}' /etc/resolv.conf)"
if [[ ! "$resolver" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
    echo "Could not determine an IPv4 DNS resolver for the proxy container." >&2
    exit 1
fi

{
    echo 'server {'
    echo '  listen 8443 ssl;'
    echo '  ssl_certificate /etc/nginx/tls/nginx.crt;'
    echo '  ssl_certificate_key /etc/nginx/tls/nginx.key;'
    echo '  auth_basic "vcpkg proxy";'
    echo '  auth_basic_user_file /etc/nginx/.htpasswd;'
    echo '  recursive_error_pages on;'
    echo '  proxy_intercept_errors on;'
    echo '  error_page 301 302 303 307 308 = @follow_redirect;'
    echo '  proxy_set_header Authorization "";'
    echo "  resolver $resolver ipv6=off;"
    echo '  proxy_ssl_server_name on;'
    echo '  proxy_headers_hash_max_size 8192;'
    echo '  proxy_buffer_size 128k;'
    echo '  proxy_buffers 8 256k;'
    echo '  proxy_busy_buffers_size 256k;'
    proxy_paths=""
    while IFS=' ' read -r source_origin proxy_path; do
        [[ -n "$source_origin" ]] || continue
        case " $proxy_paths " in
            *" $proxy_path "*) continue ;;
        esac
        proxy_paths="$proxy_paths $proxy_path"
        echo "  location /$proxy_path/ {"
        echo '    if ($uri !~* "\.(7z|a|apk|ar|bz|bz2|cab|cpio|crate|deb|gem|grz|gz|iso|jar|lha|lrz|lz|lz4|lzh|lzma|lzo|mtree|nupkg|pax|paxr|pkg|rar|raw|rpm|tar|tbz|tbz2|tgz|tlz|txz|tzst|uu|war|warc|whl|xar|xz|z|zip|zst)(/download)?$") { return 404; }'
        echo '    limit_except GET { deny all; }'
        echo "    proxy_pass $source_origin/;"
        echo '  }'
    done < "$routes"
    echo '  location @follow_redirect {'
    echo '    set $redirect_url $upstream_http_location;'
    echo '    proxy_pass $redirect_url;'
    echo '  }'
    echo '  location / { return 404; }'
    echo '}'
} >"$nginx_dir/proxy.conf"

mkdir -p "$nginx_dir/tls"
openssl req -x509 -nodes -newkey rsa:2048 -days 1 \
    -keyout "$nginx_dir/tls/nginx.key" \
    -out "$nginx_dir/tls/nginx.crt" \
    -subj "/CN=$host" >/dev/null 2>&1
openssl passwd -apr1 -salt test secret | sed 's/^/user:/' >"$nginx_dir/.htpasswd"

container_id="$(docker run -d \
    -p "$bind_host:$port:8443" \
    -v "$nginx_dir/proxy.conf:/etc/nginx/conf.d/default.conf:ro" \
    -v "$nginx_dir/.htpasswd:/etc/nginx/.htpasswd:ro" \
    -v "$nginx_dir/tls:/etc/nginx/tls:ro" \
    nginx:alpine)"

for _ in {1..20}; do
    if curl --insecure --silent --connect-timeout 1 --max-time 2 --output /dev/null "$proxy_url/"; then
        docker exec "$container_id" nginx -t >&2
        trap - EXIT
        echo "$container_id"
        exit 0
    fi
    sleep 1
done
echo "Proxy did not become ready at $proxy_url" >&2
exit 1
