#!/bin/bash
# Nightly auto-update for a family-hub Docker deployment (e.g. on a Synology NAS).
#
# Every run backs up the SQLite database when it changed since the last backup,
# and the signing key when it is new. Then it pulls the app images (backend,
# frontend) and, only if a newer image was published or the compose file names
# another one, recreates the app containers and waits until the backend is
# healthy. If it doesn't get healthy, the previous images and the database from
# just before are put back (rollback). That also works between the Python and
# the Go backend, in both directions. Without a new image it only checks that
# the backend is healthy. The compose/.env configuration is never changed by
# this script.
#
# Usage:   nas-update.sh [--force] [APP_DIR]
#   APP_DIR  folder containing the compose file (compose.yaml, docker-compose.yml, ...)
#            (default: the folder this script is in)
#   --force  recreate the app containers even if no new image was pulled
#            (e.g. after editing the compose file)
#
# Exit codes: 0 = up to date or updated successfully, 1 = failure (including a
#             backend that isn't healthy, and an update that was rolled back).
# See README_DOCKER.md ("Automatic updates") for the Task Scheduler setup.

set -uo pipefail

# Task Scheduler runs with a minimal PATH; Docker lives in /usr/local/bin on DSM
export PATH="$PATH:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

APP_SERVICES="backend frontend"
BACKUP_KEEP=5        # always keep at least the newest 5 backups
BACKUP_MIN_DAYS=7    # and every backup younger than 7 days
HEALTH_TIMEOUT=${HEALTH_TIMEOUT:-300}

FORCE=0
APP_DIR=""
for arg in "$@"; do
    case "$arg" in
        --force) FORCE=1 ;;
        -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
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

# Only one run at a time (mkdir is atomic; flock isn't available everywhere).
# A run that was killed (e.g. by a shutdown) leaves its lock: it counts only while
# the process that made it is still this script (and not this very run, which may
# have got the same process id after a restart)
LOCK_DIR="$APP_DIR/.update.lock"
lock_is_stale() {
    local pid
    pid=$(cat "$LOCK_DIR/pid" 2>/dev/null)
    [ -n "$pid" ] || return 1
    [ "$pid" = $$ ] || ! grep -qaF "$(basename "$0")" "/proc/$pid/cmdline" 2>/dev/null
}
if ! mkdir "$LOCK_DIR" 2>/dev/null; then
    if lock_is_stale; then
        log "Taking over the lock of an update that was cut off"
    else
        log "Another update is running (remove $LOCK_DIR if it is stale)"
        exit 1
    fi
fi
echo $$ > "$LOCK_DIR/pid"
trap 'rm -f "$PARTIAL" "$LOCK_DIR/pid"; rmdir "$LOCK_DIR"' EXIT

# Left by a run that couldn't put the database back (see give_up). Until someone
# has done it by hand, no later run may start, replace or update anything
UNDO_FAILED="$BACKUP_DIR/UNDO-FAILED.txt"
[ ! -e "$UNDO_FAILED" ] || fail "an earlier update couldn't be undone, so nothing is updated. $(cat "$UNDO_FAILED")"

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

# Runs "sh -c <arguments>" in the running backend. If it is stopped or keeps
# restarting (a container between two starts takes no commands), in a one-off
# container of the same image on the same data. Without any backend container, in
# a one-off container of the image the compose file names.
backend_sh() {
    if [ -z "$backend_cid" ]; then
        compose run --rm --no-deps -T --entrypoint sh backend -c "$@"
    elif [ "$(docker inspect -f '{{.State.Status}}' "$backend_cid")" = running ]; then
        docker exec "$backend_cid" sh -c "$@"
    else
        # Not "compose run": the compose file may name another image by now, perhaps a broken one
        docker run --rm --network none --volumes-from "$backend_cid" -e "DATABASE_URL=$database_url" \
            --user "$(docker inspect -f '{{.Config.User}}' "$backend_cid")" --entrypoint sh \
            "$(docker inspect -f '{{.Image}}' "$backend_cid")" -c "$@"
    fi
}

# True if the backend itself says that it is healthy, asked in its container
backend_answers() {
    # shellcheck disable=SC2016  # $0 (the Python code) is expanded by the container's sh
    docker exec "$(container_of backend)" sh -c \
        'if command -v hub >/dev/null 2>&1; then exec hub healthcheck; else exec python -c "$0"; fi' \
        'import urllib.request; urllib.request.urlopen("http://localhost:8000/health", timeout=5)' >/dev/null 2>&1
}

