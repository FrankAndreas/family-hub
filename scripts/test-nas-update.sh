#!/usr/bin/env bash
# Tests scripts/nas-update.sh with real containers: the switch between the Python and the Go backend, updates that go
# wrong, and nights without news. Each case looks at the running image, the people in the database and the exit code.
#   scripts/test-nas-update.sh [case...]      (default: all; the names are at the end of this file)
# PART=2/3: only the second of three parts (they can run at once, each with a PORT of its own; all take about 20 minutes).
# GO_IMAGE: the Go backend's image to use instead of building it from backend/; PYTHON_IMAGE: the Python one's instead of
# the last one published (backend:sha-3d12214, pulled unless already there); NAS_UPDATE: another script to test;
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
remove_containers() { # not "compose down": a case may have left a compose file with a mistake
    local things
    things=$(docker ps -aq --filter "label=com.docker.compose.project=$run")
    # shellcheck disable=SC2086  # ids, split on purpose
    [ -z "$things" ] || docker rm -f $things >/dev/null 2>&1 || true
}
cleanup() {
    local things
    trap '' INT TERM    # a second one must not leave half of it
    remove_containers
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
# Python is no longer in the repository: its last image, as installations that still run it have it
python_image="${PYTHON_IMAGE:-ghcr.io/frankandreas/family-hub/backend:sha-3d12214}"
docker image inspect "$python_image" >/dev/null 2>&1 || docker pull -q "$python_image" >/dev/null
take python "$python_image" ""
take go "${GO_IMAGE:-}" "$root/backend"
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
# A frontend whose nginx ends at once, again and again
docker build -q -t "$run/frontend-broken" - >/dev/null <<EOF
FROM $run/frontend-two
USER root
RUN echo "no nginx setting" > /etc/nginx/conf.d/default.conf
USER nginx
EOF
# Go backends that never get healthy: "rename" changes a person and then answers on another port, "wreck" overwrites the
# database, "crash" ends at once, "hang" runs without answering
mkdir "$tmp/broken"
cat > "$tmp/broken/broken.sh" <<'EOF'
file="${DATABASE_URL#sqlite:///}"
change() { perl -0777 -e 'open F, "+<", $ARGV[0] or die; binmode F; $_ = <F>; '"$1"'; seek F, 0, 0; print F $_; close F' "$file"; }
case "$1" in
    rename) change 's/Annika/Kaputt/g'; exec hub serve --port 8009 ;;
    wreck) change '$_ = "x" x length'; exec sleep 600 ;;
    crash) exit 1 ;;
    hang) exec sleep 600 ;;
esac
EOF
for how in rename wreck crash hang; do
    docker build -q -t "$run/go-$how" -f - "$tmp/broken" >/dev/null <<EOF
FROM $run/go
COPY broken.sh /broken.sh
ENTRYPOINT ["sh", "/broken.sh"]
CMD ["$how"]
EOF
done

# --- the healthcheck -------------------------------------------------------------------------------------------------
# The repository's asks the Go backend alone. Most cases switch between the two backends, as an installation that comes
# from Python does: they take the line README_DOCKER.md gives it ("Coming from the Python backend"), which fits both
own_test='test: [ "CMD", "hub", "healthcheck" ]'
both_test=$(grep -o 'test: \[ "CMD-SHELL", "hub healthcheck .*' "$root/README_DOCKER.md" || true)
if [ -z "$both_test" ] || ! grep -qF "$own_test" "$root/docker-compose.yml"; then
    echo "the healthcheck lines aren't in README_DOCKER.md and docker-compose.yml as this script expects" >&2
    exit 1
fi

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
line="${called%%$'\n'*}"
printf '%s\n' "$line" >> "$tmp/calls"
# "cut <n> <pattern>": at the nth call like this one, everything of the script dies at once, as when the power fails
read -r what count pattern <<<"$fault"
if [ "$what" = cut ] && [[ "$line" =~ $pattern ]] && [ "$(grep -cE -- "$pattern" "$tmp/calls")" = "$count" ]; then
    read -r _ _ _ _ group _ < "/proc/$$/stat"
    kill -9 -- "-$(cat "$tmp/group")" "-$group"
