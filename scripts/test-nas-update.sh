#!/usr/bin/env bash
# Tests scripts/nas-update.sh with real containers: the switch between the Python and the Go backend, updates that go
# wrong, and nights without news. Each case looks at the running image, the people in the database and the exit code.
#   scripts/test-nas-update.sh [case...]      (default: all; the names are at the end of this file)
# PYTHON_IMAGE, GO_IMAGE: backend images to use instead of building them; NAS_UPDATE: another script to test;
# COMPOSE_V1=1: with docker-compose 1.29 (from its Docker image), as on an older DSM, instead of "docker compose". It can't
# replace containers on Docker 25 or newer, so this needs an older one, such as the image docker:20.10-dind.
#
# Needs Docker, curl and python3. Everything has names of this run alone: the compose project, the containers, the images
# (<run>/...) and a temporary folder; the hub answers on 127.0.0.1:8125 only (PORT). All of it is removed at the end, also
# after a failure. The script under test runs "docker" through a stand-in (below) that pulls nothing and prunes nothing.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script="$(realpath "${NAS_UPDATE:-$root/scripts/nas-update.sh}")"
port="${PORT:-8125}"
run="hub-update-test-$$"
hub="http://127.0.0.1:$port"
PIN=8305

if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
    echo "port $port is taken" >&2
    exit 1
fi
tmp=""
cleanup() {
    local things
    things=$(docker ps -aq --filter "label=com.docker.compose.project=$run")
    # shellcheck disable=SC2086  # ids, split on purpose
    [ -z "$things" ] || docker rm -f $things >/dev/null 2>&1 || true
    docker network rm "${run}_default" >/dev/null 2>&1 || true
    things=$(docker images --format '{{.Repository}}:{{.Tag}}' --filter "reference=$run/*")
    # shellcheck disable=SC2086
    [ -z "$things" ] || docker rmi $things >/dev/null 2>&1 || true
    [ -z "$tmp" ] || rm -rf "$tmp"
}
# Before the first build, so a failure from here on leaves nothing
trap cleanup EXIT
trap 'exit 130' INT TERM
tmp="$(mktemp -d)"
app="$tmp/$run"    # the app folder; compose names the project after it
bin="$tmp/bin"
mkdir -p "$app" "$bin"

# --- images --------------------------------------------------------------------------------------------------------
# Each has a name that stays; the names in the compose file are moved between them, as a pull does.

image_id() { docker image inspect -f '{{.Id}}' "$1"; }
take() { # <name> <image given or empty> <folder to build>
    if [ -n "$2" ]; then docker tag "$2" "$run/$1"; else docker build -q -t "$run/$1" "$3" >/dev/null; fi
}
echo "== Images"
take python "${PYTHON_IMAGE:-}" "$root/backend"
take go "${GO_IMAGE:-}" "$root/backend-go"
# The frontend's nginx with its real settings, without the page
nginx="$(sed -n 's/^FROM \(nginx[^ ]*\).*/\1/p' "$root/frontend/Dockerfile")"
for version in one two; do
    docker build -q -t "$run/frontend-$version" -f - "$root/frontend" >/dev/null <<EOF
FROM $nginx
LABEL version=$version
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY security-headers.conf /etc/nginx/security-headers.conf
EOF
done
# Go backends that never get healthy: "rename" changes a person and then answers on another port, "wreck" overwrites the
# database, "crash" ends at once
mkdir "$tmp/broken"
cat > "$tmp/broken/broken.sh" <<'EOF'
file="${DATABASE_URL#sqlite:///}"
change() { perl -0777 -e 'open F, "+<", $ARGV[0] or die; binmode F; $_ = <F>; '"$1"'; seek F, 0, 0; print F $_; close F' "$file"; }
case "$1" in
    rename) change 's/Annika/Kaputt/g'; exec hub serve --port 8009 ;;
    wreck) change '$_ = "x" x length'; exec sleep 600 ;;
    crash) exit 1 ;;
esac
EOF
for how in rename wreck crash; do
    docker build -q -t "$run/go-$how" -f - "$tmp/broken" >/dev/null <<EOF
FROM $run/go
COPY broken.sh /broken.sh
ENTRYPOINT ["sh", "/broken.sh"]
CMD ["$how"]
EOF
done

