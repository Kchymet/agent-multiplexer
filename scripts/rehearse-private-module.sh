#!/usr/bin/env bash
# GSR-061. Run from the repo root with a prefilled public Go download cache.
set -euo pipefail
public=${1:?pass an absolute path to a local Go cache/download directory}
[[ $public == /* && -d $public ]]
base=$(git rev-parse --verify HEAD)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/gsr061.XXXXXXXX")
trap 'chmod -R u+w "$tmp" && rm -rf "$tmp"' EXIT
tmp=$(cd "$tmp" && pwd -P)
mkdir "$tmp/src" "$tmp/home" "$tmp/consumer"
git bundle create "$tmp/history.bundle" refs/tags/harnessproto/v0.1.0 refs/tags/harnessproto/v0.2.0
git archive "$base" | tar -xf - -C "$tmp/src"

# Drop ambient credentials, Go settings, Git config, proxies and workspaces.
env -i PATH="$PATH" HOME="$tmp/home" TMPDIR="$tmp" LC_ALL=C \
    GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_ALLOW_PROTOCOL=file \
    GIT_TERMINAL_PROMPT=0 GOENV=off GOWORK=off GOTOOLCHAIN=local \
    GOCACHE="$tmp/build" GOMODCACHE="$tmp/modules" GOPROXY=off \
    GOSUMDB=off GOVCS='*:off' bash -eu -o pipefail -s "$tmp" "$public" "$base" <<'REHEARSE'
tmp=$1
repo=github.com/gwynlith/agent-multiplexer
mod=$repo/harnessproto
old=github.com/kchymet/agent-multiplexer/harnessproto
cd "$tmp/src"
printf 'Producer input %s\n' "$3"
grep -Fx "module $old" harnessproto/go.mod
# Include tests, generated notices and runtime first-party checks.
find . -type f \( -name '*.go' -o -name go.mod -o -name THIRD_PARTY_NOTICES.txt \) \
    -exec perl -pi -e "s|\\Q$old\\E|$mod|g" {} +
find . -type f \( -name '*.go' -o -name go.mod -o -name THIRD_PARTY_NOTICES.txt \) \
    -exec sh -c 'pattern=$1; shift; grep -ilF "$pattern" "$@" || test $? = 1' sh "$old" {} + > "$tmp/stale"
test ! -s "$tmp/stale"
grep -Fx 'module amux' go.mod
grep -Fx "module $mod" harnessproto/go.mod
grep -Fx "replace $mod => ./harnessproto" go.mod
if grep -Fi '/agent-multiplexer/harnessproto ' go.sum; then
    echo 'Unexpected published dependency under a local replace' >&2
    exit 1
fi
(cd harnessproto && go test -mod=readonly ./...)
(
    export GOPROXY="file://$2"
    test "$(go list -mod=readonly -m -f '{{.Version}} {{.Replace.Dir}}' "$mod")" = "v0.0.0 $PWD/harnessproto"
    go build -mod=readonly ./...
    go test -mod=readonly ./internal/licenses/...
    go mod verify
)

# A reproducible fixture descended from the real nested tags.
git init -q -b fixture --object-format=sha1
git fetch -q "$tmp/history.bundle" 'refs/tags/*:refs/tags/*'
test "$(git rev-parse 'harnessproto/v0.1.0^{}')" = d2fe93e070b32fc217207bc0341f7b0d4ed72715
test "$(git rev-parse 'harnessproto/v0.2.0^{}')" = 99f1a71cf65d6004bf132773c7d17a30e591c910
git merge-base --is-ancestor harnessproto/v0.1.0 harnessproto/v0.2.0
git update-ref HEAD 'harnessproto/v0.2.0^{}'
git add -f harnessproto LICENSE
export GIT_AUTHOR_NAME=fixture GIT_AUTHOR_EMAIL=fixture@example.invalid
export GIT_COMMITTER_NAME=$GIT_AUTHOR_NAME GIT_COMMITTER_EMAIL=$GIT_AUTHOR_EMAIL
export GIT_AUTHOR_DATE=2026-12-31T23:00:00Z GIT_COMMITTER_DATE=2026-12-31T23:00:00Z
git commit -qm 'GSR-061 offline fixture'
sha=$(git rev-parse HEAD)
printf 'Synthetic producer %s\n' "$sha"

cd "$tmp/consumer"
export GOMODCACHE="$tmp/clean"
go mod init example.invalid/consumer
cat > main.go <<GO
package main
import hp "$mod"
func main() { _ = hp.MuxMsg{} }
GO

# Only the acquisition step knows the mapping. Git rejects any non-file
# transport even if the rewrite misses. No remote proxy or checksum lookup.
(
    export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$tmp/src.insteadOf"
    export GIT_CONFIG_VALUE_0="https://$repo"
    export GOPRIVATE="$repo" GONOPROXY="$repo" GONOSUMDB="$repo" GOVCS="$repo:git,*:off"
    if git ls-remote https://github.com/invalid/unmapped 2>"$tmp/denied"; then exit 1; fi
    grep -qF "transport 'https' not allowed" "$tmp/denied"
    git clone -q --no-checkout "https://$repo" "$tmp/checkout"
    git -C "$tmp/checkout" checkout -q --detach "$sha"
    test "$(git -C "$tmp/checkout" rev-parse HEAD)" = "$sha"
    go mod download -json "$mod@$sha" > "$tmp/download.json" || {
        cat "$tmp/download.json" >&2
        exit 1
    }
)
grep -F "\"Hash\": \"$sha\"" "$tmp/download.json"
version=$(sed -n 's/.*"Version": "\([^"]*\)".*/\1/p' "$tmp/download.json")
test "$version" = "v0.2.1-0.20261231230000-${sha:0:12}"
echo "$version"
go mod edit -require="$mod@$version"
go mod tidy
test -z "$(go list -m -f '{{if .Replace}}unexpected{{end}}' "$mod")"
python3 - "$tmp" "$mod" "$version" <<'PY'
import base64, hashlib, json, pathlib, sys, zipfile

tmp, mod, version = sys.argv[1:]
root = pathlib.Path(tmp)
info = json.loads((root / "download.json").read_text())
assert info["Path"] == mod and info["Version"] == version
metadata = json.loads(pathlib.Path(info["Info"]).read_bytes())
assert metadata["Version"] == version and metadata["Time"] == "2026-12-31T23:00:00Z"
for field in ("VCS", "URL", "Subdir", "Hash"):
    assert metadata["Origin"][field] == info["Origin"][field]
assert info["Origin"]["Subdir"] == "harnessproto"
assert info["Origin"]["URL"] == "https://" + mod.rsplit("/", 1)[0]
for key in ("Info", "GoMod", "Zip"):
    data = pathlib.Path(info[key]).read_bytes()
    print(key, len(data), hashlib.sha256(data).hexdigest())
print(metadata)
prefix = mod + "@" + version + "/"

# Independently reproduce Go's h1 directory hash over sorted file names.
def h1(files):
    digest = hashlib.sha256()
    for name in sorted(files):
        digest.update((hashlib.sha256(files[name]).hexdigest() + "  " + name + "\n").encode())
    return "h1:" + base64.b64encode(digest.digest()).decode()

with zipfile.ZipFile(info["Zip"]) as archive:
    files = {name: archive.read(name) for name in archive.namelist()}
assert all(name.startswith(prefix) for name in files)
assert files[prefix + "LICENSE"] == (root / "checkout/LICENSE").read_bytes()
gomod = (root / "checkout/harnessproto/go.mod").read_bytes()
assert files[prefix + "go.mod"] == pathlib.Path(info["GoMod"]).read_bytes() == gomod
assert info["Sum"] == h1(files)
assert info["GoModSum"] == h1({"go.mod": gomod})
sums = pathlib.Path("go.sum").read_text()
assert sums.splitlines() == [f"{mod} {version} {info['Sum']}", f"{mod} {version}/go.mod {info['GoModSum']}"]
print(sums, end="")
PY
go mod verify
go build -mod=readonly ./...
REHEARSE
