#!/bin/bash
# Nightly auto-update for a family-hub Docker deployment (e.g. on a Synology NAS).
#
# Every run backs up the SQLite database when it changed since the last backup,
# and the signing key when it is new. Then it pulls the app images (backend,
# frontend) and, only if a newer image was published or the compose file names
# another one, recreates the app containers and waits until the backend is
# healthy. If it doesn't get healthy, the previous images and the database from
# just before are put back (rollback). That also works between the Python and
# the Go backend, in both directions. An update that was cut off (a power cut) is
# finished or undone by the next run. Without a new image it only checks that the
# hub is healthy: the backend, and the frontend that leads to it. The compose/.env
# configuration is never changed by this script.
#
# Usage:   nas-update.sh [--force] [APP_DIR]
#   APP_DIR  folder containing the compose file (compose.yaml, docker-compose.yml, ...)
#            (default: the folder this script is in)
#   --force  recreate the app containers even if no new image was pulled
#            (e.g. after editing the compose file)
#
# Exit codes: 0 = up to date or updated successfully, 1 = failure (including a
#             hub that isn't healthy, and an update that was rolled back).
# See README_DOCKER.md ("Automatic updates") for the Task Scheduler setup.

set -uo pipefail

# Task Scheduler runs with a minimal PATH; Docker lives in /usr/local/bin on DSM
export PATH="$PATH:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

APP_SERVICES="backend frontend"
BACKUP_KEEP=5        # always keep at least the newest 5 backups
BACKUP_MIN_DAYS=7    # and every backup younger than 7 days
HEALTH_TIMEOUT=${HEALTH_TIMEOUT:-300}
BACKUP_PAUSE=${BACKUP_PAUSE:-10}    # seconds before a backup that failed is tried again

FORCE=0
APP_DIR=""
for arg in "$@"; do
    case "$arg" in
        --force) FORCE=1 ;;
        -h|--help) sed -n '2,/^$/{/^#/p;}' "$0"; exit 0 ;;
        *) APP_DIR="$arg" ;;
    esac
done
APP_DIR="${APP_DIR:-$(cd "$(dirname "$0")" && pwd)}"
cd "$APP_DIR" || { echo "Cannot cd to $APP_DIR"; exit 1; }

LOG_DIR="$APP_DIR/logs"
BACKUP_DIR="$APP_DIR/db-backups"
# Backups and logs are for root only: the backups hold the PIN hashes (4 digits fall to a brute force offline), and a
# failed start's log lines can hold the first Admin PIN
umask 077
mkdir -p "$LOG_DIR" "$BACKUP_DIR"
chmod 700 "$LOG_DIR" "$BACKUP_DIR"
LOG_FILE="$LOG_DIR/update.log"

log() { echo "$(date '+%Y-%m-%d %H:%M:%S') $*" | tee -a "$LOG_FILE"; }
fail() { log "FAILED: $*"; exit 1; }

# A backup in progress: not named like a finished one (hub-*.gz), so one that
# was cut off is never kept or restored as a backup
PARTIAL="$BACKUP_DIR/.partial"

# Only one run at a time. The lock is a link whose target is the process id: made in
# one step, so it is never there without its content, not even after a power cut
# (flock isn't available everywhere). It counts only while that process is still
# this script (and not this very run, which may have got the same id after a restart)
LOCK="$APP_DIR/.update.lock"
is_this_script() { grep -qaF "$(basename "$0")" "/proc/$1/cmdline" 2>/dev/null; }
lock_is_stale() {
    local pid
    pid=$(readlink "$LOCK")
    [ "$pid" = $$ ] || ! is_this_script "$pid"
}
if [ ! -L "$LOCK" ] && [ -e "$LOCK" ]; then
    # A folder: from an older version of this script, which may still be running
    if is_this_script "$(cat "$LOCK/pid" 2>/dev/null)"; then
        log "Another update is running (an older version of this script)"
        exit 1
    fi
    rm -rf "$LOCK"
fi
if ! ln -sn $$ "$LOCK" 2>/dev/null; then
    [ -L "$LOCK" ] || fail "cannot make the lock $LOCK"
    if lock_is_stale && rm -f "$LOCK" && ln -sn $$ "$LOCK" 2>/dev/null; then
        log "Taking over the lock of an update that was cut off"
    else
        log "Another update is running (remove $LOCK if it is stale)"
        exit 1
    fi
fi
trap 'rm -f "$PARTIAL" "$LOCK"' EXIT