fi
real() {
    if [ "$(basename "$0")" = docker-compose ]; then
        exec "$docker" run --rm -i -v /var/run/docker.sock:/var/run/docker.sock -v "$tmp:$tmp" -w "$PWD" \
            -e COMPOSE_API_VERSION=auto -e DOCKER_API_VERSION="$api" -e COMPOSE_PROJECT_NAME docker/compose:1.29.2 "$@"
    fi
    exec "$docker" "$@"
}
if [ -n "$v1" ] && [ "$1" = compose ]; then echo "docker: 'compose' is not a docker command" >&2; exit 1; fi
case "$fault:$called" in
    pull-fails:*" pull --quiet "*) echo "made to fail" >&2; exit 1 ;;
    stop-fails:*"compose stop backend") echo "made to fail" >&2; exit 1 ;;
    # The disk is full from the moment the database should be put back
    disk-fills:*"hub restore -"*)
        cat >/dev/null
        for folder in db-backups logs; do head -c 1000000 /dev/zero > "$PWD/$folder/filler"; done 2>/dev/null
        exit 1 ;;
    # A new image comes with the pull: "publishes <image> <name>"
    publishes*" pull --quiet "*) exec "$docker" tag "$count" "$pattern" ;;
    # Every copy of the database is cut off without an error, once the new version may have started
    copies-cut:"docker run "*)
        if [ -e "$PWD/db-backups/UPDATE-STARTED.txt" ]; then (real "$@") | head -c 5000; exit 0; fi ;;
    # The images are only on this machine
    *" pull --quiet "*) exit 0 ;;
    # Would remove other projects' images as well
    *" image prune "*) exit 0 ;;
    # A copy cut off without an error: in the first backup, or in the one from the stopped backend
    cut-backup:*" exec "*backup*) (real "$@") | head -c 20000; exit 0 ;;
    cut-second-backup:"docker run "*backup*) (real "$@") | head -c 20000; exit 0 ;;
    # The same, but only the first time
    cut-backup-once:*" exec "*backup* | cut-second-backup-once:"docker run "*backup*)
        if mkdir "$tmp/cut-once" 2>/dev/null; then (real "$@") | head -c 20000; exit 0; fi ;;
    # The backend ends while the first backup is made in its container, which Docker reports by the exit code alone
    exec-dies:"docker exec "*backup*) head -c 5000 /dev/zero; exit 137 ;;
    restore-fails:*"hub restore -"*) cat >/dev/null; echo "made to fail" >&2; exit 1 ;;
    # Someone is added after the first backup
    late-write:"docker stop "*) "$tmp/late-write" >&2 ;;
