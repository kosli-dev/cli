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

# The server image is amd64 only. docker-compose.yml reads this too.
export KOSLI_SERVER_PLATFORM="${KOSLI_SERVER_PLATFORM:-linux/amd64}"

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

    docker compose down || true

    # The services that do not use the server image. Creating them pulls or
    # builds their images, which overlaps with the pull of the server image.
    docker compose create registry minio mongo-cli-1 &
    local -r create_pid=$!

    if [[ "$KOSLI_SERVER_IMAGE" == *"@sha256:"* ]]; then
        ./bin/docker_login_aws.sh staging
        docker pull --platform "${KOSLI_SERVER_PLATFORM}" "${KOSLI_SERVER_IMAGE}" || true
    else
        echo "local image — skipping AWS login and pull"
    fi

    OAUTH_SIGNING_KEY="$(docker run --rm -i --platform "${KOSLI_SERVER_PLATFORM}" --entrypoint python "${KOSLI_SERVER_IMAGE}" - \
        < server-scripts/generate_oauth_signing_key.py)"
    export OAUTH_SIGNING_KEY
    wait "${create_pid}"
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