# An update that has begun leaves a file with what is needed to undo it. How far it has come is the file's name: the next
# step is a rename, which needs no space on a full disk and is never half done. Removed when the hub is healthy again.
STOPPING="$BACKUP_DIR/UPDATE-STOPPING.txt"   # the old version is being stopped, nothing can have been changed
STARTED="$BACKUP_DIR/UPDATE-STARTED.txt"     # the new version may have started and changed the database
UNDOING="$BACKUP_DIR/UPDATE-UNDOING.txt"     # the new version is stopped; images and database are being put back
UNDONE="$BACKUP_DIR/UPDATE-UNDONE.txt"       # images and database are the old ones again, only the start is left
UNDO_FAILED="$BACKUP_DIR/UNDO-FAILED.txt"    # someone has to undo it by hand; until then nothing is started or updated
marker=""                    # the file of this update
old_backend="" old_frontend=""    # the images to go back to (ids); empty: not changed by the update
new_backend="" new_frontend=""    # the images it installs (ids)
backup=""                    # the database backup of this update
copies=""                    # what its rollback threw away: the database as the new version left it (keep_database)
image_id() { docker image inspect -f '{{.Id}}' "$1" 2>/dev/null; }
write_marker() {
    printf '%s\n' "An update of the hub began on $(date '+%Y-%m-%d %H:%M:%S'). nas-update.sh reads this file and removes it at the end." \
        "To undo the update by hand: README_DOCKER.md, \"Rolling back an update by hand\"." \
        "backup=$backup" "backend=$old_backend" "frontend=$old_frontend" \
        "new_backend=$(image_id "$backend_image")" "new_frontend=$(image_id "$frontend_image")" > "$BACKUP_DIR/.marker" \
        && mv -f "$BACKUP_DIR/.marker" "$STOPPING" && sync && marker=$STOPPING
}
# All that were made since the update began: a rollback that was cut off leaves one, and the next run makes another
# shellcheck disable=SC2005,SC2046  # on one line
find_copies() { copies=$(echo $(find "$BACKUP_DIR" -name 'undone-*.gz' -newer "$marker" | sort)); }
# The same for a message
about_copies() {
    [ -z "$copies" ] || echo "The database as it was before the rollback, with everything entered since the update began: $copies$(
        [ "${copies% *}" = "$copies" ] || echo " (the newest is ${copies##* }; the others are from earlier tries)")"
}
read_marker() {
    marker=$1
    backup=$(sed -n 's/^backup=//p' "$marker")
    old_backend=$(sed -n 's/^backend=//p' "$marker")
    old_frontend=$(sed -n 's/^frontend=//p' "$marker")
    new_backend=$(sed -n 's/^new_backend=//p' "$marker")
    new_frontend=$(sed -n 's/^new_frontend=//p' "$marker")
    find_copies
}
update_is_over() {
    [ -n "$marker" ] || return 0
    rm -f "$marker" 2>>"$LOG_FILE" && sync && return 0
    log "FAILED: $marker can't be removed: delete it by hand, or the next run thinks that the update was cut off (reason in $LOG_FILE)"
    return 1
}
next_step() { mv -f "$marker" "$1" && sync && marker=$1; }
by_hand() {
    echo "The backup from just before the update: $backup. ${copies:+$(about_copies). }The images from before:${old_backend:+ backend $old_backend}${old_frontend:+ frontend $old_frontend}. Put them back by hand, then delete $UNDO_FAILED (README_DOCKER.md, \"Rolling back an update by hand\")"
}
if [ -e "$UNDO_FAILED" ]; then
    read_marker "$UNDO_FAILED"
    fail "an earlier update couldn't be undone, so nothing is updated. $(by_hand)"
fi

compose_file=""
for f in compose.yaml compose.yml docker-compose.yaml docker-compose.yml; do
    [ -f "$f" ] && { compose_file=$f; break; }
done
[ -n "$compose_file" ] || fail "no compose file (compose.yaml or docker-compose.yml) in $APP_DIR"

if docker compose version >/dev/null 2>&1; then
    COMPOSE=(docker compose)
elif command -v docker-compose >/dev/null 2>&1; then
    COMPOSE=(docker-compose)
else
    fail "neither 'docker compose' nor 'docker-compose' found"
fi

# Reuse the project name of the running stack, so a project created in the
# Container Manager UI isn't duplicated under the folder name
if [ -z "${COMPOSE_PROJECT_NAME:-}" ]; then
    backend_id=$("${COMPOSE[@]}" ps -q backend 2>/dev/null | head -n1)
    # The container name comes from CONTAINER_PREFIX in .env (a second instance uses its own)
    prefix=$(sed -n 's/^CONTAINER_PREFIX=//p' .env 2>/dev/null | tail -n1 | tr -d "\"' \r")
    backend_name="${prefix:-hub}-backend"
    [ -z "$backend_id" ] && backend_id=$(docker ps -aq --filter name="^${backend_name}\$" | head -n1)
    if [ -n "$backend_id" ]; then
        project=$(docker inspect -f '{{ index .Config.Labels "com.docker.compose.project" }}' "$backend_id" 2>/dev/null)
        workdir=$(docker inspect -f '{{ index .Config.Labels "com.docker.compose.project.working_dir" }}' "$backend_id" 2>/dev/null)
        # Never take over a stack that was started from another folder
        if [ -n "$workdir" ] && [ "$(cd "$workdir" 2>/dev/null && pwd -P)" != "$(pwd -P)" ]; then
            fail "$backend_name belongs to the stack in $workdir, not $APP_DIR; run the script from that folder or set COMPOSE_PROJECT_NAME"
        fi
        [ -n "$project" ] && export COMPOSE_PROJECT_NAME="$project"
    fi