esac
real "$@"
EOF
chmod +x "$bin/docker"
[ -z "${COMPOSE_V1:-}" ] || ln -s docker "$bin/docker-compose"
# A folder nothing can be removed from, when the update is over
cat > "$bin/rm" <<EOF
#!/usr/bin/env bash
if [ "\$(cat "$tmp/fault" 2>/dev/null)" = marker-stays ] && [[ "\$*" == *UPDATE-* ]]; then echo "made to fail" >&2; exit 1; fi
PATH=\${PATH#*:}    # without this folder
exec rm "\$@"
EOF
chmod +x "$bin/rm"
# Notes when the script has everything written to the disk
cat > "$bin/sync" <<EOF
#!/usr/bin/env bash
echo sync >> "$tmp/calls"
PATH=\${PATH#*:}
exec sync "\$@"
EOF
chmod +x "$bin/sync"
# The same for a script that runs in the container of the case full_disk, which has its docker elsewhere
cp -a "$bin" "$bin-in-container"
sed -i 's| docker="[^"]*"| docker=/usr/local/bin/docker|' "$bin-in-container/docker"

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
    local answer until=$((SECONDS + 30))
    while [ $SECONDS -lt $until ]; do
        if answer=$(curl -fsS --max-time 5 --noproxy '*' "$hub/api/people/public" 2>/dev/null); then
            python3 -c 'import json, sys; print(*sorted(p["name"] for p in json.load(sys.stdin)))' <<<"$answer"
            return 0
        fi
        sleep 0.5
    done
    echo "(no answer)"
}
people_in() { # <a backup>
    gunzip -c "$1" > "$tmp/copy.db"
    people_stored "$tmp/copy.db"
}
people_stored() { # in the database's file (or the one given), without any backend
    python3 -c '
import sqlite3, sys
print(*(name for name, in sqlite3.connect(f"file:{sys.argv[1]}?mode=ro", uri=True).execute("SELECT name FROM people ORDER BY name")))
' "${1:-$app/data/hub.db}"
}
name_image() { sed -i "s|image: $run/backend.*|image: $run/$1:latest|" "$app/compose.yaml"; } # in the compose file
publish() { docker tag "$run/$1" "$run/$2:latest"; } # <image> <name>: the name stands for this image now

until_healthy() { # as at night: the script makes the first backup in the container of a healthy backend only
    local tries=0
    until [ "$(container backend '{{.State.Health.Status}}')" = healthy ] || [ $((tries += 1)) -gt 60 ]; do sleep 0.5; done
}
start() { # <image> <name> [own]: a hub with this backend image under this name, Annika in it, and nothing updated yet;
    # with "own" the compose file keeps the repository's healthcheck, which asks the Go backend alone
    echo "   - starting with $1"
    remove_containers
    rm -rf "${app:?}"/* "$app/.env" "$tmp/fault" "$tmp/calls"
    cp "$script" "$app/nas-update.sh"
    # The repository's compose file, with names, ports and a faster healthcheck of this run
    sed -e "s|ghcr.io/frankandreas/family-hub/|$run/|" -e "s|container_name: hub-|container_name: $run-|" \
        -e '/^    build:/,/^    container_name:/{/container_name/!d}' -e 's/interval: 30s/interval: 2s/' \
        "$root/docker-compose.yml" > "$app/compose.yaml"
    if [ "${3:-}" != own ]; then
        local text
        text=$(<"$app/compose.yaml")
        printf '%s\n' "${text//"$own_test"/"$both_test"}" > "$app/compose.yaml"
    fi
    printf 'PUID=%s\nPGID=%s\nPORT=127.0.0.1:%s\nINITIAL_ADMIN_PIN=%s\nCONTAINER_PREFIX=%s\n' \
        "$(id -u)" "$(id -g)" "$port" "$PIN" "$run" > "$app/.env"
    mkdir -p "$app/data/photo-cache"
    echo "a scaled photo" > "$app/data/photo-cache/1.jpg"
    publish python backend; publish go backend-go; publish frontend-one frontend
    publish "$1" "$2"
    name_image "$2"
    compose up -d >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Annika || { docker logs --tail 40 "$run-backend" >&2; exit 1; }
    others="$(owned)"
    until_healthy
}
owned() { # everything in the data folder that no update may touch: content, owner and mode; of the database the latter two
    (cd "$app/data" && sha256sum signing-key.pem photo-cache/* && stat -c '%n %u:%g %a' . hub.db signing-key.pem photo-cache photo-cache/*)
}
update() { # [fault] [option]...: runs the script; its output in $tmp/output, its exit code in $code
    echo "${1:-}" > "$tmp/fault"
    shift || true
    : > "$tmp/calls"
    code=0
    # In a process group of its own, as from a terminal
    set -m
    rm -rf "$tmp/cut-once"
    (cd / && PATH="$bin:$PATH" HEALTH_TIMEOUT="${timeout:-20}" BACKUP_PAUSE=0 exec bash "$app/nas-update.sh" "$@") </dev/null >"$tmp/output" 2>&1 &
    set +m
    echo $! > "$tmp/group"
    { wait $! || code=$?; } 2>/dev/null
    : > "$tmp/fault"
}

failed=0
bad() { echo "   FAIL: $*"; failed=$((failed + 1)); case_failed=1; }
same() { if [ "$2" = "$3" ]; then echo "   ok: $1"; else bad "$1: $2, not $3"; fi; }
says() { if grep -qF -- "$1" "$tmp/output"; then echo "   ok: says \"$1\""; else bad "doesn't say \"$1\""; fi; }
backend_is() { same "the backend runs the image $1" "$(container backend '{{.Image}}')" "$(image_id "$run/$1")"; }
untouched() { same "signing key, photo cache, owners and modes are as before" "$(owned)" "$others"; }
restarts() { container backend '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}'; }
frontend_is() { same "the frontend runs the image $1" "$(container frontend '{{.Image}}')" "$(image_id "$run/$1")"; }
copies() { find "$app/db-backups" -name 'undone-*.gz' | sort | tail -n 1; } # the newest of what a new version left
synced_before_restore() { # a sync between the copy of the database (the last backup) and the first step that overwrites
    awk '/docker run .*backup/ { copied = 1; synced = "no" } /^sync$/ { synced = "yes" }
        copied && /^docker tag sha256/ { print synced; exit }' "$tmp/calls"
}
nothing_left() { same "no update is still open" "$(find "$app/db-backups" -name '*.txt' | wc -l)" 0; }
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
    says "$(copies)"
    same "people in the copy of what the new version left" "$(people_in "$(copies)")" "Admin Kaputt Late"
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

backend_ends_during_the_backup() { # one that keeps crashing is up for moments: the backup isn't made in its container
    start go backend-go
    publish go-hang backend-go
    compose up -d >/dev/null 2>&1
    publish go backend-go
    update exec-dies
    same "exit code" "$code" 0
    backend_is go
    same "people" "$(people)" "Admin Annika"
    untouched
}

go_to_broken_go() {
    start go backend-go own
    publish go-rename backend-go
    update late-write
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is go
    same "Docker's healthcheck, the repository's" "$(container backend '{{.State.Health.Status}}')" healthy
    same "people, with the old name" "$(people)" "Admin Annika Late"
    untouched
}

nothing_new() {
    local before which
    for which in "python backend" "go backend-go own"; do
        # shellcheck disable=SC2086  # words, split on purpose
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

cut_off_once() { # a busy NAS: the first copy comes without its end, the next one is whole
    local fault
    for fault in cut-backup-once cut-second-backup-once; do
        start python backend
        name_image backend-go
        update "$fault"
        same "exit code" "$code" 0
        same "tried again once" "$(grep -c "trying again" "$tmp/output")" 1
        backend_is go
        same "one whole backup" "$(people_in "$(find "$app/db-backups" -name '*.gz')")" "Admin Annika"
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
    same "tried again twice" "$(grep -c "trying again" "$tmp/output")" 2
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
    same "tried again twice" "$(grep -c "trying again" "$tmp/output")" 2
    says "started again"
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

closed_terminal() { # Ctrl-C, a closed terminal and a "stop", again and again, to all of the script's process group
    start go backend-go
    publish go-rename backend-go
    (
        until grep -q "Stopping the backend" "$app/logs/update.log" 2>/dev/null; do sleep 0.1; done
        while kill -INT -- "-$(cat "$tmp/group")" && kill -HUP -- "-$(cat "$tmp/group")" && kill -TERM -- "-$(cat "$tmp/group")"; do
            sleep 0.2
        done
    ) 2>/dev/null &
    local killer=$!
    update
    wait $killer || true
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is go
    same "people" "$(people)" "Admin Annika"
    untouched
    nothing_left
}

cut_off_before_the_new_version() { # at the stop, and at the backup after it: nothing can have been changed
    local at
    for at in "docker stop" "docker run .*backup"; do
        start python backend
        name_image backend-go
        update "cut 1 $at"
        same "cut at \"$at\": exit code" "$code" 137
        # The next night has no registry: at least the hub must be back
        update pull-fails
        same "without a registry: exit code" "$code" 1
        backend_is python
        same "people" "$(people)" "Admin Annika"
        update
        same "the next night: exit code" "$code" 0
        backend_is go
        same "people" "$(people)" "Admin Annika"
        untouched
        nothing_left
    done
}

cut_off_update() { # later, and in each step of the rollback: the next run finishes it and fails, so that a mail is sent
    local at
    # Starting, waiting for the new version, stopping it, the old image's name, the database
    for at in "1 compose up" "1 compose restart" "1 compose stop backend" "1 docker tag sha256.*latest" "1 hub restore"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        # A fixed version is published by now: it must not take the changed database
        update "publishes $run/go $run/backend-go:latest"
        same "the next night: exit code" "$code" 1
        says "cut off"
        says "$(copies)"
        same "people in the copy" "$(people_in "$(copies)")" "Admin Kaputt"
        backend_is python
        same "people, with the old name" "$(people)" "Admin Annika"
        untouched
        nothing_left
        publish go backend-go
        update
        same "the night after: exit code" "$code" 0
        backend_is go
    done
}

cut_off_after_the_restore() { # what the family writes after that must stay
    local at
    for at in "2 compose up" "2 compose restart"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        same "cut at \"$at\": exit code" "$code" 137
        compose up -d >/dev/null 2>&1
        compose restart frontend >/dev/null 2>&1
        people >/dev/null
        "$tmp/add-person" Later
        update
        same "the next night: exit code" "$code" 1
        says "cut off"
        backend_is python
        same "people" "$(people)" "Admin Annika Later"
        untouched
        nothing_left
    done
}

cut_off_but_healthy() { # the new version had only not been waited for
    start python backend
    name_image backend-go
    update "cut 1 compose restart"
    same "exit code" "$code" 137
    compose restart frontend >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Later
    update
    same "the next night: exit code" "$code" 0
    says "cut off"
    backend_is go
    same "people" "$(people)" "Admin Annika Later"
    untouched
    nothing_left
}

cut_off_and_stopped_later() { # healthy for a day, then the NAS stops it: a day's entries must not be thrown away
    start python backend
    name_image backend-go
    update "cut 1 compose restart"
    compose restart frontend >/dev/null 2>&1
    people >/dev/null
    "$tmp/add-person" Later
    docker stop "$run-backend" "$run-frontend" >/dev/null
    update
    same "exit code" "$code" 0
    says "the update had succeeded"
    backend_is go
    same "people" "$(people)" "Admin Annika Later"
    untouched
    nothing_left
}

cut_off_while_undoing() { # then someone starts the hub by hand: the old version runs on the changed database
    local at
    for at in "1 docker tag sha256.*latest" "1 hub restore"; do
        start python backend
        publish go-rename backend-go
        name_image backend-go
        update "cut $at"
        publish python backend-go    # at the tag it was cut just before it
        compose up -d >/dev/null 2>&1
        compose restart frontend >/dev/null 2>&1
        same "cut at \"$at\", started by hand: people" "$(people)" "Admin Kaputt"
        "$tmp/add-person" Later
        update
        same "the next night: exit code" "$code" 1
        same "the copy is on the disk before anything is overwritten" "$(synced_before_restore)" yes
        same "copies: one of each run" "$(find "$app/db-backups" -name 'undone-*.gz' | wc -l)" 2
        says "the newest is $(copies)"
        says "everything entered since"
        backend_is python
        same "people" "$(people)" "Admin Annika"
        says "$(copies)"
        same "people in the copy" "$(people_in "$(copies)")" "Admin Kaputt Later"
        untouched
        nothing_left
    done
}

copy_of_a_damaged_database() { # no backup can be made of it: the file itself is kept
    start python backend
    publish go-wreck backend-go
    name_image backend-go
    update "cut 1 compose restart"
    docker exec "$run-backend" sh -c 'echo "the rest of a transaction" > "${DATABASE_URL#sqlite:///}-journal"'
    update "cut 1 -c cat "
    same "cut while copying: exit code" "$code" 137
    same "nothing that looks like a copy" "$(copies)" ""
    update
    same "exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    says "$(copies)"
    same "the copy" "$(gunzip -c "$app"/db-backups/undone-*.raw.gz | sha256sum)" "$(sha256sum < "$(find "$app/data" -name 'hub.db.damaged-*')")"
    same "the copy of what belongs to it" "$(gunzip -c "$app"/db-backups/undone-*.raw-journal.gz)" "the rest of a transaction"
    same "people" "$(people)" "Admin Annika"
}

no_copy_possible() {
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update "cut 1 compose restart"
    update copies-cut
    same "exit code" "$code" 1
    says "THE ROLLBACK FAILED TOO"
    says "$(find "$app/db-backups" -name 'hub-*.gz')"
    same "nothing is overwritten" "$(people_stored)" "Admin Kaputt"
    same "nothing that looks like a copy" "$(copies)" ""
    update
    same "the next night: exit code" "$code" 1
    says "nothing is updated"
    # Within one run the database is minutes old: the family's login is worth more than the copy
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update copies-cut
    same "within one run: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    says "couldn't be copied"
    same "within one run: people" "$(people)" "Admin Annika"
}

cut_off_frontend_update() {
    local at
    for at in "1 compose up" "1 docker exec .*wget"; do
        start go backend-go
        publish frontend-two frontend
        update "cut $at"
        update
        same "cut at \"$at\", the next night: exit code" "$code" 0
        says "the update had succeeded"
        same "it isn't installed a second time" "$(grep -c "Updating:" "$tmp/output")" 0
        frontend_is frontend-two
        same "people" "$(people)" "Admin Annika"
        nothing_left
    done
    # Someone has put the old name back
    start go backend-go
    publish frontend-two frontend
    update "cut 1 compose up"
    docker tag "$run/frontend:previous" "$run/frontend:latest"
    update
    same "the old one by hand: exit code" "$code" 0
    says "the version from before runs and is healthy"
    nothing_left
}

marker_that_stays() {
    start python backend
    name_image backend-go
    update marker-stays
    same "exit code" "$code" 1
    says "UPDATE-STARTED.txt can't be removed"
    backend_is go
    update
    same "the next night: exit code" "$code" 0
    nothing_left
}

help_text() {
    bash "$script" --help > "$tmp/output"
    same "the last line" "$(tail -n 1 "$tmp/output" | cut -c1-22)" "# See README_DOCKER.md"
}

cut_off_without_the_backup() {
    local backup
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update "cut 1 compose restart"
    backup=$(find "$app/db-backups" -name 'hub-*.gz')
    mv "$backup" "$tmp/away.gz"
    update
    same "the next night: exit code" "$code" 1
    says "$backup"
    says "$(image_id "$run/python")"
    update
    same "the night after: exit code" "$code" 1
    says "nothing is updated"
    same "the backend is stopped" "$(container backend '{{.State.Running}}')" false
}

backend_that_does_not_stop() {
    start python backend
    publish go-rename backend-go
    name_image backend-go
    update stop-fails
    same "exit code" "$code" 1
    says "THE ROLLBACK FAILED TOO"
    same "doesn't say that the backend is stopped" "$(grep -c 'backend is stopped' "$tmp/output")" 0
}

full_disk() { # db-backups and logs are disks of 128 KB: in a container, as only root may mount them here
    local before
    docker build -q -t "$run/script" - >/dev/null <<EOF
FROM docker:$(docker version -f '{{.Server.Version}}' | cut -d. -f1,2)-cli
RUN apk add -q bash
EOF
    start go backend-go
    publish go-rename backend-go
    mkdir -p "$app/db-backups" "$app/logs"
    before=$(restarts)
    cat > "$tmp/nights" <<'EOF'
night() { HEALTH_TIMEOUT=20 bash "$1/nas-update.sh"; echo "night $2: exit code $?, $(docker inspect -f '{{.Id}} {{.State.StartedAt}} {{.RestartCount}}' "$3")"; }
head -c 1000000 /dev/zero > "$1/db-backups/filler"
night "$1" 1 "$2"
rm "$1/db-backups/filler"
echo disk-fills > "$3/fault"
night "$1" 2 "$2"
night "$1" 3 "$2"
EOF
    : > "$tmp/calls"
    docker run --rm --user "$(id -u):$(id -g)" --group-add "$(stat -c %g /var/run/docker.sock)" -e HOME=/tmp \
        -v /var/run/docker.sock:/var/run/docker.sock -v "$tmp:$tmp" -e "PATH=$tmp/bin-in-container:/usr/local/bin:/usr/bin:/bin" \
        --tmpfs "$app/db-backups:size=128k,uid=$(id -u),mode=700" --tmpfs "$app/logs:size=128k,uid=$(id -u),mode=700" \
        --entrypoint bash "$run/script" "$tmp/nights" "$app" "$run-backend" "$tmp" </dev/null >"$tmp/output" 2>&1 || true
    : > "$tmp/fault"
    says "night 1: exit code 1, $before"
    says "night 2: exit code 1"
    says "THE ROLLBACK FAILED TOO"
    same "the backup's name, each time it is told" "$(grep -c "The backup from just before the update: $app/db-backups/hub-.*gz" "$tmp/output")" 2
    says "night 3: exit code 1"
    says "nothing is updated"
}

broken_frontend() {
    local before
    start python backend
    name_image backend-go
    publish frontend-broken frontend
    update
    same "both new: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    backend_is python
    frontend_is frontend-one
    same "people" "$(people)" "Admin Annika"
    start go backend-go
    before=$(restarts)
    publish frontend-broken frontend
    update
    same "only the frontend new: exit code" "$code" 1
    says "rolled back to the previous version, which is healthy"
    frontend_is frontend-one
    same "the backend isn't restarted" "$(restarts)" "$before"
    same "people" "$(people)" "Admin Annika"
    untouched
    nothing_left
}

hub_down_and_no_update() { # no registry, or no backup: the hub is started again all the same
    local fault
    for fault in pull-fails cut-second-backup; do
        start python backend
        docker stop "$run-backend" "$run-frontend" >/dev/null
        update "$fault"
        same "$fault: exit code" "$code" 1
        says "started again"
        backend_is python
        same "people" "$(people)" "Admin Annika"
    done
}

compose_file_with_a_mistake() {
    local before
    start python backend
    before=$(restarts)
    sed -i 's/^    restart: unless-stopped/   restart unless-stopped/' "$app/compose.yaml"
    update pull-fails    # as "compose pull" does then
    same "exit code" "$code" 1
    says "compose.yaml"
    same "doesn't blame the pull" "$(grep -c "pull failed" "$tmp/output")" 0
    same "no restart" "$(restarts)" "$before"
}

signing_key() {
    local good
    start python backend
    update
    good=$(sha256sum < "$app/data/signing-key.pem")
    cp "$app/data/signing-key.pem" "$tmp/key.pem"
    : > "$app/data/signing-key.pem"
    update
    same "an empty key: exit code" "$code" 1
    says "signing key"
    same "the good copy is kept" "$(sha256sum < "$app/db-backups/signing-key.pem")" "$good"
    sed 's/^M/N/' "$tmp/key.pem" > "$app/data/signing-key.pem"
    update
    same "another key: exit code" "$code" 0
    same "the new one is copied" "$(sha256sum < "$app/db-backups/signing-key.pem")" "$(sha256sum < "$app/data/signing-key.pem")"
    same "the older copy is kept, too" "$(cat "$app"/db-backups/signing-key-*.pem | sha256sum)" "$good"
    rm "$app"/db-backups/signing-key*
    ln -s /nowhere/at/all "$app/db-backups/signing-key.pem.new"
    update
    same "a copy that fails: exit code" "$code" 1
    says "signing key"
}

two_at_once() {
    start python backend
    name_image backend-go
    (
        until grep -q "Stopping the backend" "$app/logs/update.log" 2>/dev/null; do sleep 0.1; done
        code=0
        PATH="$bin:$PATH" bash "$app/nas-update.sh" </dev/null >"$tmp/second" 2>&1 || code=$?
        echo "exit code $code" >> "$tmp/second"
    ) &
    local second=$!
    update
    wait $second
    same "the first: exit code" "$code" 0
    same "the second is turned away" "$(grep -c "Another update is running\|exit code 1" "$tmp/second")" 2
    backend_is go
    same "people" "$(people)" "Admin Annika"
}

stale_lock() {
    start python backend
    # As the script before this one left it, empty after a power cut; then the pid of another program, as a link
    mkdir "$app/.update.lock"
    : > "$app/.update.lock/pid"
    update
    same "an empty one: exit code" "$code" 0
    ln -sfn 1 "$app/.update.lock"
    update
    same "another program's: exit code" "$code" 0
    says "Taking over the lock"
    # The script before this one is still running
    mkdir "$app/.update.lock" "$tmp/older"
    echo 'sleep 60; exit' > "$tmp/older/nas-update.sh"
    bash "$tmp/older/nas-update.sh" &
    local older=$!
    echo $older > "$app/.update.lock/pid"
    update
    same "an older script's that runs: exit code" "$code" 1
    says "Another update is running"
    same "its lock is still there" "$(cat "$app/.update.lock/pid")" "$older"
    kill $older
    wait $older 2>/dev/null || true
    update
    same "an older script's that ended: exit code" "$code" 0
    same "no lock is left" "$(find "$app" -maxdepth 1 -name '.update.lock*' | wc -l)" 0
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
    cut_off_before_the_new_version cut_off_update cut_off_after_the_restore cut_off_but_healthy cut_off_without_the_backup
    cut_off_and_stopped_later cut_off_while_undoing copy_of_a_damaged_database no_copy_possible cut_off_frontend_update
    marker_that_stays help_text
    backend_that_does_not_stop full_disk broken_frontend hub_down_and_no_update compose_file_with_a_mistake signing_key
    two_at_once stale_lock only_the_frontend older_compose_file
    backend_ends_during_the_backup cut_off_once"
# shellcheck disable=SC2046  # names, split on purpose
[ $# -gt 0 ] || set -- $(tr -s ' \n' '\n' <<<"$all" | awk -v part="${PART:-1/1}" 'BEGIN { split(part, p, "/") } NR % p[2] == p[1] % p[2]')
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
