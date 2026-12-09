#!/bin/bash
set -euo pipefail

# Validate KOSLI_SERVER_IMAGE
if [[ -z "${KOSLI_SERVER_IMAGE:-}" ]] || [[ "$KOSLI_SERVER_IMAGE" == *"Error"* ]]; then
    echo "❌ Invalid or missing KOSLI_SERVER_IMAGE"
    exit 1
fi

if [[ "$KOSLI_SERVER_IMAGE" == *$'\n'* ]]; then
    echo "❌ KOSLI_SERVER_IMAGE holds more than one image reference:"
    printf '%s\n' "$KOSLI_SERVER_IMAGE" | sed 's/^/    /'
    echo "   Expected exactly one. See hack/get-server-image.sh."
    exit 1
fi

force_restart="${1:-}"
container_name=cli_kosli_server

check_success()
{
    if [ $? -eq 0 ]; then
        echo -e "completed \xE2\x9C\x94"
    else
        echo -e "failed \xE2\x9D\x8C"
        exit 52
    fi
}

restart_server() 
{
    echo restarting server ...

    if [[ "$KOSLI_SERVER_IMAGE" == *"@sha256:"* ]]; then
        ./bin/docker_login_aws.sh staging
        docker pull "${KOSLI_SERVER_IMAGE}" || true
    else
        echo "local image — skipping AWS login and pull"
    fi
    # Generated with the server image's own joserfc, so the key is in the form it parses.
    OAUTH_SIGNING_KEY="$(docker run --rm "${KOSLI_SERVER_IMAGE}" python -c '
import json
from joserfc.jwk import RSAKey
key = RSAKey.generate_key(2048, {"alg": "RS256", "use": "sig"}, private=True, auto_kid=True)
print(json.dumps({"keys": [key.as_dict(private=True)]}))')"
    export OAUTH_SIGNING_KEY
    docker compose down || true
    echo -e "\033[38;5;208musing server image\033[0m ${KOSLI_SERVER_IMAGE}"
    docker compose up -d
    ./mongo/ip_wait.sh localhost:9010/health
    ./mongo/ip_wait.sh localhost:8001/ready
    check_success
}


if [ ! -z "$force_restart" ]; then
    restart_server
elif [ "$( docker container inspect -f '{{.State.Status}}' $container_name )" == "running" ]; then
    echo reseting DB on running server ...
    docker exec $container_name /app/test/clean_database.py 
    check_success
else
    restart_server
fi

echo creating test users on server ...
docker exec $container_name /app/test/create_standalone_test_users.py
check_success