fi
compose() { "${COMPOSE[@]}" "$@"; }

# Container of a service, running or stopped; not a one-off container ("compose
# run") that a backup cut off has left behind
container_of() {
    local ids id
    ids=$(compose ps -a -q "$1" 2>/dev/null) || return 1
    for id in $ids; do
        [ "$(docker inspect -f '{{ index .Config.Labels "com.docker.compose.oneoff" }}' "$id" 2>/dev/null)" = True ] && continue
        echo "$id"
        return 0
    done
    return 0
}

# The image the compose file names for a service, with the values of .env filled
# in. Read from "compose config", which both composes print with two spaces per
# level (only the newer one could print the images alone)
wanted_image() {
    compose config 2>>"$LOG_FILE" | awk -v service="  $1:" -v quote="'" '
        /^[^ ]/ { in_services = ($0 == "services:") }
        /^  [^ ]/ { in_service = (in_services && $0 == service) }
        in_service && /^    image: / { gsub("[\"" quote "]", "", $2); print $2 }'
}

# The name under which the image before an update is kept: <image>:previous
previous_name() {
    case "${1##*/}" in
        *:*) echo "${1%:*}:previous" ;;
        *) echo "$1:previous" ;;
    esac
}

# Runs "sh -c <arguments>" in the running backend, if Docker calls it healthy. If
# not, in a one-off container on the same data, of the image from before if an
# update is being undone. A backend that keeps crashing can look running and end
# a moment later, in the middle of the command: Docker reports that in many ways,
# or not at all, and half of the output is out by then. It never gets healthy.
# Without any backend container, in a one-off container of the image the compose
# file names.
backend_sh() {
    if [ -z "$backend_cid" ]; then
        compose run --rm --no-deps -T --entrypoint sh backend -c "$@"
        return
    fi
    if [ "$(docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$backend_cid")" = "running healthy" ]; then
        docker exec "$backend_cid" sh -c "$@"
        return
    fi
    # Not "compose run": the compose file may name another image by now, perhaps a broken one
    docker run --rm --network none --volumes-from "$backend_cid" -e "DATABASE_URL=$database_url" \
        --user "$(docker inspect -f '{{.Config.User}}' "$backend_cid")" --entrypoint sh \
        "${old_backend:-$(docker inspect -f '{{.Image}}' "$backend_cid")}" -c "$@"
}

# True if the backend itself says that it is healthy, asked in its container
backend_answers() {
    # shellcheck disable=SC2016  # $0 (the Python code) is expanded by the container's sh
    docker exec "$(container_of backend)" sh -c \
        'if command -v hub >/dev/null 2>&1; then exec hub healthcheck; else exec python -c "$0"; fi' \
        'import urllib.request; urllib.request.urlopen("http://localhost:8000/health", timeout=5)' >/dev/null 2>&1
}

# True if the hub's API answers through the frontend, its only way in: asked in the frontend's container, so it doesn't
# matter where its port is published
frontend_answers() {
    docker exec "$(container_of frontend)" wget -q -T 5 -O /dev/null http://127.0.0.1:8080/api/people/public >/dev/null 2>&1
}

# Wait up to $HEALTH_TIMEOUT seconds until the backend is healthy (Docker's healthcheck) and the frontend leads to it;
# leaves what is wrong in $status
wait_healthy() {
    local deadline=$(( $(date +%s) + HEALTH_TIMEOUT )) late docker_says
    while true; do
        late=""
        [ "$(date +%s)" -lt "$deadline" ] || late=yes
        docker_says=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(container_of backend)" 2>/dev/null)
        status="backend: ${docker_says:-missing}"
        # An older compose file asks with Python, which the Go image doesn't have, and the current one asks with "hub",
        # which the former Python image doesn't have: Docker then calls a backend unhealthy that isn't. So the backend
        # is asked, too
        if [ "$docker_says" = healthy ] || { { [ "$docker_says" != starting ] || [ -n "$late" ]; } && backend_answers; }; then
            if frontend_answers; then
                [ "$docker_says" = healthy ] || log "The backend answers that it is healthy, but Docker says \"$docker_says\": the healthcheck in $compose_file doesn't fit it (README_DOCKER.md, \"Coming from the Python backend\")"
                return 0
            fi
            status="backend: healthy, but the frontend doesn't lead to it"
        fi
        [ -z "$late" ] || return 1
        sleep 5
    done
}
save_logs() { compose logs --tail 50 $APP_SERVICES >>"$LOG_FILE" 2>&1; }

