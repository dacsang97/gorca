#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)
feed="$script_dir/release-feed.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"

export GITHUB_REPOSITORY=owner/gorca VERSION=2.10.0
base="https://github.com/$GITHUB_REPOSITORY/releases/download/v$VERSION"

# configure points mygo.json at the repository's releases and drops the old feed URL.
printf '{"version":"%s","updates":{"url":"https://old.example.test/releases"}}\n' "$VERSION" > mygo.json
DESKTOP_UPDATE_PUBLIC_KEY=$' pub\nkey ' TARGET=windows-amd64 bash "$feed" configure
jq -e --arg repo "$GITHUB_REPOSITORY" '.updates == {github:$repo, publicKey:"pubkey", deltas:1}' mygo.json > /dev/null
if DESKTOP_UPDATE_PUBLIC_KEY=k TARGET=linux-amd64 bash "$feed" configure 2> /dev/null; then
  echo 'configure accepted an unsupported platform' >&2
  exit 1
fi
if GITHUB_REPOSITORY='not a repo' DESKTOP_UPDATE_PUBLIC_KEY=k TARGET=windows-amd64 bash "$feed" configure 2> /dev/null; then
  echo 'configure accepted a malformed repository' >&2
  exit 1
fi

signature=$(printf '%086d==' 0 | tr '0' 'A')
for target in darwin-arm64 windows-amd64; do
  dir="artifacts/$target"
  mkdir -p "$dir"
  case "$target" in
    darwin-arm64) installer="gorca-$VERSION-arm64.dmg" ;;
    windows-amd64) installer="gorca-setup-$VERSION-amd64.exe" ;;
  esac
  archive="gorca-$VERSION-$target.tar.gz"
  printf 'installer' > "$dir/$installer"
  printf 'full archive' > "$dir/$archive"
  jq -n --arg version "$VERSION" --arg url "$base/$archive" \
    --arg signature "$signature" '{version:$version,url:$url,size:12,signature:$signature}' \
    > "$dir/update-$target.json"
done
bash "$feed" verify

mac=artifacts/darwin-arm64
manifest="$mac/update-darwin-arm64.json"
delta="gorca-2.9.0-to-$VERSION-darwin-arm64.delta"
printf 'patch' > "$mac/$delta"
jq --arg delta "$base/$delta" '.deltas = [{from:"2.9.0",url:$delta,size:5,signature:.signature}]' "$manifest" > valid.json
cp valid.json "$manifest"
bash "$feed" verify

reject() {
  if bash "$feed" verify > rejection 2>&1; then
    echo "verify accepted $1" >&2
    exit 1
  fi
  grep -Fq "$2" rejection
  cp valid.json "$manifest"
  printf 'patch' > "$mac/$delta"
}
jq '.url |= sub("/v2.10.0/"; "/v2.9.0/")' valid.json > "$manifest"
reject 'an archive on another release' 'does not match the signed build'
jq '.url = "https://pub.example.r2.dev/releases/gorca-2.10.0-darwin-arm64.tar.gz"' valid.json > "$manifest"
reject 'an archive outside GitHub Releases' 'does not match the signed build'
jq '.deltas[0].url |= sub("/releases/"; "/elsewhere/")' valid.json > "$manifest"
reject 'a delta outside the release' 'does not match the signed build'
jq '.size = 13' valid.json > "$manifest"
reject 'an archive with the wrong size' 'does not match the signed build'
jq '.signature = "unsigned"' valid.json > "$manifest"
reject 'a malformed signature' 'does not match the signed build'
printf 'wrong size' > "$mac/$delta"
reject 'a delta with the wrong size' 'Incorrect delta size'
rm "$mac/$delta"
reject 'a delta with no package artifact' 'Missing delta'
rm "$mac/gorca-$VERSION-arm64.dmg"
reject 'a release with no installer' 'Missing manifest, archive or installer'
printf 'installer' > "$mac/gorca-$VERSION-arm64.dmg"

# bridge copies only the manifests to the legacy feed, and skips without storage.
bash "$feed" bridge | grep -Fq 'skipping the bridge'
export DESKTOP_STORAGE_ENDPOINT=https://storage.example.test DESKTOP_STORAGE_BUCKET=fixture
export AWS_ACCESS_KEY_ID=fixture AWS_SECRET_ACCESS_KEY=fixture AWS_LOG="$work/uploads"
export PATH="$work/bin:$PATH"
mkdir bin
cat > bin/aws <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1 $2" == 's3 cp' && -s "$3" && "$4" == s3://fixture/releases/* ]]
printf '%s %s\n' "$3" "$4" >> "$AWS_LOG"
EOF
chmod +x bin/aws
bash "$feed" bridge
printf '%s\n' \
  'artifacts/darwin-arm64/update-darwin-arm64.json s3://fixture/releases/update-darwin-arm64.json' \
  'artifacts/windows-amd64/update-windows-amd64.json s3://fixture/releases/update-windows-amd64.json' > expected
cmp expected "$AWS_LOG"
if DESKTOP_STORAGE_ENDPOINT=http://storage.example.test bash "$feed" bridge 2> /dev/null; then
  echo 'bridge accepted a plain-HTTP storage endpoint' >&2
  exit 1
fi

echo 'release feed checks passed'