# --- docker, as the script sees it -----------------------------------------------------------------------------------
# One stand-in for both "docker" and "docker-compose". The file "fault" says what goes wrong in this run of the script.

real_docker="$(command -v docker)"
cat > "$bin/docker" <<EOF
#!/usr/bin/env bash
tmp="$tmp" docker="$real_docker" v1="${COMPOSE_V1:-}" api="$(docker version -f '{{.Server.APIVersion}}')"
EOF
cat >> "$bin/docker" <<'EOF'
fault=$(cat "$tmp/fault" 2>/dev/null)
called="$(basename "$0") $*"
printf '%s\n' "${called%%$'\n'*}" >> "$tmp/calls"
real() {
    if [ "$(basename "$0")" = docker-compose ]; then
        exec "$docker" run --rm -i -v /var/run/docker.sock:/var/run/docker.sock -v "$tmp:$tmp" -w "$PWD" \
            -e COMPOSE_API_VERSION=auto -e DOCKER_API_VERSION="$api" -e COMPOSE_PROJECT_NAME docker/compose:1.29.2 "$@"
    fi
    exec "$docker" "$@"
}
if [ -n "$v1" ] && [ "$1" = compose ]; then echo "docker: 'compose' is not a docker command" >&2; exit 1; fi
case "$fault:$called" in
    # The images are only on this machine
    *" pull --quiet "*) exit 0 ;;
    # Would remove other projects' images as well
    *" image prune "*) exit 0 ;;
    # A copy cut off without an error: in the first backup, or in the one from the stopped backend
    cut-backup:*" exec "*backup*) (real "$@") | head -c 20000; exit 0 ;;
    cut-second-backup:"docker run "*backup*) (real "$@") | head -c 20000; exit 0 ;;
    restore-fails:*"hub restore -"*) cat >/dev/null; echo "made to fail" >&2; exit 1 ;;
    # Someone is added after the first backup
    late-write:"docker stop "*) "$tmp/late-write" >&2 ;;
esac
real "$@"
EOF
chmod +x "$bin/docker"
[ -z "${COMPOSE_V1:-}" ] || ln -s docker "$bin/docker-compose"

# --- the hub ---------------------------------------------------------------------------------------------------------

cat > "$tmp/add-person" <<EOF
#!/usr/bin/env bash
# add-person <name>: as the parent Admin, through nginx
set -euo pipefail
send() { curl -fsS --noproxy '*' -H 'X-Requested-With: hub' -H 'Content-Type: application/json' "\$@"; }
# The cookies are for https only, so curl wouldn't send them back by itself
cookies=\$(send -D - -o /dev/null $hub/api/login -d '{"name":"Admin","pin":"$PIN"}' \\
    | sed -n 's/^[Ss]et-[Cc]ookie: \([^;]*\).*/\1/p' | paste -sd ';')
send -o /dev/null -H "Cookie: \$cookies" $hub/api/people -d "{\"name\":\"\$1\",\"pin\":\"2746\"}"
EOF
printf '#!/usr/bin/env bash\nexec "%s/add-person" Late\n' "$tmp" > "$tmp/late-write"
chmod +x "$tmp/add-person" "$tmp/late-write"

compose() { # the same one as the script's: each would replace the other's containers
    local command=("$bin/docker" compose)
    [ -z "${COMPOSE_V1:-}" ] || command=("$bin/docker-compose")
    (cd "$app" && "${command[@]}" -p "$run" "$@")
}
container() { docker inspect -f "$2" "$run-$1"; }
people() { # the names on the login page, through nginx: its answer also proves that nginx found the new backend
    local _ answer
    for _ in $(seq 1 60); do
        if answer=$(curl -fsS --noproxy '*' "$hub/api/people/public" 2>/dev/null); then
            python3 -c 'import json, sys; print(*sorted(p["name"] for p in json.load(sys.stdin)))' <<<"$answer"
            return 0
        fi
        sleep 0.5
    done
    echo "(no answer)"
}
people_stored() { # in the database's file, without any backend
    python3 -c '
import sqlite3, sys
print(*(name for name, in sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True).execute("SELECT name FROM people ORDER BY name")))
' "$app/data/hub.db"
}
name_image() { sed -i "s|image: $run/backend.*|image: $run/$1:latest|" "$app/compose.yaml"; } # in the compose file
publish() { docker tag "$run/$1" "$run/$2:latest"; } # <image> <name>: the name stands for this image now