# True if the service's container is missing or doesn't run the image that the
# compose file names ($2), as it was pulled last
needs_update() {
    local cid running wanted
    cid=$(container_of "$1")
    [ -z "$cid" ] && return 0
    running=$(docker inspect -f '{{.Image}}' "$cid")
    wanted=$(image_id "$2") || return 0
    [ "$running" != "$wanted" ]
}

# Writes a backup to stdout: a consistent copy, also while the backend is writing. The backend has a command for it
# ("hub backup"); in an installation that still runs the former Python backend, or went back to it (README_DOCKER.md,
# "Coming from the Python backend"), its Python makes the copy. The container's sh looks which of the two it has.
backup_sqlite() {
    # shellcheck disable=SC2016  # $0 (the Python code) is expanded by the container's sh
    backend_sh 'if command -v hub >/dev/null 2>&1; then exec hub backup -; else exec python -c "$0"; fi' '
import os, sqlite3, sys, tempfile
path = os.environ["DATABASE_URL"].split("sqlite:///", 1)[1]
tmp = tempfile.NamedTemporaryFile(suffix=".db", delete=False)
tmp.close()
src = sqlite3.connect("file:%s?mode=ro" % path, uri=True)
dst = sqlite3.connect(tmp.name)
src.backup(dst)
found = dst.execute("PRAGMA quick_check(1)").fetchone()[0]
dst.close()
src.close()
if found != "ok":
    sys.exit("The database is damaged: " + found)
with open(tmp.name, "rb") as f:
    sys.stdout.buffer.write(f.read())
os.unlink(tmp.name)
'
}

# True if the file is a whole backup of a hub database. Says on stderr what is wrong
backup_is_good() {
    local file=$1 head page pages
    gzip -t "$file" || { echo "The backup is not a whole gzip file" >&2; return 1; }
    [ "$(gzip -dc "$file" | head -c 15)" = "SQLite format 3" ] \
        || { echo "The backup is not a SQLite database" >&2; return 1; }
    # A copy that was cut off without an error is shorter than it says itself: SQLite keeps the page size in the
    # bytes 16 and 17 (1 means 65536) and the number of pages in 28 to 31
    # shellcheck disable=SC2207  # numbers, split on purpose
    head=($(gzip -dc "$file" | head -c 32 | od -An -v -tu1))
    page=$(( head[16] * 256 + head[17] ))
    [ "$page" -ne 1 ] || page=65536
    pages=$(( ((head[28] * 256 + head[29]) * 256 + head[30]) * 256 + head[31] ))
    [ "$(gzip -dc "$file" | wc -c)" -eq $(( page * pages )) ] \
        || { echo "The backup is incomplete: not the $pages pages of $page bytes it should have" >&2; return 1; }
    # The backup commands make a valid copy of an empty database, too
    [ "$(gzip -dc "$file" | grep -ac alembic_version)" -gt 0 ] \
        || { echo "The backup has no hub tables: the database is empty" >&2; return 1; }
}

# Makes a checked backup in the file $1, which is either the whole backup or left as it was. Tried up to three times: on a
# busy machine Docker may lose the end of what a container writes
make_backup() {
    local try
    for try in 1 2 3; do
        # Removed first: the rest of a run that was killed may still be writing to it
        rm -f "$PARTIAL"
        { backup_sqlite | gzip > "$PARTIAL" && backup_is_good "$PARTIAL" && mv "$PARTIAL" "$1"; } 2>>"$LOG_FILE" \
            && return 0
        [ "$try" -lt 3 ] || return 1
        log "Copying the database failed (reason in $LOG_FILE), trying again"
        sleep "$BACKUP_PAUSE"
    done
}

