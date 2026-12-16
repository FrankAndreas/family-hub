#!/usr/bin/env bash
# Checks that every Python backend test has a Go counterpart: for each `def test_foo_bar` in tests/*.py a Go
# `func TestFooBar` somewhere in backend-go (letter case aside, for Go's initialisms), or a line in
# backend-go/parity-exceptions.txt, which is one of
#   tests/<file>.py::<test> = <TestName>   the Go test has this other name (it must exist)
#   tests/<file>.py::<test>  <reason>      there is none, and why
# Parametrised tests count once (one def), so pytest collects more. A line that is no longer needed fails too.
#   scripts/test-parity.sh
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
exceptions="$root/backend-go/parity-exceptions.txt"

# test_foo_bar -> TestFooBar
go_name() {
    local name="${1#test_}" out="Test" part parts
    IFS=_ read -ra parts <<<"$name"
    for part in "${parts[@]}"; do
        out+="${part^}"
    done
    printf '%s\n' "$out"
}

# A test that is skipped or not built proves nothing
if grep -rnE '\.Skip(f|Now)?\(|^//go:build|^// \+build' "$root/backend-go" --include='*_test.go'; then
    echo "a Go test is skipped, or built only sometimes (see above)" >&2
    exit 1
fi
if find "$root/backend-go" -name '*_test.go' | sed 's/_test\.go$//' \
    | grep -E '/[._][^/]*$|/testdata/|_(linux|windows|darwin|freebsd|amd64|arm64|arm|386)$'; then
    echo "a Go test file is never built, or only on some systems (see above)" >&2
    exit 1
fi
go_tests="$(grep -rhoE '^func Test[A-Za-z0-9_]+\(t \*testing\.T\)' "$root/backend-go" --include='*_test.go' \
    | sed -E 's/^func (Test[A-Za-z0-9_]+).*/\1/' | sort -u)"

problems=0
problem() {
    echo "$1"
    problems=$((problems + 1))
}

declare -A other_name=() without=()
while read -r id rest; do
    case "$id" in '' | '#'*) continue ;; esac
    if [ -n "${other_name[$id]:-}${without[$id]:-}" ]; then
        problem "listed twice: $id"
    elif ! grep -qE "^(async )?def ${id##*::}\(" "$root/${id%%::*}" 2>/dev/null; then
        problem "stale line: $id (no such Python test)"
    elif [[ "$rest" == "= "* ]]; then
        other_name[$id]="${rest#= }"
    elif [ -n "$rest" ]; then
        without[$id]="$rest"
    else
        problem "no reason: $id"
    fi
done <"$exceptions"

checked=0
for file in "$root"/tests/test_*.py; do
    while read -r test; do
        checked=$((checked + 1))
        id="tests/$(basename "$file")::$test"
        name="$(go_name "$test")"
        if grep -qixF "$name" <<<"$go_tests"; then
            if [ -n "${other_name[$id]:-}${without[$id]:-}" ]; then
                problem "needless line: $id (there is a Go $name)"
            fi
        elif [ -n "${other_name[$id]:-}" ]; then
            grep -qxF "${other_name[$id]}" <<<"$go_tests" || problem "missing: $id (no Go ${other_name[$id]})"
        elif [ -z "${without[$id]:-}" ]; then
            problem "missing: $id (no Go $name, and no line in parity-exceptions.txt)"
        fi
    done < <(grep -oE '^(async )?def test_[A-Za-z0-9_]+' "$file" | sed -E 's/^(async )?def //' | sort -u)
done

if [ "$checked" -eq 0 ]; then
    echo "no Python tests found in $root/tests" >&2
    exit 1
fi
if [ "$problems" -gt 0 ]; then
    echo "$problems problem(s); $checked Python tests checked" >&2
    exit 1
fi
echo "parity ok: $checked Python tests (${#other_name[@]} under another name, ${#without[@]} without a Go test)"
