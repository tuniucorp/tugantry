#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
state_dir="$root/.build/dev"
session_name=${DEV_SESSION_NAME:-tugantry-dev}
session_name_file="$state_dir/session-name"
compose_project_file="$state_dir/compose-project"
access_mode_file="$state_dir/access-mode"
runtime_mode_file="$state_dir/runtime-mode"
backend_pid_file="$state_dir/backend.pid"
frontend_pid_file="$state_dir/frontend.pid"
backend_log="$state_dir/backend.log"
frontend_log="$state_dir/frontend.log"
mdns_log="$state_dir/mdns.log"
mobile_ca_log="$state_dir/mobile-ca.log"
access_url_file="$state_dir/access-url"
mobile_tls_dir="$state_dir/mobile-tls"
mobile_tls_private_dir="$mobile_tls_dir/private"
mobile_tls_public_dir="$mobile_tls_dir/public"
mobile_tls_ca_key="$mobile_tls_private_dir/ca-key.pem"
mobile_tls_ca_cert="$mobile_tls_private_dir/ca-cert.pem"
mobile_tls_server_key="$mobile_tls_private_dir/server-key.pem"
mobile_tls_server_cert="$mobile_tls_private_dir/server-cert.pem"
mobile_tls_download_cert="$mobile_tls_public_dir/tugantry-mobile-ca.cer"
mobile_tls_profile="$mobile_tls_public_dir/tugantry-mobile-ca.mobileconfig"
mobile_file_browser_container=tugantry-mob-file-browser
mobile_files_root="$root/.local-pvc/mobile-files"
mobile_compose_project=tugantry-mob
local_env_file=${TUGANTRY_ENV_FILE:-"$root/.env"}
compose_file=${DEV_COMPOSE_FILE:-"$root/docker-compose.pi.yml"}
if [[ "$compose_file" != /* ]]; then compose_file="$root/$compose_file"; fi
if [[ -z "${DEV_SESSION_NAME:-}" && -f "$session_name_file" ]]; then session_name=$(cat "$session_name_file"); fi

usage() {
  echo "usage: $0 start <mock|pi> [local|mobile|mobile-safari] | stop | status | logs" >&2
  exit 2
}

detect_lan_address() {
  local candidate="" interface
  if command -v route >/dev/null && command -v ipconfig >/dev/null; then
    interface=$(route -n get default 2>/dev/null | awk '/interface:/{print $2; exit}')
    if [[ -n "$interface" ]]; then candidate=$(ipconfig getifaddr "$interface" 2>/dev/null || true); fi
  fi
  if [[ -z "$candidate" ]] && command -v hostname >/dev/null; then
    candidate=$(hostname -I 2>/dev/null | awk '{print $1}' || true)
  fi
  [[ "$candidate" =~ ^[A-Za-z0-9.-]+$ && "$candidate" != "127.0.0.1" ]] || {
    echo "Unable to detect a LAN address; connect to a LAN or set up a reachable interface first" >&2
    return 1
  }
  printf '%s' "$candidate"
}

env_value() {
  local key=$1 line value
  [[ -f "$local_env_file" ]] || return 0
  line=$(grep -E "^${key}=" "$local_env_file" | tail -n 1 || true)
  value=${line#*=}
  value=${value%$'\r'}
  if [[ "$value" == \"*\" && "$value" == *\" ]]; then value=${value:1:${#value}-2}; fi
  printf '%s' "$value"
}

stop_tree() {
  local pid=$1 child attempt
  for child in $(pgrep -P "$pid" 2>/dev/null || true); do stop_tree "$child"; done
  kill "$pid" 2>/dev/null || true
  for attempt in {1..20}; do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.1
  done
  kill -KILL "$pid" 2>/dev/null || true
}

stop_processes() {
  local file pid
  for file in "$frontend_pid_file" "$backend_pid_file"; do
    if [[ -f "$file" ]]; then
      pid=$(cat "$file")
      stop_tree "$pid"
      rm -f "$file"
    fi
  done
}

stop_tmux() {
  tmux has-session -t "=$session_name" 2>/dev/null && tmux kill-session -t "=$session_name" || true
}

wait_url() {
  local name=$1 url=$2 tries=${3:-60}
  local -a curl_options=(--noproxy '*' --max-time 2 --fail --silent --output /dev/null)
  if [[ "$url" == https://* && -n "${DEV_TLS_CA:-}" ]]; then
    curl_options+=(--cacert "$DEV_TLS_CA")
  fi
  for ((attempt=1; attempt<=tries; attempt++)); do
    if curl "${curl_options[@]}" "$url"; then return 0; fi
    sleep 1
  done
  echo "$name did not become ready: $url" >&2
  return 1
}

ensure_mobile_tls() {
  local public_host=$1 lan_address=$2 san extension_file csr_file certificate_data
  umask 077
  install -d -m 700 "$mobile_tls_private_dir"
  install -d -m 755 "$mobile_tls_public_dir"
  if [[ ! -s "$mobile_tls_ca_key" || ! -s "$mobile_tls_ca_cert" ]]; then
    openssl req -x509 -newkey rsa:2048 -sha256 -days 3650 -nodes \
      -keyout "$mobile_tls_ca_key" \
      -out "$mobile_tls_ca_cert" \
      -subj "/CN=TuGantry Mobile Development CA" \
      -addext "basicConstraints=critical,CA:TRUE" \
      -addext "keyUsage=critical,keyCertSign,cRLSign" >/dev/null 2>&1
  fi
  san="DNS:mob.tugantry.local,IP:${lan_address}"
  if [[ "$public_host" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    [[ "$public_host" == "$lan_address" ]] || san+=",IP:${public_host}"
  elif [[ "$public_host" != "mob.tugantry.local" ]]; then
    san+=",DNS:${public_host}"
  fi
  extension_file=$(mktemp "$mobile_tls_private_dir/server-extensions.XXXXXX")
  csr_file=$(mktemp "$mobile_tls_private_dir/server.XXXXXX.csr")
  printf '%s\n' \
    '[server]' \
    "subjectAltName=${san}" \
    'basicConstraints=critical,CA:FALSE' \
    'keyUsage=critical,digitalSignature,keyEncipherment' \
    'extendedKeyUsage=serverAuth' >"$extension_file"
  openssl req -new -newkey rsa:2048 -nodes \
    -keyout "$mobile_tls_server_key" \
    -out "$csr_file" \
    -subj "/CN=${public_host}" >/dev/null 2>&1
  openssl x509 -req -sha256 -days 397 \
    -in "$csr_file" \
    -CA "$mobile_tls_ca_cert" \
    -CAkey "$mobile_tls_ca_key" \
    -CAcreateserial \
    -out "$mobile_tls_server_cert" \
    -extfile "$extension_file" \
    -extensions server >/dev/null 2>&1
  rm -f "$extension_file" "$csr_file"
  openssl x509 -in "$mobile_tls_ca_cert" -outform der -out "$mobile_tls_download_cert"
  certificate_data=$(openssl base64 -A -in "$mobile_tls_download_cert")
  printf '%s\n' \
    '<?xml version="1.0" encoding="UTF-8"?>' \
    '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">' \
    '<plist version="1.0">' \
    '<dict>' \
    '  <key>PayloadContent</key>' \
    '  <array>' \
    '    <dict>' \
    '      <key>PayloadCertificateFileName</key><string>tugantry-mobile-ca.cer</string>' \
    "      <key>PayloadContent</key><data>${certificate_data}</data>" \
    '      <key>PayloadDescription</key><string>用于 TuGantry 手机 Web 本地 HTTPS 调试</string>' \
    '      <key>PayloadDisplayName</key><string>TuGantry Mobile Development CA</string>' \
    '      <key>PayloadIdentifier</key><string>io.tugantry.mobile-development-ca.root</string>' \
    '      <key>PayloadType</key><string>com.apple.security.root</string>' \
    '      <key>PayloadUUID</key><string>01E6FB7C-288F-4CE9-A860-E075E19CF397</string>' \
    '      <key>PayloadVersion</key><integer>1</integer>' \
    '    </dict>' \
    '  </array>' \
    '  <key>PayloadDescription</key><string>安装 TuGantry 手机 Web 本地 HTTPS 开发根证书</string>' \
    '  <key>PayloadDisplayName</key><string>TuGantry Mobile Development CA</string>' \
    '  <key>PayloadIdentifier</key><string>io.tugantry.mobile-development-ca</string>' \
    '  <key>PayloadOrganization</key><string>TuGantry Local Development</string>' \
    '  <key>PayloadRemovalDisallowed</key><false/>' \
    '  <key>PayloadType</key><string>Configuration</string>' \
    '  <key>PayloadUUID</key><string>7D193995-148C-444B-95FC-7072A440D869</string>' \
    '  <key>PayloadVersion</key><integer>1</integer>' \
    '</dict>' \
    '</plist>' >"$mobile_tls_profile"
  chmod 600 "$mobile_tls_ca_key" "$mobile_tls_ca_cert" "$mobile_tls_server_key" "$mobile_tls_server_cert"
  chmod 644 "$mobile_tls_download_cert" "$mobile_tls_profile"
}

ensure_frontend_deps() {
  if ! (cd "$root/frontend" && node -e "for (const name of ['next','react','react-markdown','remark-gfm']) require.resolve(name)" >/dev/null 2>&1); then
    echo "Frontend dependencies are missing or stale; running npm ci"
    (cd "$root/frontend" && npm ci)
  fi
}

start_mobile_file_browser() {
  local image=${FILE_BROWSER_IMAGE:-filebrowser/filebrowser:v2.63.18}
  command -v docker >/dev/null || { echo "docker is required for the isolated mobile file browser" >&2; exit 1; }
  mkdir -p "$mobile_files_root/projects/.tugantry-browser" "$mobile_files_root/.tugantry/filebrowser"
  docker container rm --force "$mobile_file_browser_container" >/dev/null 2>&1 || true
  docker run --detach --name "$mobile_file_browser_container" \
    --publish 127.0.0.1:18081:8081 \
    --volume "$mobile_files_root:/srv/workspace" \
    --env TUGANTRY_FILE_BROWSER_USER="$local_primary_runtime_resource_key" \
    --env TUGANTRY_FILE_BROWSER_PREVIEW_USER="tugantry-preview-reader" \
    --entrypoint /bin/sh "$image" -c '
      set -eu
      database=/srv/workspace/.tugantry/filebrowser/filebrowser.db
      if [ ! -f "$database" ]; then /bin/filebrowser config init --database "$database"; fi
      /bin/filebrowser config set --database "$database" \
        --auth.method proxy --auth.header X-TuGantry-User \
        --baseURL /api/v1/files --branding.name "TuGantry Mobile Files" \
        --branding.disableExternal --disableExec --locale zh-cn --hideDotfiles=true \
        --perm.admin=false --perm.execute=false --perm.create=true \
        --perm.rename=true --perm.modify=true --perm.delete=true \
        --perm.share=false --perm.download=false
      if /bin/filebrowser users find "$TUGANTRY_FILE_BROWSER_USER" --database "$database" >/dev/null 2>&1; then
        /bin/filebrowser users update "$TUGANTRY_FILE_BROWSER_USER" --database "$database" --perm.download=false
      fi
      if /bin/filebrowser users find "$TUGANTRY_FILE_BROWSER_PREVIEW_USER" --database "$database" >/dev/null 2>&1; then
        /bin/filebrowser users update "$TUGANTRY_FILE_BROWSER_PREVIEW_USER" --database "$database" --scope . --lockPassword=true --perm.admin=false --perm.execute=false --perm.create=false --perm.rename=false --perm.modify=false --perm.delete=false --perm.share=false --perm.download=true
      else
        /bin/filebrowser users add "$TUGANTRY_FILE_BROWSER_PREVIEW_USER" "$TUGANTRY_FILE_BROWSER_PREVIEW_USER" --database "$database" --scope . --lockPassword=true --perm.admin=false --perm.execute=false --perm.create=false --perm.rename=false --perm.modify=false --perm.delete=false --perm.share=false --perm.download=true
      fi
      exec /bin/filebrowser --database "$database" \
        --root /srv/workspace/projects/.tugantry-browser \
        --address 0.0.0.0 --port 8081 --baseURL /api/v1/files \
        --followExternalSymlinks
    ' >/dev/null
  wait_url "Mobile File Browser" "http://127.0.0.1:18081/api/v1/files/health" 60
}

start() {
  local mode=${1:-} access_mode=${2:-local} public_host lan_address
  local requested_mdns_hosts=${DEV_MDNS_HOSTS:-}
  [[ "$mode" == mock || "$mode" == pi ]] || usage
  [[ "$access_mode" == local || "$access_mode" == mobile || "$access_mode" == mobile-safari ]] || usage
  session_name=${DEV_SESSION_NAME:-tugantry-dev}
  export DEV_FRONTEND_HOST=${DEV_FRONTEND_HOST:-127.0.0.1} DEV_FRONTEND_PORT=${DEV_FRONTEND_PORT:-3000} DEV_BACKEND_PORT=${DEV_BACKEND_PORT:-8080}
  export DEV_FRONTEND_URL_HOST=127.0.0.1
  export DEV_RUNTIME_PORT=${DEV_RUNTIME_PORT:-8787} DEV_BOB_RUNTIME_PORT=${DEV_BOB_RUNTIME_PORT:-9887} DEV_FILES_PORT=${DEV_FILES_PORT:-8081} DEV_BOB_FILES_PORT=${DEV_BOB_FILES_PORT:-9181} DEV_BROWSER_PORT=${DEV_BROWSER_PORT:-8795} DEV_DREAMINA_ADAPTER_PORT=${DEV_DREAMINA_ADAPTER_PORT:-8790} DEV_OCR_ADAPTER_PORT=${DEV_OCR_ADAPTER_PORT:-8792} DEV_MEDIA_WORKER_PORT=${DEV_MEDIA_WORKER_PORT:-8793} DEV_MARKITDOWN_WORKER_PORT=${DEV_MARKITDOWN_WORKER_PORT:-8794} DEV_CHART_WORKER_PORT=${DEV_CHART_WORKER_PORT:-8802} DEV_XIAOHONGSHU_WORKER_PORT=${DEV_XIAOHONGSHU_WORKER_PORT:-8796}
  export DEV_QICHACHA_WORKER_PORT=${DEV_QICHACHA_WORKER_PORT:-8805}
  export DEV_COMPOSE_PROJECT=${DEV_COMPOSE_PROJECT:-tugantry} DEV_ECHO_FILES_ROOT="" DEV_PUBLIC_URL=${DEV_PUBLIC_URL:-http://127.0.0.1:${DEV_FRONTEND_PORT}}
  export DEV_PUBLIC_URLS=${DEV_PUBLIC_URLS:-http://alice.tugantry.local:${DEV_FRONTEND_PORT},http://bob.tugantry.local:${DEV_FRONTEND_PORT},http://127.0.0.1:${DEV_FRONTEND_PORT}}
  export DEV_FRONTEND_SCHEME=http DEV_COOKIE_SECURE=false
  export LOCAL_RUNTIME_ENGINE=${LOCAL_RUNTIME_ENGINE:-pi}
  [[ "$LOCAL_RUNTIME_ENGINE" == pi || "$LOCAL_RUNTIME_ENGINE" == codex ]] || { echo "LOCAL_RUNTIME_ENGINE must be pi or codex" >&2; exit 1; }
  if [[ -z "${DEV_PI_IMAGE:-}" ]]; then
    case "$LOCAL_RUNTIME_ENGINE" in
      codex) DEV_PI_IMAGE=tugantry/codex-runtime:local ;;
      *) DEV_PI_IMAGE=tugantry/pi-runtime:local ;;
    esac
  fi
  export DEV_PI_IMAGE DEV_BROWSER_IMAGE=${DEV_BROWSER_IMAGE:-tugantry/browser:local} DEV_DREAMINA_ADAPTER_IMAGE=${DEV_DREAMINA_ADAPTER_IMAGE:-tugantry/dreamina-adapter:local} DEV_OCR_ADAPTER_IMAGE=${DEV_OCR_ADAPTER_IMAGE:-tugantry/ocr-adapter:local} DEV_MEDIA_WORKER_IMAGE=${DEV_MEDIA_WORKER_IMAGE:-tugantry/media-worker:local} DEV_MARKITDOWN_WORKER_IMAGE=${DEV_MARKITDOWN_WORKER_IMAGE:-tugantry/markitdown-worker:local} DEV_CHART_WORKER_IMAGE=${DEV_CHART_WORKER_IMAGE:-tugantry/chart-worker:local} DEV_XIAOHONGSHU_WORKER_IMAGE=${DEV_XIAOHONGSHU_WORKER_IMAGE:-tugantry/xiaohongshu-worker:local}
  export DEV_QICHACHA_WORKER_IMAGE=${DEV_QICHACHA_WORKER_IMAGE:-tugantry/qichacha-worker:local}
  export DEV_LITELLM_MODELS=""
  if [[ "$mode" == mock ]]; then
    export DEV_LITELLM_MODELS=deepseek-flash
  fi
  unset DEV_MDNS_HOST DEV_MDNS_HOSTS DEV_LAN_ADDRESS DEV_TLS_KEY DEV_TLS_CERT DEV_TLS_CA DEV_CA_PUBLIC_DIR DEV_CA_DOWNLOAD_URL
  if [[ "$access_mode" == local ]] && command -v dns-sd >/dev/null; then
    export DEV_MDNS_HOSTS=${requested_mdns_hosts:-alice.tugantry.local,bob.tugantry.local} DEV_LAN_ADDRESS=127.0.0.1
  fi
  if [[ "$access_mode" != local ]]; then
    session_name=tugantry-mob
    if [[ "$access_mode" == mobile-safari ]]; then
      command -v dns-sd >/dev/null || { echo "dns-sd is required for Safari loopback mode" >&2; exit 1; }
      lan_address=::1
      public_host=mob.tugantry.local
    else
      lan_address=$(detect_lan_address)
      public_host=${TUGANTRY_MOBILE_HOST:-}
      if [[ -z "$public_host" ]]; then
        if command -v dns-sd >/dev/null; then public_host=mob.tugantry.local; else public_host=$lan_address; fi
      fi
    fi
    [[ "$public_host" =~ ^[A-Za-z0-9.-]+$ && "$public_host" != "127.0.0.1" ]] || {
      echo "TUGANTRY_MOBILE_HOST must be a hostname or IPv4 address reachable by the phone" >&2
      exit 1
    }
    for command in openssl python3; do command -v "$command" >/dev/null || { echo "$command is required for mobile HTTPS" >&2; exit 1; }; done
    ensure_mobile_tls "$public_host" "$lan_address"
    export DEV_FRONTEND_HOST="$lan_address" DEV_BACKEND_PORT=18080
    if [[ "$lan_address" == *:* ]]; then DEV_FRONTEND_URL_HOST="[${lan_address}]"; else DEV_FRONTEND_URL_HOST="$lan_address"; fi
    export DEV_FRONTEND_URL_HOST
    export DEV_RUNTIME_PORT=18787 DEV_FILES_PORT=18081 DEV_BROWSER_PORT=18795 DEV_DREAMINA_ADAPTER_PORT=18790 DEV_OCR_ADAPTER_PORT=18792 DEV_MEDIA_WORKER_PORT=18793 DEV_MARKITDOWN_WORKER_PORT=18794 DEV_CHART_WORKER_PORT=18802 DEV_XIAOHONGSHU_WORKER_PORT=18796
    export DEV_QICHACHA_WORKER_PORT=18805
    export DEV_COMPOSE_PROJECT="$mobile_compose_project" DEV_PUBLIC_URL="https://${public_host}:3000"
    export DEV_PUBLIC_URLS="$DEV_PUBLIC_URL"
    export DEV_FRONTEND_SCHEME=https DEV_COOKIE_SECURE=true
    export DEV_TLS_KEY="$mobile_tls_server_key" DEV_TLS_CERT="$mobile_tls_server_cert" DEV_TLS_CA="$mobile_tls_ca_cert"
    export DEV_CA_PUBLIC_DIR="$mobile_tls_public_dir"
    export DEV_CA_DOWNLOAD_URL="http://${DEV_FRONTEND_URL_HOST}:3001/$(basename "$mobile_tls_profile")"
    case "$LOCAL_RUNTIME_ENGINE" in
      codex) DEV_PI_IMAGE=tugantry/codex-runtime:mob ;;
      *) DEV_PI_IMAGE=tugantry/pi-runtime:mob ;;
    esac
    export DEV_PI_IMAGE DEV_BROWSER_IMAGE=tugantry/browser:mob DEV_DREAMINA_ADAPTER_IMAGE=tugantry/dreamina-adapter:mob DEV_OCR_ADAPTER_IMAGE=tugantry/ocr-adapter:mob DEV_MEDIA_WORKER_IMAGE=tugantry/media-worker:mob DEV_MARKITDOWN_WORKER_IMAGE=tugantry/markitdown-worker:mob DEV_CHART_WORKER_IMAGE=tugantry/chart-worker:mob DEV_XIAOHONGSHU_WORKER_IMAGE=tugantry/xiaohongshu-worker:mob
    export DEV_QICHACHA_WORKER_IMAGE=tugantry/qichacha-worker:mob
    if [[ "$mode" == mock ]]; then export DEV_ECHO_FILES_ROOT="$mobile_files_root"; fi
    if [[ "$public_host" == *.local && -x "$(command -v dns-sd 2>/dev/null)" ]]; then
      export DEV_MDNS_HOST="$public_host" DEV_LAN_ADDRESS="$lan_address"
    fi
  fi
  for command in go node npm curl tmux; do command -v "$command" >/dev/null || { echo "$command is required" >&2; exit 1; }; done
  mkdir -p "$state_dir"
  mkdir -p "$root/.local-pvc/backend"
  stop_processes
  stop_tmux
  printf '%s\n' "$session_name" >"$session_name_file"
  printf '%s\n' "$DEV_COMPOSE_PROJECT" >"$compose_project_file"
  printf '%s\n' "$access_mode" >"$access_mode_file"
  printf '%s\n' "$mode" >"$runtime_mode_file"
  if [[ "$access_mode" == local ]]; then
    :
  elif [[ "$mode" == mock ]]; then
    docker compose -p "$mobile_compose_project" -f "$root/docker-compose.pi.yml" down --remove-orphans >/dev/null 2>&1 || true
    start_mobile_file_browser
  else
    docker container rm --force "$mobile_file_browser_container" >/dev/null 2>&1 || true
  fi

  if [[ "$mode" == pi ]]; then
    command -v docker >/dev/null || { echo "docker is required for Pi mode" >&2; exit 1; }
    [[ -f "$local_env_file" ]] || { echo "copy .env.example to .env or set TUGANTRY_ENV_FILE first" >&2; exit 1; }
    local bridge_token model_provider model_id model_api_key local_resource_key local_primary_runtime_resource_key local_bob_runtime_resource_key litellm_models
    model_provider=$(env_value LOCAL_MODEL_PROVIDER)
    model_provider=${model_provider:-deepseek}
    model_id=$(env_value LOCAL_MODEL_ID)
    if [[ -z "$model_id" ]]; then
      model_id=deepseek-flash
    fi
    if [[ "$LOCAL_RUNTIME_ENGINE" == codex ]]; then
      model_provider=litellm
      litellm_models=$(env_value LOCAL_LITELLM_MODELS)
      [[ ",${litellm_models// /}," == *",$model_id,"* ]] || { echo "LOCAL_MODEL_ID is not in LOCAL_LITELLM_MODELS" >&2; exit 1; }
      model_api_key=""
      export LOCAL_PI_LITELLM_API_KEY=""
      export LOCAL_CODEX_LITELLM_API_KEY
      LOCAL_CODEX_LITELLM_API_KEY=$(env_value LITELLM_CODEX_API_KEY)
      [[ -n "$LOCAL_CODEX_LITELLM_API_KEY" ]] || { echo "LITELLM_CODEX_API_KEY is required by Codex" >&2; exit 1; }
    else
      case "$model_provider/$model_id" in
        deepseek/*) model_api_key=$(env_value DEEPSEEK_API_KEY) ;;
        anthropic/*) model_api_key=$(env_value ANTHROPIC_API_KEY) ;;
        litellm/*|openai-compatible/*)
          litellm_models=$(env_value LOCAL_LITELLM_MODELS)
          [[ ",${litellm_models// /}," == *",$model_id,"* ]] || { echo "LOCAL_MODEL_ID is not in LOCAL_LITELLM_MODELS" >&2; exit 1; }
          model_api_key=$(env_value LITELLM_API_KEY)
          ;;
        *) echo "unsupported LOCAL_MODEL_PROVIDER/LOCAL_MODEL_ID: $model_provider/$model_id" >&2; exit 1 ;;
      esac
      [[ -n "$model_api_key" ]] || { echo "model API key is missing in the local env file for $model_provider" >&2; exit 1; }
      export LOCAL_PI_LITELLM_API_KEY
      LOCAL_PI_LITELLM_API_KEY=$(env_value LITELLM_API_KEY)
      export LOCAL_CODEX_LITELLM_API_KEY=""
    fi
    export LOCAL_MODEL_PROVIDER="$model_provider" LOCAL_MODEL_ID="$model_id" LOCAL_MODEL_API_KEY="$model_api_key"
    bridge_token=$(env_value LOCAL_BRIDGE_TOKEN)
    [[ "$bridge_token" =~ ^[A-Za-z0-9._-]{32,}$ ]] || { echo "LOCAL_BRIDGE_TOKEN must contain at least 32 safe characters" >&2; exit 1; }
    export LOCAL_QICHACHA_API_KEY_FILE
    LOCAL_QICHACHA_API_KEY_FILE=$(env_value LOCAL_QICHACHA_API_KEY_FILE)
    LOCAL_QICHACHA_API_KEY_FILE=${LOCAL_QICHACHA_API_KEY_FILE:-$HOME/secure/qichacha/api.key}
    LOCAL_QICHACHA_API_KEY_FILE=${LOCAL_QICHACHA_API_KEY_FILE/#\~/$HOME}
    if [[ ! -f "$LOCAL_QICHACHA_API_KEY_FILE" ]]; then
      install -d -m 700 "$root/.local-secrets/runtime-auth/qichacha"
      LOCAL_QICHACHA_API_KEY_FILE="$root/.local-secrets/runtime-auth/qichacha/api-key"
      : >"$LOCAL_QICHACHA_API_KEY_FILE"
      chmod 600 "$LOCAL_QICHACHA_API_KEY_FILE"
      echo "LOCAL_QICHACHA_API_KEY_FILE not found; using empty placeholder (Qichacha skill will stay unconfigured)" >&2
    fi
    LOCAL_ZHIHU_ACCESS_SECRET_FILE=$(env_value LOCAL_ZHIHU_ACCESS_SECRET_FILE)
    LOCAL_ZHIHU_ACCESS_SECRET_FILE=${LOCAL_ZHIHU_ACCESS_SECRET_FILE:-$HOME/secure/zhihu/api.key}
    LOCAL_ZHIHU_ACCESS_SECRET_FILE=${LOCAL_ZHIHU_ACCESS_SECRET_FILE/#\~/$HOME}
    LOCAL_MINIMAX_API_KEY_FILE=$(env_value LOCAL_MINIMAX_API_KEY_FILE)
    LOCAL_MINIMAX_API_KEY_FILE=${LOCAL_MINIMAX_API_KEY_FILE:-$root/.local-secrets/runtime-auth/minimax/api-key}
    LOCAL_MINIMAX_API_KEY_FILE=${LOCAL_MINIMAX_API_KEY_FILE/#\~/$HOME}
    local_resource_key=$(node -e 'const {createHash}=require("node:crypto"); process.stdout.write(createHash("sha256").update("dev\0local-developer").digest().subarray(0,18).toString("base64url"))')
    local_primary_runtime_resource_key=$(node -e 'const {createHash}=require("node:crypto"); process.stdout.write(createHash("sha256").update("dev\0alice").digest().subarray(0,18).toString("base64url"))')
    local_bob_runtime_resource_key=$(node -e 'const {createHash}=require("node:crypto"); process.stdout.write(createHash("sha256").update("dev\0bob").digest().subarray(0,18).toString("base64url"))')
    export LOCAL_RESOURCE_KEY="$local_resource_key" LOCAL_RUNTIME_RESOURCE_KEY="*" LOCAL_PRIMARY_RUNTIME_RESOURCE_KEY="$local_primary_runtime_resource_key"
    export LOCAL_ALICE_RESOURCE_KEY="$local_primary_runtime_resource_key" LOCAL_BOB_RESOURCE_KEY="$local_bob_runtime_resource_key"
    chmod 600 "$local_env_file"
    install -d -m 700 "$root/.local-secrets/runtime-auth/dreamina"
    install -d -m 700 "$root/.local-secrets/runtime-auth/dws/config" "$root/.local-secrets/runtime-auth/dws/keychain"
    install -d -m 700 "$root/.local-secrets/runtime-auth/gitea"
    if [[ "${DEV_RUNTIME_TOPOLOGY:-single}" == dual ]]; then
      install -d -m 700 "$root/.local-secrets/runtime-auth/alice/dreamina" "$root/.local-secrets/runtime-auth/alice/gitea"
      install -d -m 700 "$root/.local-secrets/runtime-auth/alice/dws/config" "$root/.local-secrets/runtime-auth/alice/dws/keychain"
      install -d -m 700 "$root/.local-secrets/runtime-auth/bob/dreamina" "$root/.local-secrets/runtime-auth/bob/gitea"
      install -d -m 700 "$root/.local-secrets/runtime-auth/bob/dws/config" "$root/.local-secrets/runtime-auth/bob/dws/keychain"
    fi
    find "$root/.local-secrets/runtime-auth/dreamina" -type f -exec chmod 600 {} +
    find "$root/.local-secrets/runtime-auth/dws" -type f -exec chmod 600 {} +
    find "$root/.local-secrets/runtime-auth" -path '*/gitea/*' -type f -exec chmod 600 {} +
    export RUNTIME_HOST_PORT="$DEV_RUNTIME_PORT" FILE_BROWSER_HOST_PORT="$DEV_FILES_PORT"
    export BOB_RUNTIME_HOST_PORT="$DEV_BOB_RUNTIME_PORT" BOB_FILE_BROWSER_HOST_PORT="$DEV_BOB_FILES_PORT"
    export BROWSER_HOST_PORT="$DEV_BROWSER_PORT" DREAMINA_ADAPTER_HOST_PORT="$DEV_DREAMINA_ADAPTER_PORT" OCR_ADAPTER_HOST_PORT="$DEV_OCR_ADAPTER_PORT" MEDIA_WORKER_HOST_PORT="$DEV_MEDIA_WORKER_PORT" MARKITDOWN_WORKER_HOST_PORT="$DEV_MARKITDOWN_WORKER_PORT" CHART_WORKER_HOST_PORT="$DEV_CHART_WORKER_PORT" XIAOHONGSHU_WORKER_HOST_PORT="$DEV_XIAOHONGSHU_WORKER_PORT"
    export QICHACHA_WORKER_HOST_PORT="$DEV_QICHACHA_WORKER_PORT"
    export LOCAL_BACKEND_PORT="$DEV_BACKEND_PORT"
    export PI_RUNTIME_LOCAL_IMAGE="$DEV_PI_IMAGE" BROWSER_LOCAL_IMAGE="$DEV_BROWSER_IMAGE" DREAMINA_ADAPTER_LOCAL_IMAGE="$DEV_DREAMINA_ADAPTER_IMAGE" OCR_ADAPTER_LOCAL_IMAGE="$DEV_OCR_ADAPTER_IMAGE" MEDIA_WORKER_LOCAL_IMAGE="$DEV_MEDIA_WORKER_IMAGE" MARKITDOWN_WORKER_LOCAL_IMAGE="$DEV_MARKITDOWN_WORKER_IMAGE" CHART_WORKER_LOCAL_IMAGE="$DEV_CHART_WORKER_IMAGE" XIAOHONGSHU_WORKER_LOCAL_IMAGE="$DEV_XIAOHONGSHU_WORKER_IMAGE"
    export QICHACHA_WORKER_LOCAL_IMAGE="$DEV_QICHACHA_WORKER_IMAGE"
    docker compose --env-file "$local_env_file" -p "$DEV_COMPOSE_PROJECT" -f "$compose_file" up --build -d
    wait_url "Pi Runtime" "http://127.0.0.1:${DEV_RUNTIME_PORT}/readyz" 60
    wait_url "Browser Worker" "http://127.0.0.1:${DEV_BROWSER_PORT}/readyz" 60
    wait_url "Dreamina Adapter" "http://127.0.0.1:${DEV_DREAMINA_ADAPTER_PORT}/healthz" 60
    wait_url "Tencent OCR Adapter" "http://127.0.0.1:${DEV_OCR_ADAPTER_PORT}/healthz" 60
    wait_url "Media Worker" "http://127.0.0.1:${DEV_MEDIA_WORKER_PORT}/healthz" 60
    wait_url "MarkItDown Worker" "http://127.0.0.1:${DEV_MARKITDOWN_WORKER_PORT}/healthz" 120
    wait_url "Chart Worker" "http://127.0.0.1:${DEV_CHART_WORKER_PORT}/healthz" 120
    wait_url "Xiaohongshu Worker" "http://127.0.0.1:${DEV_XIAOHONGSHU_WORKER_PORT}/healthz" 120
    wait_url "Qichacha Worker" "http://127.0.0.1:${DEV_QICHACHA_WORKER_PORT}/healthz" 120
    wait_url "File Browser" "http://127.0.0.1:${DEV_FILES_PORT}/api/v1/files/health" 60
    if [[ "${DEV_RUNTIME_TOPOLOGY:-single}" == dual ]]; then
      wait_url "Bob Runtime" "http://127.0.0.1:${DEV_BOB_RUNTIME_PORT}/readyz" 60
      wait_url "Bob File Browser" "http://127.0.0.1:${DEV_BOB_FILES_PORT}/api/v1/files/health" 60
    fi
  else
    if [[ "$access_mode" == local ]]; then
      LOCAL_ALICE_RESOURCE_KEY=unused LOCAL_BOB_RESOURCE_KEY=unused docker compose -p "$DEV_COMPOSE_PROJECT" -f "$compose_file" down --remove-orphans >/dev/null 2>&1 || true
    fi
  fi

  ensure_frontend_deps
  : >"$backend_log"
  : >"$frontend_log"
  : >"$mdns_log"
  : >"$mobile_ca_log"
  tmux new-session -d -s "$session_name" -n app \
    -e "DEV_BACKEND_PORT=$DEV_BACKEND_PORT" \
    -e "DEV_FRONTEND_HOST=$DEV_FRONTEND_HOST" \
    -e "DEV_FRONTEND_PORT=$DEV_FRONTEND_PORT" \
    -e "DEV_RUNTIME_PORT=$DEV_RUNTIME_PORT" \
    -e "DEV_BOB_RUNTIME_PORT=$DEV_BOB_RUNTIME_PORT" \
    -e "DEV_FILES_PORT=$DEV_FILES_PORT" \
    -e "DEV_BOB_FILES_PORT=$DEV_BOB_FILES_PORT" \
    -e "DEV_BROWSER_PORT=$DEV_BROWSER_PORT" \
    -e "DEV_ECHO_FILES_ROOT=$DEV_ECHO_FILES_ROOT" \
    -e "DEV_PUBLIC_URL=$DEV_PUBLIC_URL" \
    -e "DEV_PUBLIC_URLS=$DEV_PUBLIC_URLS" \
    -e "DEV_FRONTEND_SCHEME=$DEV_FRONTEND_SCHEME" \
    -e "DEV_COOKIE_SECURE=$DEV_COOKIE_SECURE" \
    -e "DEV_TLS_KEY=${DEV_TLS_KEY:-}" \
    -e "DEV_TLS_CERT=${DEV_TLS_CERT:-}" \
    -e "DEV_TLS_CA=${DEV_TLS_CA:-}" \
    -e "DEV_CA_PUBLIC_DIR=${DEV_CA_PUBLIC_DIR:-}" \
    -e "DEV_LITELLM_MODELS=$DEV_LITELLM_MODELS" \
    -e "DEV_MDNS_HOST=${DEV_MDNS_HOST:-}" \
    -e "DEV_MDNS_HOSTS=${DEV_MDNS_HOSTS:-}" \
    -e "DEV_LAN_ADDRESS=${DEV_LAN_ADDRESS:-}" \
    -e "DEV_RUNTIME_TOPOLOGY=${DEV_RUNTIME_TOPOLOGY:-single}" \
    -e "TUGANTRY_ENV_FILE=$local_env_file" \
    "$root/scripts/dev-local.sh serve-backend $mode"
  tmux split-window -h -t "$session_name:app" "$root/scripts/dev-local.sh serve-frontend"
  if [[ "$access_mode" != local ]]; then
    tmux split-window -v -t "$session_name:app" "$root/scripts/dev-local.sh serve-mobile-ca"
  fi
  if [[ -n "${DEV_MDNS_HOST:-}${DEV_MDNS_HOSTS:-}" ]]; then
    tmux split-window -v -t "$session_name:app" "$root/scripts/dev-local.sh serve-mdns"
    tmux select-layout -t "$session_name:app" tiled >/dev/null
  else
    tmux select-layout -t "$session_name:app" even-horizontal >/dev/null
  fi
  if ! wait_url "Backend" "http://127.0.0.1:${DEV_BACKEND_PORT}/readyz" 60; then
    tail -n 80 "$backend_log" >&2
    stop_tmux
    exit 1
  fi

  if ! wait_url "Frontend" "${DEV_FRONTEND_SCHEME}://${DEV_FRONTEND_URL_HOST}:${DEV_FRONTEND_PORT}/" 60; then
    tail -n 80 "$frontend_log" >&2
    stop_tmux
    exit 1
  fi

  printf '%s\n' "$DEV_PUBLIC_URL" >"$access_url_file"
  printf 'TuGantry local mode=%s access=%s ready in tmux session %s\nFrontend: %s\nBackend:  http://127.0.0.1:%s (loopback only)\nLogs:     make dev-logs (detach with Ctrl+B D)\n' "$mode" "$access_mode" "$session_name" "$DEV_PUBLIC_URL" "$DEV_BACKEND_PORT"
  if [[ -n "${DEV_MDNS_HOST:-}${DEV_MDNS_HOSTS:-}" ]]; then printf 'Bonjour:   %s%s -> %s\n' "${DEV_MDNS_HOST:-}" "${DEV_MDNS_HOSTS:-}" "$DEV_LAN_ADDRESS"; fi
  if [[ "$access_mode" == local ]]; then
    printf 'Alice:     %s\nAliases:   %s\n' "$DEV_PUBLIC_URL" "$DEV_PUBLIC_URLS"
  elif [[ "$access_mode" == mobile ]]; then
    printf 'iPhone CA: %s (install once, then enable full trust in Certificate Trust Settings)\n' "$DEV_CA_DOWNLOAD_URL"
    printf 'Security:  development login and CA download are reachable on the current LAN; stop them with make dev-down when finished\n'
  elif [[ "$access_mode" == mobile-safari ]]; then
    printf 'Safari CA: %s (import the root certificate into the login keychain once)\n' "$mobile_tls_download_cert"
    printf 'Security:  mobile development services are bound to the local loopback interface only\n'
  fi
  if [[ "$mode" == pi ]]; then printf 'Runtime:  http://127.0.0.1:%s (independent Docker volume)\n' "$DEV_RUNTIME_PORT"; fi
}

serve_backend() {
  local mode=${1:-} runtime_mode=echo bridge_token="" asr_provider alice_resource_key bob_resource_key
  [[ "$mode" == mock || "$mode" == pi ]] || usage
  if [[ "$mode" == pi ]]; then
    runtime_mode=bridge
    bridge_token=$(env_value LOCAL_BRIDGE_TOKEN)
    export DREAMINA_ADAPTER_URL="http://127.0.0.1:${DEV_DREAMINA_ADAPTER_PORT:-8790}"
    export DREAMINA_ADAPTER_TOKEN="$bridge_token"
    export BROWSER_WORKER_URL="http://127.0.0.1:${DEV_BROWSER_PORT:-8795}/v1/execute"
    export BROWSER_WORKER_TOKEN="$bridge_token"
    export OCR_ADAPTER_URL="http://127.0.0.1:${DEV_OCR_ADAPTER_PORT:-8792}"
    export OCR_ADAPTER_TOKEN="$bridge_token"
    export MEDIA_WORKER_URL="http://127.0.0.1:${DEV_MEDIA_WORKER_PORT:-8793}"
    export MEDIA_WORKER_TOKEN="$bridge_token"
    export MARKITDOWN_WORKER_URL="http://127.0.0.1:${DEV_MARKITDOWN_WORKER_PORT:-8794}"
    export MARKITDOWN_WORKER_TOKEN="$bridge_token"
    export CHART_WORKER_URL="http://127.0.0.1:${DEV_CHART_WORKER_PORT:-8802}"
    export CHART_WORKER_TOKEN="$bridge_token"
    export XIAOHONGSHU_WORKER_URL="http://127.0.0.1:${DEV_XIAOHONGSHU_WORKER_PORT:-8796}"
    export XIAOHONGSHU_WORKER_TOKEN="$bridge_token"
    export MINIMAX_CREDENTIAL_VERSION=local
    if [[ -f "${LOCAL_MINIMAX_API_KEY_FILE:-}" ]]; then
      export MINIMAX_API_KEY_FILE="$LOCAL_MINIMAX_API_KEY_FILE"
    fi
    if [[ -f "${LOCAL_ZHIHU_ACCESS_SECRET_FILE:-}" ]]; then
      export ZHIHU_ACCESS_SECRET_FILE="$LOCAL_ZHIHU_ACCESS_SECRET_FILE"
    fi
    export QICHACHA_WORKER_URL="http://127.0.0.1:${DEV_QICHACHA_WORKER_PORT:-8805}"
    export QICHACHA_WORKER_TOKEN="$bridge_token"
    export TENCENT_WEB_SEARCH_API_KEY_FILE="$(env_value LOCAL_TENCENT_WEB_SEARCH_API_KEY_FILE)"
    TENCENT_WEB_SEARCH_API_KEY_FILE=${TENCENT_WEB_SEARCH_API_KEY_FILE/#\~/$HOME}
    export LITELLM_BASE_URL="$(env_value LOCAL_LITELLM_BASE_URL)"
    export LITELLM_MODELS="$(env_value LOCAL_LITELLM_MODELS)"
  else
    export LITELLM_MODELS="${DEV_LITELLM_MODELS:-deepseek-flash}"
  fi
  export COMPANY_DEFAULT_MODEL="$(env_value COMPANY_DEFAULT_MODEL)"
  export GOAL_EVALUATION_MODEL="$(env_value GOAL_EVALUATION_MODEL)"
  cd "$root/backend"
  export APP_ENV=local AUTH_MODE=dev DEV_PRINCIPAL=local-developer RUNTIME_MODE="$runtime_mode"
  export DEV_ALICE_DOMAIN_USERNAME="$(env_value DEV_ALICE_DOMAIN_USERNAME)"
  export DEV_ALICE_EMAIL="$(env_value DEV_ALICE_EMAIL)"
  export DEV_BOB_DOMAIN_USERNAME="$(env_value DEV_BOB_DOMAIN_USERNAME)"
  export DEV_BOB_EMAIL="$(env_value DEV_BOB_EMAIL)"
  export RUNTIME_BRIDGE_URL="http://127.0.0.1:${DEV_RUNTIME_PORT:-8787}" RUNTIME_BRIDGE_TOKEN="$bridge_token"
  export RUNTIME_FILES_URL="http://127.0.0.1:${DEV_FILES_PORT:-8081}"
  if [[ "$mode" == pi && "${DEV_RUNTIME_TOPOLOGY:-single}" == dual ]]; then
    export DEV_PRINCIPAL=alice
    alice_resource_key=$(node -e 'const {createHash}=require("node:crypto"); process.stdout.write(createHash("sha256").update("dev\0alice").digest().subarray(0,18).toString("base64url"))')
    bob_resource_key=$(node -e 'const {createHash}=require("node:crypto"); process.stdout.write(createHash("sha256").update("dev\0bob").digest().subarray(0,18).toString("base64url"))')
    export RUNTIME_BRIDGE_ROUTES="{\"$alice_resource_key\":{\"bridge\":\"http://127.0.0.1:${DEV_RUNTIME_PORT}\",\"files\":\"http://127.0.0.1:${DEV_FILES_PORT}\",\"giteaCredentialFile\":\"$root/.local-secrets/runtime-auth/alice/gitea/credential.json\"},\"$bob_resource_key\":{\"bridge\":\"http://127.0.0.1:${DEV_BOB_RUNTIME_PORT}\",\"files\":\"http://127.0.0.1:${DEV_BOB_FILES_PORT}\",\"giteaCredentialFile\":\"$root/.local-secrets/runtime-auth/bob/gitea/credential.json\"}}"
  fi
  export ECHO_FILES_ROOT="${DEV_ECHO_FILES_ROOT:-}"
  export LISTEN_ADDR="127.0.0.1:${DEV_BACKEND_PORT:-8080}" PUBLIC_URL="${DEV_PUBLIC_URL:-http://127.0.0.1:3000}" FRONTEND_URL="${DEV_PUBLIC_URL:-http://127.0.0.1:3000}" COOKIE_SECURE="${DEV_COOKIE_SECURE:-false}"
  asr_provider=$(env_value ASR_PROVIDER)
  export ASR_PROVIDER="${asr_provider:-disabled}"
  export TENCENT_ASR_APPID="$(env_value TENCENT_ASR_APPID)"
  export TENCENT_ASR_SECRET_ID="$(env_value TENCENT_ASR_SECRET_ID)"
  export TENCENT_ASR_SECRET_KEY="$(env_value TENCENT_ASR_SECRET_KEY)"
  export TENCENT_ASR_ENGINE_MODEL_TYPE="$(env_value TENCENT_ASR_ENGINE_MODEL_TYPE)"
  export ASR_TIMEOUT="$(env_value ASR_TIMEOUT)"
  export ASR_MAX_DURATION="$(env_value ASR_MAX_DURATION)"
  export VIDEO_ASR_PROVIDER="$(env_value VIDEO_ASR_PROVIDER)"
  export VOLC_ASR_API_KEY="$(env_value VOLC_ASR_API_KEY)"
  export DINGTALK_BOT_CLIENT_ID="$(env_value DINGTALK_BOT_CLIENT_ID)"
  export DINGTALK_BOT_CLIENT_SECRET="$(env_value DINGTALK_BOT_CLIENT_SECRET)"
  export DINGTALK_BOT_CARD_TEMPLATE_ID="$(env_value DINGTALK_BOT_CARD_TEMPLATE_ID)"
  export DINGTALK_WORKER_TOKEN="$(env_value DINGTALK_WORKER_TOKEN)"
  export WECOM_WORKER_URL="$(env_value WECOM_WORKER_URL)"
  export WECOM_WORKER_TOKEN="$(env_value WECOM_WORKER_TOKEN)"
  session_secret=$(env_value SESSION_SECRET)
  if [[ -n "$session_secret" ]]; then export SESSION_SECRET="$session_secret"; fi
  export ALLOWED_ORIGINS="${DEV_PUBLIC_URLS:-${DEV_PUBLIC_URL:-http://127.0.0.1:3000}}"
  export DATABASE_PATH="$root/.local-pvc/backend/tugantry.db"
  if [[ "$mode" == pi && "${DEV_RUNTIME_TOPOLOGY:-single}" != dual ]]; then export LOCAL_GITEA_CREDENTIAL_FILE="$root/.local-secrets/runtime-auth/gitea/credential.json"; fi
  exec > >(tee -a "$backend_log") 2>&1
  exec go run ./cmd/tugantry
}

serve_frontend() {
  cd "$root/frontend"
  export BACKEND_URL="http://127.0.0.1:${DEV_BACKEND_PORT:-8080}"
  exec > >(tee -a "$frontend_log") 2>&1
  if [[ "${DEV_FRONTEND_SCHEME:-http}" == "https" ]]; then
    [[ -s "${DEV_TLS_KEY:-}" && -s "${DEV_TLS_CERT:-}" && -s "${DEV_TLS_CA:-}" ]] || {
      echo "mobile HTTPS certificate files are missing" >&2
      exit 1
    }
    exec npm run dev -- \
      --hostname "${DEV_FRONTEND_HOST:-127.0.0.1}" \
      --port "${DEV_FRONTEND_PORT:-3000}" \
      --experimental-https \
      --experimental-https-key "$DEV_TLS_KEY" \
      --experimental-https-cert "$DEV_TLS_CERT" \
      --experimental-https-ca "$DEV_TLS_CA"
  fi
  exec npm run dev -- --hostname "${DEV_FRONTEND_HOST:-127.0.0.1}" --port "${DEV_FRONTEND_PORT:-3000}"
}

serve_mobile_ca() {
  [[ -d "${DEV_CA_PUBLIC_DIR:-}" ]] || usage
  exec > >(tee -a "$mobile_ca_log") 2>&1
  exec python3 "$root/scripts/serve-mobile-ca.py" "${DEV_FRONTEND_HOST:?}" 3001 "$DEV_CA_PUBLIC_DIR"
}

serve_mdns() {
  [[ -n "${DEV_MDNS_HOST:-}${DEV_MDNS_HOSTS:-}" && -n "${DEV_LAN_ADDRESS:-}" ]] || usage
  exec > >(tee -a "$mdns_log") 2>&1
  if [[ -n "${DEV_MDNS_HOSTS:-}" ]]; then
    trap 'kill $(jobs -p) 2>/dev/null || true' EXIT INT TERM
    IFS=',' read -ra hosts <<<"$DEV_MDNS_HOSTS"
    for host in "${hosts[@]}"; do
      dns-sd -P "TuGantry-${host%%.*}" "_${DEV_FRONTEND_SCHEME:-http}._tcp" local "${DEV_FRONTEND_PORT:-3000}" "$host" "$DEV_LAN_ADDRESS" path=/ &
    done
    wait
  else
    exec dns-sd -P TuGantry-Mobile "_${DEV_FRONTEND_SCHEME:-http}._tcp" local "${DEV_FRONTEND_PORT:-3000}" "$DEV_MDNS_HOST" "$DEV_LAN_ADDRESS" path=/
  fi
}

stop_all() {
  local access_mode=local runtime_mode=mock compose_project=${DEV_COMPOSE_PROJECT:-tugantry}
  if [[ -f "$access_mode_file" ]]; then access_mode=$(cat "$access_mode_file"); fi
  if [[ -f "$runtime_mode_file" ]]; then runtime_mode=$(cat "$runtime_mode_file"); fi
  if [[ -z "${DEV_COMPOSE_PROJECT:-}" && -f "$compose_project_file" ]]; then compose_project=$(cat "$compose_project_file"); fi
  stop_tmux
  stop_processes
  rm -f "$access_url_file"
  if [[ "$access_mode" == local ]]; then
    docker compose -p "$compose_project" -f "$compose_file" down --remove-orphans >/dev/null 2>&1 || true
  elif [[ "$runtime_mode" == pi ]]; then
    docker compose -p "$mobile_compose_project" -f "$root/docker-compose.pi.yml" down --remove-orphans >/dev/null 2>&1 || true
  else
    docker container rm --force "$mobile_file_browser_container" >/dev/null 2>&1 || true
  fi
}

clean_all() {
  local access_mode=local compose_project=${DEV_COMPOSE_PROJECT:-tugantry}
  if [[ -f "$access_mode_file" ]]; then access_mode=$(cat "$access_mode_file"); fi
  if [[ -z "${DEV_COMPOSE_PROJECT:-}" && -f "$compose_project_file" ]]; then compose_project=$(cat "$compose_project_file"); fi
  stop_all
  if [[ "$access_mode" != local ]]; then
    docker compose -p "$mobile_compose_project" -f "$root/docker-compose.pi.yml" down --volumes --remove-orphans
  else
    DEEPSEEK_API_KEY=unused LOCAL_ALICE_RESOURCE_KEY=unused LOCAL_BOB_RESOURCE_KEY=unused docker compose -p "$compose_project" -f "$compose_file" down --volumes --remove-orphans
  fi
}

status() {
  local access_mode=local runtime_mode=mock compose_project=${DEV_COMPOSE_PROJECT:-tugantry}
  if [[ -f "$access_mode_file" ]]; then access_mode=$(cat "$access_mode_file"); fi
  if [[ -f "$runtime_mode_file" ]]; then runtime_mode=$(cat "$runtime_mode_file"); fi
  if [[ -z "${DEV_COMPOSE_PROJECT:-}" && -f "$compose_project_file" ]]; then compose_project=$(cat "$compose_project_file"); fi
  if tmux has-session -t "=$session_name" 2>/dev/null; then
    echo "Local processes: running in tmux session $session_name"
    tmux list-panes -t "$session_name:app" -F '  pane #{pane_index}: #{pane_current_command} (dead=#{pane_dead})'
  else
    echo "Local processes: stopped"
  fi
  if [[ -f "$access_url_file" ]]; then echo "Frontend: $(cat "$access_url_file")"; fi
  if [[ "$access_mode" != local ]]; then
    if [[ "$runtime_mode" == pi ]]; then
      echo "Runtime: independent mobile Pi/Codex mode (PC development containers are untouched)"
      docker compose -p "$mobile_compose_project" -f "$root/docker-compose.pi.yml" ps --format 'table {{.Service}}\t{{.Status}}\t{{.Ports}}'
    else
      echo "Runtime: mobile Mock mode (PC development containers are untouched)"
      if docker inspect "$mobile_file_browser_container" >/dev/null 2>&1; then
        echo "File Browser: $(docker inspect --format '{{.State.Status}}' "$mobile_file_browser_container") on 127.0.0.1:18081"
      else
        echo "File Browser: stopped"
      fi
    fi
    return
  fi
  echo "Compose project: $compose_project"
  docker ps -a --filter "label=com.docker.compose.project=$compose_project" --format '  {{.Names}}: {{.Status}}'
}

case ${1:-} in
  start) start "${2:-}" "${3:-local}" ;;
  serve-backend) serve_backend "${2:-}" ;;
  serve-frontend) serve_frontend ;;
  serve-mobile-ca) serve_mobile_ca ;;
  serve-mdns) serve_mdns ;;
  stop)
    stop_all
    echo "TuGantry local environment stopped"
    ;;
  clean)
    clean_all
    echo "TuGantry local environment and runtime volume cleaned"
    ;;
  status) status ;;
  logs)
    tmux has-session -t "=$session_name" 2>/dev/null || { echo "tmux session $session_name is not running" >&2; exit 1; }
    if [[ -n "${TMUX:-}" ]]; then
      exec tmux switch-client -t "$session_name"
    fi
    exec tmux attach-session -t "=$session_name"
    ;;
  *) usage ;;
esac