# Puts a backup back into the database's own file, which so keeps its owner, through a one-off container of the image
# the compose file's name stands for now; the backend must be stopped. Both ways check the backup as a whole first, and
# a database too damaged to be written to is kept as a copy beside it (hub.db.damaged-<time>) and replaced.
restore_sqlite() {
    backup_is_good "$1" || return 1
    # shellcheck disable=SC2016  # $0 (the Python code) is expanded by the container's sh
    gzip -dc "$1" | compose run --rm --no-deps -T --entrypoint sh backend -c \
        'if command -v hub >/dev/null 2>&1; then exec hub restore -; else exec python -c "$0"; fi' '
import os, shutil, sqlite3, sys, tempfile, time
path = os.environ["DATABASE_URL"].split("sqlite:///", 1)[1]
tmp = tempfile.NamedTemporaryFile(suffix=".db", delete=False)
tmp.write(sys.stdin.buffer.read())
tmp.close()
src = sqlite3.connect(tmp.name)
found = src.execute("PRAGMA quick_check(1)").fetchone()[0]
if found != "ok":
    sys.exit("The backup is damaged: " + found)
def copy():
    dst = sqlite3.connect(path)
    try:
        src.backup(dst)
    finally:
        dst.close()
try:
    copy()
except sqlite3.DatabaseError as error:
    if (getattr(error, "sqlite_errorcode", None) or 0) & 0xFF not in (sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB):
        raise
    kept = path + ".damaged-" + time.strftime("%Y%m%d-%H%M%S")
    shutil.copy2(path, kept)
    print("The database is damaged and gets replaced; a copy is kept:", kept)
    for suffix in ("-journal", "-wal", "-shm"):
        if os.path.exists(path + suffix):
            os.unlink(path + suffix)
    os.truncate(path, 0)
    copy()
src.close()
os.unlink(tmp.name)
'
}

# --- starting, undoing, finishing --------------------------------------------------------------------------------------

is_running() { [ "$(docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null)" = true ]; }

find_containers() {
    backend_cid=$(container_of backend) || fail "cannot look up the containers, not updating"
    frontend_cid=$(container_of frontend) || fail "cannot look up the containers, not updating"
    database_url=""
    [ -z "$backend_cid" ] || database_url=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$backend_cid" \
        | sed -n 's/^DATABASE_URL=//p' | head -n1)
}

# Starts the containers as they are, without the compose file, which may name other images by now. The frontend's nginx
# looks up the backend's address only when it starts
start_hub() {
    docker start "$backend_cid" >>"$LOG_FILE" 2>&1
    docker restart "$frontend_cid" >>"$LOG_FILE" 2>&1
    return 0    # whether it helped is for wait_healthy to say
}

# True if it was stopped, e.g. by a power cut while its containers were being replaced
start_if_stopped() {
    is_running "$backend_cid" && is_running "$frontend_cid" && return 1
    start_hub
}

# Ends a run that has changed nothing. The hub must be there all the same, also if it was down before (a power cut)
not_updating() {
    local note="the hub runs as before"
    if [ -n "$backend_cid" ] && [ -n "$frontend_cid" ]; then
        if start_if_stopped; then
            note="the hub was stopped and is started again"
        fi
        wait_healthy || note="THE HUB ISN'T HEALTHY ($status)"
    else
        note="the hub isn't installed completely"
    fi
    marker=$STOPPING
    update_is_over
    fail "$1, not updating; $note (reasons in $LOG_FILE)"
}

# The update can't be undone. The backend stays stopped: an older version on a database that a newer one may have
# changed could do more harm, and what is in it now may still be needed
give_up() {
    local state="The database may not be as it was before the update, and the backend is stopped"
    if [ -z "$old_backend" ]; then
        state="The frontend is not the one from before"
    else
        compose stop backend >>"$LOG_FILE" 2>&1
        ! is_running "$(container_of backend)" || state="THE NEW BACKEND STILL RUNS and may change the database: stop it"
    fi
    next_step "$UNDO_FAILED"
    fail "$1. THE ROLLBACK FAILED TOO. $state. $(by_hand). Reasons in $LOG_FILE"
}

# Keeps the database as the new version left it, before the backup replaces it: the family may have used it. A
# database no backup can be made of (damaged, or a transaction was cut off) is copied as it is, with the files that belong
# to it; the sizes tell whether the copies are whole. The copy is on the disk when this returns: what comes next overwrites
# the database
keep_database() {
    local base suffix size file
    base="$BACKUP_DIR/undone-$(date '+%Y%m%d-%H%M%S')"
    if make_backup "$base.sqlite.gz"; then
        sync || return 1
        find_copies
        return 0
    fi
    # The database itself comes last: where its copy is, the files that belong to it are there, too
    for suffix in -wal -journal ""; do
        file="$base.raw$suffix.gz"
        # shellcheck disable=SC2016  # expanded by the container's sh
        size=$(backend_sh 'f="${DATABASE_URL#sqlite:///}$0"; if [ -e "$f" ]; then wc -c < "$f"; else echo none; fi' "$suffix" 2>>"$LOG_FILE")
        [ "$size" != none ] || [ -z "$suffix" ] || continue
        # shellcheck disable=SC2016
        if ! rm -f "$PARTIAL" || ! backend_sh 'cat "${DATABASE_URL#sqlite:///}$0"' "$suffix" 2>>"$LOG_FILE" | gzip > "$PARTIAL" \
            || [ -z "$size" ] || [ "$(gzip -dc "$PARTIAL" | wc -c)" -ne "$size" ] || ! mv "$PARTIAL" "$file"; then
            rm -f "$base".raw*
            return 1
        fi
    done
    sync || return 1
    find_copies
}