start() { # <image> <name>: a hub with this backend image under this name, Annika in it, and nothing updated yet
    echo "   - starting with $1"
    compose down --timeout 2 >/dev/null 2>&1 || true
    rm -rf "${app:?}"/* "$app/.env" "$tmp/fault" "$tmp/calls"
    cp "$script" "$app/nas-update.sh"
    # The repository's compose file, with names, ports and a faster healthcheck of this run
    sed -e "s|ghcr.io/frankandreas/family-hub/|$run/|" -e "s|container_name: hub-|container_name: $run-|" \
        -e '/^    build:/,/^    container_name:/{/container_name/!d}' -e 's/interval: 30s/interval: 2s/' \
        "$root/docker-compose.yml" > "$app/compose.yaml"
    printf 'PUID=%s\nPGID=%s\nPORT=127.0.0.1:%s\nINITIAL_ADMIN_PIN=%s\nCONTAINER_PREFIX=%s\n' \
        "$(id -u)" "$(id -g)" "$port" "$PIN" "$run" > "$app/.env"
    mkdir -p "$app/data/photo-cache"
    echo "a scaled photo" > "$app/data/photo-cache/1.jpg"
    publish python backend; publish go backend-go; publish frontend-one frontend
    publish "$1" "$2"
    name_image "$2"
    compose up -d >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Annika
    others="$(owned)"
}
owned() { # everything in the data folder that no update may touch: content, owner and mode; of the database the latter two
    (cd "$app/data" && sha256sum signing-key.pem photo-cache/* && stat -c '%n %u:%g %a' . hub.db signing-key.pem photo-cache photo-cache/*)
}
update() { # [fault] [option]...: runs the script; its output in $tmp/output, its exit code in $code
    echo "${1:-}" > "$tmp/fault"
    shift || true
    : > "$tmp/calls"
    code=0
    (cd / && PATH="$bin:$PATH" HEALTH_TIMEOUT="${timeout:-20}" bash "$app/nas-update.sh" "$@" </dev/null >"$tmp/output" 2>&1) || code=$?
    : > "$tmp/fault"
}

failed=0
bad() { echo "   FAIL: $*"; failed=$((failed + 1)); case_failed=1; }
same() { if [ "$2" = "$3" ]; then echo "   ok: $1"; else bad "$1: $2, not $3"; fi; }
says() { if grep -qF -- "$1" "$tmp/output"; then echo "   ok: says \"$1\""; else bad "doesn't say \"$1\""; fi; }
backend_is() { same "the backend runs the image $1" "$(container backend '{{.Image}}')" "$(image_id "$run/$1")"; }
untouched() { same "signing key, photo cache, owners and modes are as before" "$(owned)" "$others"; }
restarts() { container backend '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}'; }
backups() { find "$app/db-backups" -name 'hub-*.gz' | wc -l; }

# --- the cases -------------------------------------------------------------------------------------------------------

python_to_go() {
    start python backend
    name_image backend-go
    update late-write
    same "exit code" "$code" 0
    backend_is go
    same "people" "$(people)" "Admin Annika Late"
    untouched
    same "kept as backend-go:previous" "$(image_id "$run/backend-go:previous")" "$(image_id "$run/python")"
    same "GOMEMLIMIT" "$(container backend '{{range .Config.Env}}{{println .}}{{end}}' | grep GOMEM)" GOMEMLIMIT=64MiB
    same "Docker's healthcheck" "$(container backend '{{.State.Health.Status}}')" healthy
    local before
    before=$(restarts)
    update
    same "the next night: exit code" "$code" 0
    says "Up to date"
    same "the next night: no restart" "$(restarts)" "$before"
}

python_to_broken_go() {
    start python backend
    publish go-rename backend-go
    name_image backend-go
    # Late is written after the first backup: the rollback must not lose them
    update late-write
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is python
    same "people, with the old name" "$(people)" "Admin Annika Late"
    same "people in the file" "$(people_stored)" "Admin Annika Late"
    untouched
    # The same broken image is still published the next night: undone again, nothing lost
    "$tmp/add-person" Next
    publish go-rename backend-go
    update
    same "the next night: exit code" "$code" 1
    backend_is python
    same "the next night: people" "$(people)" "Admin Annika Late Next"
    untouched
}

python_to_wrecking_go() { # the Python image's tool must get past a file that is no database any more
    start python backend
    publish go-wreck backend-go
    name_image backend-go
    update
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is python
    same "people" "$(people)" "Admin Annika"
    same "copies of the damaged file" "$(find "$app/data" -name 'hub.db.damaged-*' | wc -l)" 1
    rm -f "$app"/data/hub.db.damaged-*
    untouched
}

go_to_python() {
    start go backend-go
    name_image backend
    update late-write
    same "exit code" "$code" 0
    backend_is python
    same "people" "$(people)" "Admin Annika Late"
    untouched
    same "kept as backend:previous" "$(image_id "$run/backend:previous")" "$(image_id "$run/go")"
}

crashing_go_to_python() { # the way back from a Go backend that keeps restarting: no command can run in it
    start go backend-go
    publish go-crash backend-go
    compose up -d >/dev/null 2>&1
    name_image backend
    update
    same "exit code" "$code" 0
    backend_is python
    same "people" "$(people)" "Admin Annika"
    untouched
}

go_to_broken_go() {
    start go backend-go
    publish go-rename backend-go
    update late-write
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is go
    same "people, with the old name" "$(people)" "Admin Annika Late"
    untouched
}

nothing_new() {
    local before which
    for which in "python backend" "go backend-go"; do
        # shellcheck disable=SC2086  # two words, split on purpose
        start $which
        before=$(restarts)
        update
        same "exit code" "$code" 0
        says "Up to date"
        update
        same "exit code the second time" "$code" 0
        same "no restart" "$(restarts)" "$before"
        same "one backup, as nothing changed in between" "$(backups)" 1
        same "people" "$(people)" "Admin Annika"
        untouched
    done
}

cut_off_backup() {
    local before
    start python backend
    name_image backend-go
    before=$(restarts)
    update cut-backup
    same "exit code" "$code" 1
    says "database backup failed, not updating"
    backend_is python
    same "never stopped" "$(restarts)" "$before"
    same "nothing that looks like a backup" "$(backups)" 0
    same "people" "$(people)" "Admin Annika"
    untouched
}

cut_off_second_backup() { # the one from the stopped backend
    start python backend
    name_image backend-go
    update cut-second-backup
    same "exit code" "$code" 1
    says "the backend runs as before"
    backend_is python
    same "the first backup is kept" "$(backups)" 1
    same "people" "$(people)" "Admin Annika"
    untouched
}

failed_restore() {
    local backup
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update restore-fails
    same "exit code" "$code" 1
    says "THE ROLLBACK FAILED TOO"
    backup=$(find "$app/db-backups" -name 'hub-*.gz')
    says "$backup"
    same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
    update
    same "the next night: exit code" "$code" 1
    says "an earlier update couldn't be undone"
    says "$backup"
    same "the next night: still stopped" "$(container backend '{{.State.Running}}')" false
    # README_DOCKER.md, "Rolling back an update by hand": the previous image has its name back already
    (cd "$app" && cp -p data/hub.db data/restored.db && gunzip -c "$backup" > data/restored.db \
        && rm -f data/hub.db-journal data/hub.db-wal data/hub.db-shm && mv data/restored.db data/hub.db)
    compose up -d >/dev/null 2>&1
    rm "$app/db-backups/UNDO-FAILED.txt"
    backend_is python
    same "put back by hand: people" "$(people)" "Admin Annika"
    untouched
}

closed_terminal() { # what a closed terminal and a "stop" send, while the script waits for the new backend
    start go backend-go
    publish go-rename backend-go
    (
        until grep -q "Stopping the backend" "$app/logs/update.log" 2>/dev/null; do sleep 0.2; done
        sleep 3
        kill -HUP "$(cat "$app/.update.lock/pid")"
        kill -TERM "$(cat "$app/.update.lock/pid")"
    ) &
    update
    wait $!
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is go
    same "people" "$(people)" "Admin Annika"
    untouched
}

only_the_frontend() {
    local before
    start go backend-go
    before=$(restarts)
    publish frontend-two frontend
    update
    same "exit code" "$code" 0
    same "the new frontend runs" "$(container frontend '{{.Image}}')" "$(image_id "$run/frontend-two")"
    same "the backend isn't restarted" "$(restarts)" "$before"
    same "people" "$(people)" "Admin Annika"
    untouched
}

older_compose_file() { # the healthcheck asks with Python only, and there is no GOMEMLIMIT
    start python backend
    sed -i -e '/GOMEMLIMIT/d' -e 's/hub healthcheck 2>\/dev\/null || //' "$app/compose.yaml"
    same "the older healthcheck" "$(grep -c 'hub healthcheck 2\|GOMEM' "$app/compose.yaml")" 0
    compose up -d >/dev/null 2>&1
    update
    same "still with Python: exit code" "$code" 0
    says "Up to date"
    name_image backend-go
    timeout=60 update
    same "Go: exit code" "$code" 0
    says "doesn't fit it"
    backend_is go
    same "people" "$(people)" "Admin Annika"
    publish go-rename backend-go
    timeout=60 update
    same "broken Go: exit code" "$code" 1
    backend_is go
    same "broken Go: people" "$(people)" "Admin Annika"
    untouched
}

wanted_images() { # as recorded from both composes, shortened; "backend" is also the name of a network here, and a
    # dependency with an image-like line
    local v1 v2
    v1="services:
  backend:
    environment:
      DATA_DIR: ./data
      image: wrong
    healthcheck:
      test:
      - CMD-SHELL
      - hub healthcheck 2>/dev/null || python3 -c 'import urllib.request; urllib.request.urlopen(\"http://localhost:8000/health\")'
        2>/dev/null || exit 1
    image: ghcr.io/frankandreas/family-hub/backend-go:latest
    user: 999:999
  frontend:
    depends_on:
      backend:
        condition: service_started
    image: 'ghcr.io/frankandreas/family-hub/frontend:latest'
    ports:
    - published: 8086
      target: 8080
version: '3.9'
"
    v2="name: family-hub
services:
  backend:
    environment:
      DATA_DIR: ./data
      image: wrong
    image: ghcr.io/frankandreas/family-hub/backend-go:latest
    networks:
      default: null
    volumes:
      - type: bind
        source: /volume1/docker/family-hub/data
        target: /app/data
        bind:
          create_host_path: true
  frontend:
    depends_on:
      backend:
        condition: service_started
        required: true
    image: \"ghcr.io/frankandreas/family-hub/frontend:latest\"
networks:
  backend:
    image: wrong
  default:
    name: family-hub_default"
    (
        # shellcheck disable=SC2034  # used by the function
        LOG_FILE=/dev/null
        eval "$(sed -n -e '/^wanted_image() {/,/^}/p' -e '/^previous_name() {/,/^}/p' "$script")"
        for config in "$v1" "$v2"; do
            compose() { printf '%s\n' "$config"; }
            wanted_image backend
            wanted_image frontend
        done
        previous_name localhost:5000/hub/backend
        previous_name localhost:5000/hub/backend:latest
    ) > "$tmp/output" 2>&1 || true
    same "the images" "$(paste -sd ' ' "$tmp/output")" "$(echo \
        ghcr.io/frankandreas/family-hub/backend-go:latest ghcr.io/frankandreas/family-hub/frontend:latest \
        ghcr.io/frankandreas/family-hub/backend-go:latest ghcr.io/frankandreas/family-hub/frontend:latest \
        localhost:5000/hub/backend:previous localhost:5000/hub/backend:previous)"
}

all="wanted_images python_to_go python_to_broken_go python_to_wrecking_go go_to_python crashing_go_to_python
    go_to_broken_go nothing_new cut_off_backup cut_off_second_backup failed_restore closed_terminal
    only_the_frontend older_compose_file"
# shellcheck disable=SC2086  # names, split on purpose
[ $# -gt 0 ] || set -- $all
for name in "$@"; do
    echo "== $name"
    case_failed=0
    "$name"
    if [ "$case_failed" = 1 ]; then
        sed 's/^/   | /' "$tmp/output" | cut -c1-400
        [ ! -f "$app/logs/update.log" ] || { echo "   --- update.log"; tail -n 25 "$app/logs/update.log" | sed 's/^/   | /' | cut -c1-300; }
    fi
done
if [ "$failed" = 0 ]; then echo "nas-update ok: $# cases"; else echo "nas-update: $failed check(s) failed" >&2; exit 1; fi