# Wait up to $HEALTH_TIMEOUT seconds for the backend's Docker healthcheck;
# leaves the last status in $status
wait_healthy() {
    local deadline=$(( $(date +%s) + HEALTH_TIMEOUT )) late
    while true; do
        late=""
        [ "$(date +%s)" -lt "$deadline" ] || late=yes
        status=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$(container_of backend)" 2>/dev/null)
        [ "$status" = "healthy" ] && return 0
        # An older compose file asks with Python, which the Go image doesn't have: Docker then calls a backend
        # unhealthy that isn't. So the backend is asked, too
        if { [ "$status" != "starting" ] || [ -n "$late" ]; } && backend_answers; then
            log "The backend answers that it is healthy, but Docker says \"$status\": the healthcheck in $compose_file doesn't fit it (take the one from docker-compose.yml)"
            return 0
        fi
        [ -z "$late" ] || return 1
        sleep 5
    done
}

# True if the service's container is missing or doesn't run the image that the
# compose file names ($2), as it was pulled last
needs_update() {
    local cid running wanted
    cid=$(container_of "$1")
    [ -z "$cid" ] && return 0
    running=$(docker inspect -f '{{.Image}}' "$cid")
    wanted=$(docker image inspect -f '{{.Id}}' "$2" 2>/dev/null) || return 0
    [ "$running" != "$wanted" ]
}

log "Checking for updates in $APP_DIR (project: ${COMPOSE_PROJECT_NAME:-default})"
compose pull --quiet $APP_SERVICES >>"$LOG_FILE" 2>&1 || fail "docker pull failed (network or registry login?)"

backend_image=$(wanted_image backend)
frontend_image=$(wanted_image frontend)
if [ -z "$backend_image" ] || [ -z "$frontend_image" ]; then
    fail "cannot read the images from $compose_file, not updating (try: ${COMPOSE[*]} config)"
fi

backend_cid=$(container_of backend) && frontend_cid=$(container_of frontend) \
    || fail "cannot look up the containers, not updating"
changed=""
needs_update backend "$backend_image" && changed="$changed backend"
needs_update frontend "$frontend_image" && changed="$changed frontend"
case "$changed" in *backend*) backend_changes=yes ;; *) backend_changes="" ;; esac

# Writes a backup to stdout: a consistent copy, also while the backend is writing. The Go backend has a command for it
# ("hub backup"), in the Python one its Python makes the copy. The container's sh looks which of the two it has.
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

# Makes a checked backup in the file $1, which is either the whole backup or left as it was
make_backup() {
    # Removed first: the rest of a run that was killed may still be writing to it
    rm -f "$PARTIAL"
    { backup_sqlite | gzip > "$PARTIAL" && backup_is_good "$PARTIAL" && mv "$PARTIAL" "$1"; } 2>>"$LOG_FILE"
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

# Back up the database: every night when it changed since the last backup, and always before an update
if [ -n "$backend_cid" ]; then
    database_url=$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$backend_cid" \
        | sed -n 's/^DATABASE_URL=//p' | head -n1)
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
    fail "database backup failed, not updating (reason in $LOG_FILE)"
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
fi

# The signing key never changes by itself; a copy next to the database backups, kept when it is new or different
key="$APP_DIR/data/signing-key.pem"
if [ -f "$key" ] && ! cmp -s "$key" "$BACKUP_DIR/signing-key.pem"; then
    cp "$key" "$BACKUP_DIR/signing-key.pem" && log "Signing key backed up to $BACKUP_DIR/signing-key.pem"
fi

if [ -z "$changed" ] && [ "$FORCE" -eq 0 ]; then
    # Nothing to install, but report a broken app (e.g. a backend crash-looping
    # after a change to .env) instead of calling it up to date
    if ! wait_healthy; then
        compose logs --tail 50 backend >>"$LOG_FILE" 2>&1
        fail "up to date, but the backend is not healthy (status: ${status:-unknown}); last logs in $LOG_FILE"
    fi
    log "Up to date"
    exit 0
fi
log "Updating:${changed:- (forced)}"

# Keep the running images as :previous, so pruning can't remove them and a
# rollback stays possible (see "Rolling back an update" in README_DOCKER.md).
# Named after the image in the compose file: that name leads back to them
rollback_images=""    # <image id>=<the name that stands for it again after a rollback>
keep_image() {
    local service=$1 wanted=$2 cid=$3 id previous
    case "$changed" in *"$service"*) ;; *) return 0 ;; esac
    [ -n "$cid" ] || return 0
    # A name that can't lead back to the old image: nothing has been stopped yet
    case "$wanted" in
        *@*|*:previous) fail "$wanted ($service in $compose_file) can't be undone if it is broken, not updating; name the image with a tag like :latest" ;;
    esac
    id=$(docker inspect -f '{{.Image}}' "$cid") && previous=$(previous_name "$wanted") \
        && docker tag "$id" "$previous" 2>>"$LOG_FILE" \
        || fail "the current $service image can't be kept, not updating (reason in $LOG_FILE)"
    log "Kept current $service image as $previous"
    rollback_images="$rollback_images $id=$wanted"
}
keep_image backend "$backend_image" "$backend_cid"
keep_image frontend "$frontend_image" "$frontend_cid"