# The last step of a rollback: the old version starts. It fails in any case, so that the Task Scheduler's mail tells
start_old_version() {
    status="docker compose can't start it"
    if compose up -d $APP_SERVICES >>"$LOG_FILE" 2>&1 && compose restart frontend >>"$LOG_FILE" 2>&1 && wait_healthy; then
        update_is_over
        fail "$1; rolled back to the previous version, which is healthy (see $LOG_FILE)${copies:+. $(about_copies)}"
    fi
    save_logs
    fail "$1; rolled back to the previous version, but the hub isn't healthy with it either ($status); last logs in $LOG_FILE, database backup: $backup${copies:+. $(about_copies)}"
}

# A broken update is undone at once: the hub is the login of every family app, so the family would be locked out of
# all of them until someone rolls back by hand. The previous images come back, and the database from just before the
# update (the new version may have changed it). $2: "must copy" if the family may have used the new version for longer
roll_back() {
    if [ -z "$marker" ]; then
        [ -n "$changed" ] || fail "$1; the images are the same as before, so look at $compose_file and .env (last logs in $LOG_FILE)"
        fail "$1; no previous version to go back to${backup:+ (database backup: $backup)}"
    fi
    log "$1: rolling back"
    if [ -n "$old_backend" ]; then
        # Nothing may write to the database while it is put back
        compose stop backend >>"$LOG_FILE" 2>&1
        backend_cid=$(container_of backend) || give_up "$1; the new backend can't be looked up"
        ! is_running "$backend_cid" || give_up "$1; the new backend can't be stopped"
        if ! keep_database; then
            # In a run of its own the new version's data is minutes old: there the family's login is worth more
            [ -z "${2:-}" ] || give_up "$1; the database can't be copied, so nothing was overwritten"
            log "The database as the new version left it couldn't be copied (reason in $LOG_FILE)"
        fi
    fi
    # From here on it must be undone to the end, whatever runs
    [ "$marker" = "$UNDOING" ] || next_step "$UNDOING" || give_up "$1; $marker can't be renamed"
    if [ -n "$old_backend" ]; then
        docker tag "$old_backend" "$backend_image" 2>>"$LOG_FILE" || give_up "$1; the old image can't be put back as $backend_image"
        log "$backend_image is the previous image again"
    fi
    if [ -n "$old_frontend" ]; then
        docker tag "$old_frontend" "$frontend_image" 2>>"$LOG_FILE" || give_up "$1; the old image can't be put back as $frontend_image"
        log "$frontend_image is the previous image again"
    fi
    if [ -n "$old_backend" ]; then
        restore_sqlite "$backup" >>"$LOG_FILE" 2>&1 || give_up "$1; the database can't be restored"
        log "Database restored from $backup"
    fi
    # From here on the family may write to the old database again: it must not be restored a second time
    next_step "$UNDONE" || give_up "$1; $marker can't be renamed"
    start_old_version "$1"
}

# Starts the new version of an update that was cut off: by the compose file if its names still stand for that version (the
# update may not have come that far), else the containers as they are
start_new_version() {
    if [ "$(image_id "$backend_image")" = "$new_backend" ] && [ "$(image_id "$frontend_image")" = "$new_frontend" ]; then
        compose up -d $APP_SERVICES >>"$LOG_FILE" 2>&1 && compose restart frontend >>"$LOG_FILE" 2>&1
    else
        start_hub
    fi
}

# Finishes an update that was cut off (a power cut, a kill). Before any pull: the images' names must still be those of that
# update, and a newer version must not take a database that a broken one may have changed
finish_cut_off_update() {
    local image healthy="" cid why="An update was cut off, and the new version isn't healthy"
    if [ -e "$STOPPING" ]; then
        read_marker "$STOPPING"
        log "An update was cut off before the new version started, so nothing was changed: starting the hub again"
        start_hub
        update_is_over
        return
    fi
    if [ -e "$UNDONE" ]; then
        read_marker "$UNDONE"
        log "An update was undone, but the run was cut off or the hub not healthy: starting the previous version"
        # If that doesn't help, only a newer version can, so the next run may install one: nothing is left to undo
        (start_old_version "An update was cut off while it was being undone")
        update_is_over
        exit 1
    fi
    if [ -e "$UNDOING" ]; then
        # Whatever runs now, also if someone started it by hand: its database may not be put back yet
        read_marker "$UNDOING"
        why="An update was cut off while it was being undone"
    else
        read_marker "$STARTED"
        log "An update was cut off while the new version was being started: starting it and waiting for it"
        if start_new_version && wait_healthy; then healthy=yes; fi
        find_containers    # they may have been made just now
        if [ -n "$healthy" ]; then
            cid=$backend_cid
            [ -n "$old_backend" ] || cid=$frontend_cid    # the update was only for the frontend
            if [ "$(docker inspect -f '{{.Image}}' "$cid")" = "${old_backend:-$old_frontend}" ]; then
                log "The update was cut off, and the version from before runs and is healthy: nothing to undo"
            else
                log "The update was cut off, but the new version is healthy: the update had succeeded, and nothing is undone"
            fi
            update_is_over
            return
        fi
        save_logs
    fi
    for image in $old_backend $old_frontend; do
        image_id "$image" >/dev/null || give_up "$why; the image from before is gone"
    done
    if [ -n "$old_backend" ]; then
        backup_is_good "$backup" 2>>"$LOG_FILE" || give_up "$why; its backup is gone or damaged"
    fi
    roll_back "$why" "must copy"
}

