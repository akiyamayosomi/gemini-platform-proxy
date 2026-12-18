#!/bin/sh
set -eu

: "${GPP_CONFIG:=/app/config/config.json}"
: "${GPP_API_KEYS:=/app/config/api_keys.txt}"
: "${GPP_MODELS:=/app/config/models.json}"

mkdir -p "$(dirname "$GPP_CONFIG")" "$(dirname "$GPP_API_KEYS")" "$(dirname "$GPP_MODELS")"

if [ ! -f "$GPP_CONFIG" ]; then
    echo "[Entrypoint] Initializing default config.json..."
    cp /app/config.example.json "$GPP_CONFIG"
    chmod 600 "$GPP_CONFIG"
fi

if [ ! -f "$GPP_API_KEYS" ]; then
    echo "[Entrypoint] Initializing default api_keys.txt..."
    cp /app/api_keys.example.txt "$GPP_API_KEYS"
    chmod 600 "$GPP_API_KEYS"
fi

if [ ! -f "$GPP_MODELS" ]; then
    echo "[Entrypoint] Initializing default models.json..."
    cp /app/models.json "$GPP_MODELS"
fi

exec /app/gemini-platform-proxy "$@"