# The database couldn't be put back. The backend stays stopped: an older version on a database that a newer one may
# have changed could do more harm, and what is in it now may still be needed
give_up() {
    local text="The database may not be as it was before the update, and the backend is stopped. The backup from just before the update: $backup"
    compose stop backend >>"$LOG_FILE" 2>&1
    echo "$text. Put it back by hand, then delete $UNDO_FAILED (README_DOCKER.md, \"Rolling back an update by hand\")." > "$UNDO_FAILED"
    fail "$1. THE ROLLBACK FAILED TOO. $(cat "$UNDO_FAILED") Reasons in $LOG_FILE"
}

# A broken update is undone at once: the hub is the login of every family app, so the family would be locked out of
# all of them until someone rolls back by hand. The previous images come back, and the database from just before the
# update (the new version may have changed it). The run still fails, so the Task Scheduler's mail tells about it.
roll_back() {
    local pair cid
    if [ -z "$changed" ]; then
        fail "$1; the images are the same as before, so look at $compose_file and .env (last logs in $LOG_FILE)"
    fi
    if [ -z "$rollback_images" ] || { [ -n "$backend_changes" ] && [ -z "$backend_cid" ]; }; then
        fail "$1; no previous version to go back to${backup:+ (database backup: $backup)}"
    fi
    log "$1: rolling back"
    if [ -n "$backend_changes" ]; then
        # Nothing may write to the database while it is put back
        compose stop backend >>"$LOG_FILE" 2>&1
        cid=$(container_of backend) || give_up "$1; the new backend can't be looked up"
        if [ -n "$cid" ] && [ "$(docker inspect -f '{{.State.Running}}' "$cid")" != false ]; then
            give_up "$1; the new backend can't be stopped"
        fi
    fi
    for pair in $rollback_images; do
        if docker tag "${pair%%=*}" "${pair#*=}" 2>>"$LOG_FILE"; then
            log "${pair#*=} is the previous image again"
        elif [ -n "$backend_changes" ]; then
            give_up "$1; the previous image can't be put back as ${pair#*=}"
        else
            fail "$1; the previous image can't be put back as ${pair#*=} (reason in $LOG_FILE)"
        fi
    done
    if [ -n "$backend_changes" ]; then
        restore_sqlite "$backup" >>"$LOG_FILE" 2>&1 || give_up "$1; the database can't be restored"
        log "Database restored from $backup"
    fi
    compose up -d $APP_SERVICES >>"$LOG_FILE" 2>&1
    compose restart frontend >>"$LOG_FILE" 2>&1
    if wait_healthy; then
        fail "$1; rolled back to the previous version, which is healthy (see $LOG_FILE)"
    fi
    compose logs --tail 50 backend >>"$LOG_FILE" 2>&1
    fail "$1; the rollback didn't help either (status: ${status:-unknown}); last logs in $LOG_FILE${backup:+, database backup: $backup}"
}

# From here on a closed terminal or Ctrl-C doesn't stop the script half way, with the hub down or an update nobody undoes
trap '' HUP INT TERM

# The backup above was made while the old backend ran. What was written since then would be lost by a rollback, so the
# backend is stopped first and the backup made once more, from the old image
if [ -n "$backend_changes" ] && [ -n "$backend_cid" ]; then
    log "Stopping the backend; don't switch anything off now (up to $(( HEALTH_TIMEOUT / 30 + 1 )) minutes)"
    if ! docker stop "$backend_cid" >>"$LOG_FILE" 2>&1 || ! make_backup "$backup"; then
        docker start "$backend_cid" >>"$LOG_FILE" 2>&1
        compose restart frontend >>"$LOG_FILE" 2>&1
        wait_healthy || fail "database backup failed, not updating; the backend was started again, but isn't healthy (status: ${status:-unknown}, reason in $LOG_FILE)"
        fail "database backup failed, not updating; the backend runs as before (reason in $LOG_FILE)"
    fi
fi

compose up -d $APP_SERVICES >>"$LOG_FILE" 2>&1 || roll_back "docker compose up failed"
# nginx resolves the backend's address once at startup; a recreated backend may have a new one
# (also without a new image: after an edit of the compose file)
if [ "$(container_of backend)" != "$backend_cid" ]; then
    compose restart frontend >>"$LOG_FILE" 2>&1 || roll_back "restarting frontend failed"
fi

if ! wait_healthy; then
    compose logs --tail 50 backend >>"$LOG_FILE" 2>&1
    roll_back "backend not healthy after ${HEALTH_TIMEOUT}s (status: ${status:-unknown})"
fi

# Remove superseded (dangling) images to save disk space
docker image prune -f >/dev/null 2>&1

log "Update complete, backend healthy"