# Installs what $changed names
install_update() {
    if [ -n "$old_backend$old_frontend" ] && { [ -z "$backend_changes" ] || [ -n "$old_backend" ]; }; then
        write_marker || not_updating "cannot write to $BACKUP_DIR (disk full?)"
    fi
    if [ -n "$old_backend" ]; then
        # The backup so far was made while the old backend ran. What was written since then would be lost by a rollback,
        # so the backend is stopped first and the backup made once more, from the old image
        log "Stopping the backend; don't switch anything off now (up to $(( HEALTH_TIMEOUT / 30 + 1 )) minutes)"
        docker stop "$backend_cid" >>"$LOG_FILE" 2>&1 || not_updating "the backend can't be stopped"
        make_backup "$backup" || not_updating "database backup failed"
    fi
    if [ -n "$marker" ]; then
        next_step "$STARTED" || not_updating "$marker can't be renamed"
    fi
    compose up -d $APP_SERVICES >>"$LOG_FILE" 2>&1 || roll_back "docker compose up failed"
    # nginx resolves the backend's address once at startup; a recreated backend may have a new one
    # (also without a new image: after an edit of the compose file)
    if [ "$(container_of backend)" != "$backend_cid" ]; then
        compose restart frontend >>"$LOG_FILE" 2>&1 || roll_back "restarting frontend failed"
    fi
    if ! wait_healthy; then
        save_logs
        roll_back "hub not healthy after ${HEALTH_TIMEOUT}s ($status)"
    fi
    update_is_over
}

# Runs one of the two functions above so that Ctrl-C, a closed terminal or a "stop" can't end it half way, with the hub
# down: in a process group of its own ("set -m"), as Ctrl-C goes to a terminal's whole group, with it to every docker
# command, and those don't ignore it
protected() {
    trap '' HUP INT TERM
    set -m
    { ln -sfn "$BASHPID" "$LOCK"; "$@"; } </dev/null &
    set +m
    wait $! || exit 1
    ln -sfn $$ "$LOCK"
    trap - HUP INT TERM
}

# The end of a run in which all went well but perhaps the signing key's backup
finished() {
    [ -z "$key_problem" ] || fail "$1, but $key_problem"
    log "$1"
    exit 0
}

# --- the run -----------------------------------------------------------------------------------------------------------

log "Checking for updates in $APP_DIR (project: ${COMPOSE_PROJECT_NAME:-default})"
compose config >/dev/null 2>>"$LOG_FILE" || fail "there is a mistake in $APP_DIR/$compose_file or .env, not updating (reason in $LOG_FILE, or run: ${COMPOSE[*]} config)"
backend_image=$(wanted_image backend)
frontend_image=$(wanted_image frontend)
if [ -z "$backend_image" ] || [ -z "$frontend_image" ]; then
    fail "$APP_DIR/$compose_file names no image for the backend or the frontend, not updating"
fi
find_containers
if [ -e "$STOPPING" ] || [ -e "$STARTED" ] || [ -e "$UNDOING" ] || [ -e "$UNDONE" ]; then
    protected finish_cut_off_update
    find_containers
fi

compose pull --quiet $APP_SERVICES >>"$LOG_FILE" 2>&1 || not_updating "docker pull failed (network or registry login?)"
changed=""
needs_update backend "$backend_image" && changed="$changed backend"
needs_update frontend "$frontend_image" && changed="$changed frontend"
case "$changed" in *backend*) backend_changes=yes ;; *) backend_changes="" ;; esac

# Back up the database: every night when it changed since the last backup, and always before an update
if [ -n "$backend_cid" ]; then
    has_database=yes
else
    # A first installation, or a database whose container was removed ("docker-compose down")
    # shellcheck disable=SC2016  # expanded by the container's sh
    answer=$(backend_sh 'if [ -e "${DATABASE_URL#sqlite:///}" ]; then echo "yes $DATABASE_URL"; else echo "no $DATABASE_URL"; fi' \
        2>>"$LOG_FILE") || fail "cannot look for a database, not updating (reason in $LOG_FILE)"
    has_database=${answer%% *}
    database_url=${answer#* }
fi
case "$database_url" in
    sqlite:///*) ;;
    *) fail "the backend's DATABASE_URL is not a sqlite:/// URL, so its database can't be backed up; not updating" ;;
esac
stamp=$(date '+%Y%m%d-%H%M%S')
previous_backup=$(ls -1t "$BACKUP_DIR"/hub-*.gz 2>/dev/null | head -n1)
backup="$BACKUP_DIR/hub-$stamp.sqlite.gz"
if [ "$has_database" = no ]; then
    log "No database to back up yet (first installation)"
    backup=""
elif ! make_backup "$backup"; then
    not_updating "database backup failed"
elif [ -z "$changed" ] && [ "$FORCE" -eq 0 ] && [ -n "$previous_backup" ] \
    && cmp -s <(gzip -dc "$backup") <(gzip -dc "$previous_backup"); then
    # Nothing changed since the last backup, and no update follows
    rm -f "$backup"
    backup="$previous_backup"
else
    log "Database backup: $backup"
    # Delete a backup only if it is beyond the newest $BACKUP_KEEP and older than $BACKUP_MIN_DAYS days
    ls -1t "$BACKUP_DIR"/hub-*.gz 2>/dev/null | tail -n +$((BACKUP_KEEP + 1)) | while read -r old; do
        if [ -n "$(find "$old" -mmin +$((BACKUP_MIN_DAYS * 24 * 60)))" ]; then
            rm -f "$old" && log "Removed old backup $(basename "$old")"
        fi
    done
    # What rollbacks have thrown away (keep_database)
    find "$BACKUP_DIR" -name 'undone-*.gz' -mmin +$((BACKUP_MIN_DAYS * 24 * 60)) -exec rm -f {} \;
fi

# The signing key never changes by itself; a copy next to the database backups. A damaged key never replaces the good copy,
# and another key keeps the older copy under another name
key="$APP_DIR/data/signing-key.pem"
key_copy="$BACKUP_DIR/signing-key.pem"
key_problem=""
if [ -f "$key" ] && ! cmp -s "$key" "$key_copy"; then
    if ! grep -q -- '-----BEGIN PRIVATE KEY-----' "$key" || ! grep -q -- '-----END PRIVATE KEY-----' "$key"; then
        key_problem="the signing key $key is empty or damaged (the last good copy: $key_copy)"
    elif { cp "$key" "$key_copy.new" && { [ ! -e "$key_copy" ] || mv "$key_copy" "$BACKUP_DIR/signing-key-$stamp.pem"; } \
        && mv "$key_copy.new" "$key_copy"; } 2>>"$LOG_FILE"; then
        log "Signing key backed up to $key_copy"
    else
        key_problem="the signing key couldn't be backed up to $key_copy (reason in $LOG_FILE)"
    fi
    [ -z "$key_problem" ] || log "WARNING: $key_problem"
fi

if [ -z "$changed" ] && [ "$FORCE" -eq 0 ]; then
    # Nothing to install, but report a broken app (e.g. a backend crash-looping
    # after a change to .env) instead of calling it up to date
    ! start_if_stopped || log "The hub was stopped and is started again"
    if ! wait_healthy; then
        save_logs
        fail "up to date, but the hub is not healthy ($status); last logs in $LOG_FILE"
    fi
    finished "Up to date"
fi
log "Updating:${changed:- (forced)}"

# Keep the running images as :previous, so pruning can't remove them and a
# rollback stays possible (see "Rolling back an update" in README_DOCKER.md).
# Named after the image in the compose file: that name leads back to them
keep_image() { # <service> <image in the compose file> <container>; leaves the id in $kept
    local previous
    kept=""
    case "$changed" in *"$1"*) ;; *) return 0 ;; esac
    [ -n "$3" ] || return 0
    case "$2" in
        *@*|*:previous) not_updating "$2 ($1 in $compose_file) couldn't be undone if it is broken (name the image with a tag like :latest)" ;;
    esac
    previous=$(previous_name "$2")
    if ! kept=$(docker inspect -f '{{.Image}}' "$3") || ! docker tag "$kept" "$previous" 2>>"$LOG_FILE"; then
        not_updating "the current $1 image can't be kept"
    fi
    log "Kept current $1 image as $previous"
}
keep_image backend "$backend_image" "$backend_cid"
old_backend=$kept
keep_image frontend "$frontend_image" "$frontend_cid"
old_frontend=$kept

protected install_update

# Remove superseded (dangling) images to save disk space
docker image prune -f >/dev/null 2>&1

finished "Update complete, backend healthy"
