#!/usr/bin/env bash
#
# DDUP v2 one-command build & install script.
#
# Repository facts mirrored here (see cmd/ddup-app/mygo.json and go.mod):
#   App name/bundle:    DDUP -> DDUP.app
#   Bundle identifier:  dev.ddup.app
#   App version:        0.2.0 (also injected via -X main.appVersion)
#   Minimum macOS:      13.0 (MyGo/Go 1.27 minimum)
#   Icon:               cmd/ddup-app/assets/icon.png (mygo.json "assets/icon.png")
#   Frontend:           web/ built with Bun; staged into the app build dir
#   CLI:                ./cmd/ddup (version injected via -X main.version)
#   Desktop app:        ./cmd/ddup-app (MyGo production build flags)
#
# App builds stage sources and the Vite bundle into a private directory under
# cmd/.ddup-app-build.XXXXXX, so the tracked cmd/ddup-app/dist is never touched.
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

APP_SRC_REL="cmd/ddup-app"
CLI_SRC_REL="cmd/ddup"
WEB_DIR="$ROOT/web"
MYGO_JSON="$ROOT/$APP_SRC_REL/mygo.json"
DEFAULT_APP_DIR="/Applications"
DEFAULT_STAGING_DIR="$ROOT/dist" # ignored by the repo's /dist/ gitignore rule
FALLBACK_APP_NAME="DDUP"
FALLBACK_APP_IDENTIFIER="dev.ddup.app"
FALLBACK_APP_VERSION="0.2.0"
FALLBACK_ICON_REL="assets/icon.png"
FALLBACK_MIN_MACOS="13.0"
APP_EXECUTABLE="ddup-app"

# Mutable state.
BUILD_ONLY=0
CLI_ONLY=0
DRY_RUN=0
UNINSTALL=0
STAGING_DIR=""
STAGING_DIR_SET=0
CLI_DIR=""
CLI_DIR_SET=0
PREFIX=""
PREFIX_SET=0
APP_DIR=""
APP_DIR_SET=0

APP_NAME="$FALLBACK_APP_NAME"
APP_IDENTIFIER="$FALLBACK_APP_IDENTIFIER"
APP_VERSION="$FALLBACK_APP_VERSION"
APP_ICON_REL="$FALLBACK_ICON_REL"
APP_BUNDLE_NAME="$APP_NAME.app"
APP_ICON_SRC="$ROOT/$APP_SRC_REL/$APP_ICON_REL"
MIN_MACOS="$FALLBACK_MIN_MACOS"

VERSION=""
COMMIT=""

# Cleanup/rollback state shared with the EXIT/HUP/INT/TERM traps.
TMP_ROOT=""
APP_BUILD_STAGE=""
APP_STAGING_COPY=""
APP_BACKUP_PATH=""
APP_DEST_PATH=""
APP_SUDO=0
APP_LOCK_DIR=""
APP_LOCK_SUDO=0
DIR_SUDO=0

info() {
  printf '==> %s\n' "$*"
}

warn() {
  printf 'warning: %s\n' "$*" >&2
}

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
DDUP v2 build & install script

Usage:
  scripts/install.sh [options]

Modes:
  (default)          Build and install: the ddup CLI goes to ~/.local/bin/ddup
                     and, on macOS, DDUP.app goes to /Applications/DDUP.app.
                     Any running DDUP.app is asked to quit before the bundle is
                     replaced; it is not relaunched.
  --build-only       Build ddup and (on macOS) DDUP.app into a staging directory
                     and stop there. Nothing is installed to system/user target
                     directories and running apps are not stopped or restarted.
  --uninstall        Remove the installed CLI and, unless --cli-only is given,
                     DDUP.app. User config (~/.config/ddup) and state (~/.ddup)
                     are left untouched.
  --dry-run          Print the plan without building, installing, or removing
                     anything.

Options:
  --staging-dir DIR  Build output directory. With --build-only the directory is
                     kept for inspection and defaults to <repo>/dist. In install
                     mode, DIR stages the build outputs and is kept when given;
                     otherwise a temporary directory is used and removed on exit.
                     In install mode DIR must be distinct from --app-dir and
                     --cli-dir. Existing staging outputs are replaced only after
                     a successful build.
  --cli-only         Build/install only the ddup CLI; skip the web frontend and
                     DDUP.app. Alias: --no-app.
  --no-app           Alias for --cli-only.
  --cli-dir DIR      Install the CLI binary as DIR/ddup (default: ~/.local/bin).
  --prefix DIR       Install the CLI binary as DIR/bin/ddup. Mutually exclusive
                     with --cli-dir.
  --app-dir DIR      Install DDUP.app into DIR (default: /Applications).
  -h, --help         Show this help and exit.

Build outputs:
  <staging>/ddup         CLI binary (version from `git describe --tags --always --dirty`)
  <staging>/DDUP.app     macOS app bundle (macOS only, unless --cli-only)

Requirements:
  go                     Always required for building.
  bun                    Required when building DDUP.app (web frontend).
  sips, iconutil,        Required when building DDUP.app on macOS (Xcode
  codesign, xattr,       Command Line Tools); the app bundle is ad-hoc signed.
  plutil, ditto

Examples:
  scripts/install.sh
  scripts/install.sh --build-only
  scripts/install.sh --build-only --staging-dir /tmp/ddup-stage
  scripts/install.sh --cli-only --prefix ~/.local
  scripts/install.sh --dry-run
  scripts/install.sh --uninstall --dry-run
EOF
}

cleanup() {
  local status=$?
  if [[ -n "${APP_STAGING_COPY:-}" ]]; then
    run_maybe_sudo "${APP_SUDO:-0}" rm -rf "$APP_STAGING_COPY" 2>/dev/null || true
  fi
  if [[ -n "${APP_BACKUP_PATH:-}" && -e "$APP_BACKUP_PATH" ]]; then
    if [[ -n "${APP_DEST_PATH:-}" && ! -e "$APP_DEST_PATH" && ! -L "$APP_DEST_PATH" ]]; then
      printf 'warning: restoring previous %s from backup\n' "$APP_BUNDLE_NAME" >&2
      if ! run_maybe_sudo "${APP_SUDO:-0}" mv -n "$APP_BACKUP_PATH" "$APP_DEST_PATH" 2>/dev/null; then
        printf 'warning: could not restore %s automatically; backup remains at %s\n' "$APP_BUNDLE_NAME" "$APP_BACKUP_PATH" >&2
      fi
    elif [[ -n "${APP_DEST_PATH:-}" ]]; then
      printf 'warning: previous %s backup remains at %s\n' "$APP_BUNDLE_NAME" "$APP_BACKUP_PATH" >&2
    fi
  fi
  if [[ -n "${APP_BUILD_STAGE:-}" && -d "${APP_BUILD_STAGE:-}" ]]; then
    rm -rf "$APP_BUILD_STAGE" 2>/dev/null || true
  fi
  if [[ -n "${APP_LOCK_DIR:-}" && -d "${APP_LOCK_DIR:-}" ]]; then
    run_maybe_sudo "${APP_LOCK_SUDO:-0}" rmdir "$APP_LOCK_DIR" 2>/dev/null || true
  fi
  if [[ -n "${TMP_ROOT:-}" && -d "$TMP_ROOT" ]]; then
    rm -rf "$TMP_ROOT" 2>/dev/null || true
  fi
  return "$status"
}

run_maybe_sudo() {
  local use_sudo="$1"
  shift
  if [[ "$use_sudo" == "1" ]]; then
    sudo "$@"
  else
    "$@"
  fi
}

require_sudo_if_needed() {
  local use_sudo="$1"
  if [[ "$use_sudo" == "1" ]] && ! command -v sudo >/dev/null 2>&1; then
    die "install target is not writable and sudo is not available"
  fi
}

strip_trailing_slash() {
  local p="$1"
  while [[ "$p" != "/" && "$p" == */ ]]; do
    p="${p%/}"
  done
  printf '%s\n' "$p"
}

expand_tilde() {
  local p="$1"
  case "$p" in
    "~")
      printf '%s\n' "${HOME:-}"
      ;;
    "~/"*)
      printf '%s/%s\n' "${HOME:-}" "${p#\~/}"
      ;;
    *)
      printf '%s\n' "$p"
      ;;
  esac
}

normalize_dir() {
  local p="$1"
  case "$p" in
    /*)
      printf '%s\n' "$p"
      ;;
    *)
      printf '%s/%s\n' "$PWD" "$p"
      ;;
  esac
}

# lexical_normalize_path collapses `.` and `..` segments in an absolute path
# without touching the filesystem, so paths such as `missing/../cmd` normalize
# to `/.../cmd` before symlink resolution.
lexical_normalize_path() {
  local rest="$1"
  local out=""
  local comp
  while [[ -n "$rest" ]]; do
    if [[ "$rest" == */* ]]; then
      comp="${rest%%/*}"
      rest="${rest#*/}"
    else
      comp="$rest"
      rest=""
    fi
    case "$comp" in
      "" | ".")
        ;;
      "..")
        if [[ -n "$out" ]]; then
          out="${out%/*}"
        fi
        ;;
      *)
        out="${out}/${comp}"
        ;;
    esac
  done
  if [[ -z "$out" ]]; then
    printf '/\n'
  else
    printf '%s\n' "$out"
  fi
}

# canonicalize_path lexically normalizes `.`/`..`, resolves the deepest existing
# ancestor with `cd -P` (so symlinks such as /tmp -> /private/tmp compare
# equal), and re-appends any not-yet-existing path components.
canonicalize_path() {
  local input="$1"
  if [[ "$input" != /* ]]; then
    input="$PWD/$input"
  fi
  local path
  path="$(lexical_normalize_path "$input")"
  local suffix=""
  local base parent
  while [[ ! -e "$path" && ! -L "$path" ]]; do
    base="$(basename "$path")"
    suffix="/$base$suffix"
    parent="$(dirname "$path")"
    if [[ "$parent" == "$path" ]]; then
      break
    fi
    path="$parent"
  done
  local resolved
  if [[ -d "$path" ]]; then
    if resolved="$(cd -P "$path" 2>/dev/null && pwd -P)"; then
      if [[ "$resolved" == "/" ]]; then
        printf '/%s\n' "${suffix#/}"
      else
        printf '%s%s\n' "$resolved" "$suffix"
      fi
    else
      printf '%s%s\n' "$path" "$suffix"
    fi
    return 0
  fi
  base="$(basename "$path")"
  parent="$(dirname "$path")"
  if resolved="$(cd -P "$parent" 2>/dev/null && pwd -P)"; then
    if [[ "$resolved" == "/" ]]; then
      printf '/%s%s\n' "$base" "$suffix"
    else
      printf '%s/%s%s\n' "$resolved" "$base" "$suffix"
    fi
  else
    printf '%s%s\n' "$path" "$suffix"
  fi
}

json_field() {
  local key="$1"
  if command -v plutil >/dev/null 2>&1; then
    local value
    if value="$(plutil -extract "$key" raw -o - "$MYGO_JSON" 2>/dev/null)" && [[ -n "$value" ]]; then
      printf '%s\n' "$value"
      return 0
    fi
  fi
  sed -n 's/.*"'"$key"'"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$MYGO_JSON" | head -n 1
}

load_app_metadata() {
  [[ -f "$MYGO_JSON" ]] || die "missing $MYGO_JSON (expected a DDUP checkout)"
  local name identifier version icon min
  name="$(json_field name)"
  identifier="$(json_field identifier)"
  version="$(json_field version)"
  icon="$(json_field icon)"
  APP_NAME="${name:-$FALLBACK_APP_NAME}"
  APP_IDENTIFIER="${identifier:-$FALLBACK_APP_IDENTIFIER}"
  APP_VERSION="${version:-$FALLBACK_APP_VERSION}"
  APP_ICON_REL="${icon:-$FALLBACK_ICON_REL}"
  APP_BUNDLE_NAME="$APP_NAME.app"
  APP_ICON_SRC="$ROOT/$APP_SRC_REL/$APP_ICON_REL"

  MIN_MACOS="$FALLBACK_MIN_MACOS"
  min=""
  if command -v plutil >/dev/null 2>&1; then
    min="$(plutil -extract macos.minimumSystemVersion raw -o - "$MYGO_JSON" 2>/dev/null || true)"
  fi
  if [[ -z "$min" ]]; then
    min="$(sed -n 's/.*"minimumSystemVersion"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$MYGO_JSON" | head -n 1 || true)"
  fi
  if [[ -n "$min" ]]; then
    MIN_MACOS="$min"
  fi
}

load_git_version() {
  VERSION="$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || true)"
  COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || true)"
  if [[ -z "$VERSION" ]]; then
    VERSION="2.0.0-dev"
  fi
  if [[ -z "$COMMIT" ]]; then
    COMMIT="unknown"
  fi
}

ensure_tmp_root() {
  if [[ -z "$TMP_ROOT" ]]; then
    local base="${TMPDIR:-/tmp}"
    base="${base%/}"
    [[ -n "$base" ]] || base="/tmp"
    TMP_ROOT="$(mktemp -d "$base/ddup-install.XXXXXX")" || die "cannot create a temporary directory under $base"
  fi
}

prepare_writable_dir() {
  local dir="$1"
  DIR_SUDO=0
  if [[ -d "$dir" ]]; then
    if [[ ! -w "$dir" ]]; then
      DIR_SUDO=1
      require_sudo_if_needed 1
    fi
    return 0
  fi
  if mkdir -p "$dir" 2>/dev/null && [[ -w "$dir" ]]; then
    return 0
  fi
  info "Creating $dir with sudo"
  require_sudo_if_needed 1
  sudo mkdir -p "$dir"
  DIR_SUDO=1
}

dir_writable_for_plan() {
  local dir="$1"
  while [[ ! -e "$dir" ]]; do
    local parent
    parent="$(dirname "$dir")"
    if [[ "$parent" == "$dir" ]]; then
      break
    fi
    dir="$parent"
  done
  [[ -d "$dir" && -w "$dir" ]]
}

warn_if_not_on_path() {
  local dir="$1"
  case ":${PATH:-}:" in
    *":$dir:"*)
      ;;
    *)
      warn "$dir is not on your PATH; add it with: export PATH=\"$dir:\$PATH\""
      ;;
  esac
}

check_toolchains() {
  local need_app="$1"
  if ! command -v go >/dev/null 2>&1; then
    die "required tool 'go' not found (install Go 1.27+ from https://go.dev/dl/)"
  fi
  if [[ "$need_app" != "1" ]]; then
    return 0
  fi
  if ! command -v bun >/dev/null 2>&1; then
    die "required tool 'bun' not found (install Bun from https://bun.sh to build the web frontend; or pass --cli-only)"
  fi
  local host
  host="$(uname -s)"
  if [[ "$host" != "Darwin" ]]; then
    die "DDUP.app can only be built on macOS (host is $host); pass --cli-only/--no-app to build just the CLI"
  fi
  local tool
  for tool in sips iconutil codesign xattr plutil ditto; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      die "required macOS tool '$tool' not found (install Xcode Command Line Tools: xcode-select --install)"
    fi
  done
  [[ -f "$APP_ICON_SRC" ]] || die "app icon not found at $APP_ICON_SRC (from cmd/ddup-app/mygo.json icon)"
  [[ -f "$WEB_DIR/package.json" ]] || die "missing $WEB_DIR/package.json"
}

build_cli() {
  local out="$1"
  info "Building ddup CLI ($VERSION, commit $COMMIT)"
  (
    cd "$ROOT"
    CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X main.version=$VERSION" \
      -o "$out" "./$CLI_SRC_REL"
  )
}

build_frontend() {
  local dist_dir="$1"
  if [[ ! -d "$WEB_DIR/node_modules" ]]; then
    info "Installing web dependencies with bun"
    if [[ -f "$WEB_DIR/bun.lock" || -f "$WEB_DIR/bun.lockb" ]]; then
      (cd "$WEB_DIR" && bun install --frozen-lockfile --no-save)
    else
      (cd "$WEB_DIR" && bun install --no-save)
    fi
  fi
  info "Building web frontend into staged dist"
  rm -rf "$dist_dir"
  (cd "$WEB_DIR" && bun x vite build --outDir "$dist_dir" --emptyOutDir)
  [[ -s "$dist_dir/index.html" ]] || die "frontend build did not produce $dist_dir/index.html"
}

generate_icns() {
  local out="$1"
  local iconset="$TMP_ROOT/$APP_NAME.iconset"
  rm -rf "$iconset"
  mkdir -p "$iconset"
  info "Rendering $APP_NAME.icns from $APP_ICON_SRC"
  sips -z 16 16 "$APP_ICON_SRC" --out "$iconset/icon_16x16.png" >/dev/null
  sips -z 32 32 "$APP_ICON_SRC" --out "$iconset/icon_16x16@2x.png" >/dev/null
  sips -z 32 32 "$APP_ICON_SRC" --out "$iconset/icon_32x32.png" >/dev/null
  sips -z 64 64 "$APP_ICON_SRC" --out "$iconset/icon_32x32@2x.png" >/dev/null
  sips -z 128 128 "$APP_ICON_SRC" --out "$iconset/icon_128x128.png" >/dev/null
  sips -z 256 256 "$APP_ICON_SRC" --out "$iconset/icon_128x128@2x.png" >/dev/null
  sips -z 256 256 "$APP_ICON_SRC" --out "$iconset/icon_256x256.png" >/dev/null
  sips -z 512 512 "$APP_ICON_SRC" --out "$iconset/icon_256x256@2x.png" >/dev/null
  sips -z 512 512 "$APP_ICON_SRC" --out "$iconset/icon_512x512.png" >/dev/null
  sips -z 1024 1024 "$APP_ICON_SRC" --out "$iconset/icon_512x512@2x.png" >/dev/null
  iconutil -c icns "$iconset" -o "$out"
  [[ -s "$out" ]] || die "iconutil did not produce $out"
}

write_info_plist() {
  local path="$1"
  local executable="$2"
  cat >"$path" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>${APP_NAME}</string>
	<key>CFBundleDisplayName</key>
	<string>${APP_NAME}</string>
	<key>CFBundleIdentifier</key>
	<string>${APP_IDENTIFIER}</string>
	<key>CFBundleVersion</key>
	<string>${APP_VERSION}</string>
	<key>CFBundleShortVersionString</key>
	<string>${APP_VERSION}</string>
	<key>CFBundleExecutable</key>
	<string>${executable}</string>
	<key>CFBundleIconFile</key>
	<string>${APP_NAME}.icns</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>LSMinimumSystemVersion</key>
	<string>${MIN_MACOS}</string>
	<key>NSPrincipalClass</key>
	<string>NSApplication</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSSupportsAutomaticGraphicsSwitching</key>
	<true/>
</dict>
</plist>
EOF
  plutil -lint "$path" >/dev/null
}

build_app() {
  local app="$1"
  local cli_bin="$2"
  local contents="$app/Contents"
  mkdir -p "$contents/MacOS" "$contents/Resources" || die "cannot create $app"

  APP_BUILD_STAGE="$(mktemp -d "$ROOT/cmd/.ddup-app-build.XXXXXX")" || die "cannot create temporary app build stage under $ROOT/cmd"
  local stage="$APP_BUILD_STAGE"
  info "Staging cmd/ddup-app sources for build"
  cp -R "$ROOT/$APP_SRC_REL/." "$stage/" || die "failed to stage $APP_SRC_REL sources in $stage"
  rm -rf "$stage/dist" "$stage/build" "$stage/.mygo"
  build_frontend "$stage/dist"

  info "Building $APP_BUNDLE_NAME executable ($APP_VERSION)"
  local stage_rel="./cmd/$(basename "$stage")"
  if ! (
    cd "$ROOT"
    CGO_ENABLED=0 go build -trimpath -tags mygo_nodownload,mygo_noinspector \
      -ldflags "-s -w -X github.com/egoist/mygo.production=1 -X github.com/egoist/mygo.packageName=$APP_NAME -X github.com/egoist/mygo.packageVersion=$APP_VERSION -X github.com/egoist/mygo.packageIdentifier=$APP_IDENTIFIER -X main.appVersion=$APP_VERSION" \
      -o "$contents/MacOS/$APP_EXECUTABLE" "$stage_rel"
  ); then
    die "failed to build $APP_BUNDLE_NAME executable"
  fi

  if rm -rf "$stage" 2>/dev/null; then
    APP_BUILD_STAGE=""
  fi

  if [[ -x "$cli_bin" ]]; then
    cp "$cli_bin" "$contents/MacOS/ddup"
    chmod 0755 "$contents/MacOS/ddup"
  fi

  generate_icns "$contents/Resources/$APP_NAME.icns"
  write_info_plist "$contents/Info.plist" "$APP_EXECUTABLE"
  printf 'APPL????' >"$contents/PkgInfo"

  info "Ad-hoc signing $APP_BUNDLE_NAME"
  codesign --force --deep --sign - "$app"
  codesign --verify --deep --strict "$app"
  if ! xattr -dr com.apple.quarantine "$app"; then
    warn "could not clear com.apple.quarantine from $app"
  fi
}

publish_file() {
  local src="$1"
  local dst="$2"
  if [[ -d "$dst" && ! -L "$dst" ]]; then
    die "refusing to overwrite directory $dst with the ddup binary; remove it or choose another --staging-dir"
  fi
  local dir
  dir="$(dirname "$dst")"
  mkdir -p "$dir" || die "cannot create staging directory $dir"
  local tmp="$dst.tmp.$$"
  local tmp_name
  tmp_name="$(basename "$tmp")"
  if [[ -e "$tmp" || -L "$tmp" ]]; then
    die "temporary staging path already exists: $tmp"
  fi
  APP_SUDO=0
  APP_STAGING_COPY="$tmp"
  if ! cp "$src" "$tmp"; then
    die "failed to copy ddup binary into $dir"
  fi
  if ! chmod 0755 "$tmp"; then
    die "failed to make $tmp executable"
  fi
  if [[ -L "$dst" ]]; then
    if ! rm -f "$dst"; then
      die "failed to remove existing symlink $dst"
    fi
  fi
  if ! mv -f "$tmp" "$dst"; then
    die "failed to publish ddup binary to $dst"
  fi
  if [[ -L "$dst" || ! -f "$dst" || -e "$dst/$tmp_name" || -L "$dst/$tmp_name" ]]; then
    if [[ -d "$dst" && ! -L "$dst" && (-e "$dst/$tmp_name" || -L "$dst/$tmp_name") ]]; then
      rm -f "$dst/$tmp_name" || true
    fi
    APP_STAGING_COPY=""
    die "failed to publish ddup binary to $dst (destination is not a regular file)"
  fi
  APP_STAGING_COPY=""
}

publish_app() {
  local src="$1"
  local dst="$2"
  local dir
  dir="$(dirname "$dst")"
  mkdir -p "$dir" || die "cannot create staging directory $dir"
  local lock_dir="$dir/.$APP_BUNDLE_NAME.install.lock"
  if ! mkdir "$lock_dir"; then
    die "another $APP_BUNDLE_NAME publish or install appears to be in progress (lock: $lock_dir); wait for it to finish or remove the stale lock directory"
  fi
  APP_LOCK_DIR="$lock_dir"
  APP_LOCK_SUDO=0
  local tmp="$dir/.$APP_BUNDLE_NAME.publish.$$"
  local tmp_name
  tmp_name="$(basename "$tmp")"
  local backup="$dir/.$APP_BUNDLE_NAME.publish-backup.$$"
  if [[ -e "$tmp" || -L "$tmp" || -e "$backup" || -L "$backup" ]]; then
    die "temporary publish paths already exist in $dir"
  fi
  APP_SUDO=0
  APP_DEST_PATH="$dst"
  APP_STAGING_COPY="$tmp"
  if ! ditto "$src" "$tmp"; then
    die "failed to copy $APP_BUNDLE_NAME into $dir"
  fi
  local had_previous=0
  if [[ -e "$dst" || -L "$dst" ]]; then
    had_previous=1
    APP_BACKUP_PATH="$backup"
    if ! mv "$dst" "$backup"; then
      die "failed to move existing $dst aside"
    fi
  fi
  local publish_ok=0
  if [[ ! -e "$dst" && ! -L "$dst" ]] && mv -n "$tmp" "$dst"; then
    if [[ ! -e "$tmp" && -d "$dst" && -f "$dst/Contents/Info.plist" && ! -e "$dst/$tmp_name" && ! -L "$dst/$tmp_name" ]]; then
      publish_ok=1
    fi
  fi
  if [[ "$publish_ok" != "1" ]]; then
    local nested="$dst/$tmp_name"
    if [[ -e "$nested" || -L "$nested" ]]; then
      rm -rf "$nested" || true
    fi
    restore_app_backup 0 "$dst" "$backup" "$had_previous" || true
    if [[ -e "$tmp" || -L "$tmp" ]]; then
      rm -rf "$tmp" || true
    fi
    if [[ ! -e "$tmp" && ! -L "$tmp" ]]; then
      APP_STAGING_COPY=""
    fi
    die "failed to publish $APP_BUNDLE_NAME to $dst"
  fi
  APP_STAGING_COPY=""
  if [[ "$had_previous" == "1" ]]; then
    if ! rm -rf "$backup"; then
      warn "published $APP_BUNDLE_NAME, but could not remove staging backup $backup"
    fi
    APP_BACKUP_PATH=""
  fi
  APP_DEST_PATH=""
  APP_SUDO=0
  release_app_lock 0 "$lock_dir"
}

build_artifacts() {
  local staging="$1"
  local need_app="$2"
  [[ -d "$ROOT/$CLI_SRC_REL" ]] || die "missing $ROOT/$CLI_SRC_REL"
  if [[ "$need_app" == "1" ]]; then
    [[ -d "$ROOT/$APP_SRC_REL" ]] || die "missing $ROOT/$APP_SRC_REL"
  fi
  if [[ -e "$staging" && ! -d "$staging" ]]; then
    die "staging path $staging exists and is not a directory"
  fi
  if [[ -d "$staging/ddup" && ! -L "$staging/ddup" ]]; then
    die "refusing to overwrite directory $staging/ddup with the ddup binary; remove it or choose another --staging-dir"
  fi

  ensure_tmp_root
  local work="$TMP_ROOT/build"
  mkdir -p "$work" || die "cannot create build workspace $work"
  local built_cli="$work/ddup"
  local built_app=""
  build_cli "$built_cli"
  if [[ "$need_app" == "1" ]]; then
    built_app="$work/$APP_BUNDLE_NAME"
    build_app "$built_app" "$built_cli"
  fi

  info "Publishing build artifacts to $staging"
  publish_file "$built_cli" "$staging/ddup"
  if [[ "$need_app" == "1" ]]; then
    publish_app "$built_app" "$staging/$APP_BUNDLE_NAME"
  fi
}

stop_running_app() {
  if ! command -v pgrep >/dev/null 2>&1; then
    return 0
  fi
  local pids
  pids="$(pgrep -x "$APP_EXECUTABLE" 2>/dev/null || true)"
  if [[ -z "$pids" ]]; then
    return 0
  fi
  info "Stopping running $APP_BUNDLE_NAME process(es)"
  if command -v osascript >/dev/null 2>&1; then
    osascript -e "tell application id \"$APP_IDENTIFIER\" to quit" >/dev/null 2>&1 || true
  fi
  local i=0
  while [[ -n "$(pgrep -x "$APP_EXECUTABLE" 2>/dev/null || true)" && "$i" -lt 15 ]]; do
    sleep 0.2
    i=$((i + 1))
  done
  if [[ -n "$(pgrep -x "$APP_EXECUTABLE" 2>/dev/null || true)" ]] && command -v pkill >/dev/null 2>&1; then
    pkill -TERM -x "$APP_EXECUTABLE" 2>/dev/null || true
    i=0
    while [[ -n "$(pgrep -x "$APP_EXECUTABLE" 2>/dev/null || true)" && "$i" -lt 15 ]]; do
      sleep 0.2
      i=$((i + 1))
    done
  fi
  if [[ -n "$(pgrep -x "$APP_EXECUTABLE" 2>/dev/null || true)" ]]; then
    warn "$APP_BUNDLE_NAME is still running; quit it before opening the installed app"
  fi
}

install_cli() {
  local src="$1"
  local target="$CLI_DIR/ddup"
  if [[ -d "$target" && ! -L "$target" ]]; then
    die "refusing to install ddup CLI over existing directory $target; remove it or choose another --cli-dir/--prefix"
  fi
  info "Installing ddup CLI to $target"
  prepare_writable_dir "$CLI_DIR"
  local use_sudo="$DIR_SUDO"
  require_sudo_if_needed "$use_sudo"
  local tmp="$CLI_DIR/.ddup.tmp.$$"
  if [[ -e "$tmp" || -L "$tmp" ]]; then
    die "temporary CLI staging path already exists: $tmp"
  fi
  if ! run_maybe_sudo "$use_sudo" cp "$src" "$tmp"; then
    die "failed to copy CLI binary to $tmp"
  fi
  if ! run_maybe_sudo "$use_sudo" chmod 0755 "$tmp"; then
    run_maybe_sudo "$use_sudo" rm -f "$tmp" || true
    die "failed to make $tmp executable"
  fi
  if [[ -L "$target" ]]; then
    if ! run_maybe_sudo "$use_sudo" rm -f "$target"; then
      run_maybe_sudo "$use_sudo" rm -f "$tmp" || true
      die "failed to remove existing symlink $target"
    fi
  fi
  if ! run_maybe_sudo "$use_sudo" mv -f "$tmp" "$target"; then
    run_maybe_sudo "$use_sudo" rm -f "$tmp" || true
    die "failed to install CLI binary to $target"
  fi
  if [[ -L "$target" || ! -f "$target" ]]; then
    local nested="$target/$(basename "$tmp")"
    if [[ -e "$nested" || -L "$nested" ]]; then
      run_maybe_sudo "$use_sudo" rm -f "$nested" || true
    fi
    die "refusing to install ddup CLI over existing directory or non-file $target"
  fi
}

release_app_lock() {
  local use_sudo="$1"
  local lock_dir="$2"
  if ! run_maybe_sudo "$use_sudo" rmdir "$lock_dir" 2>/dev/null; then
    warn "could not release install lock $lock_dir"
  fi
  APP_LOCK_DIR=""
  APP_LOCK_SUDO=0
}

restore_app_backup() {
  local use_sudo="$1"
  local dest="$2"
  local backup="$3"
  local had_previous="$4"
  if [[ "$had_previous" != "1" ]]; then
    return 0
  fi
  if [[ ! -e "$backup" && ! -L "$backup" ]]; then
    warn "previous backup $backup is missing; cannot restore $dest"
    return 1
  fi
  if [[ -e "$dest" || -L "$dest" ]]; then
    warn "not restoring $backup automatically because $dest exists; restore it manually if needed"
    return 1
  fi
  if run_maybe_sudo "$use_sudo" mv -n "$backup" "$dest"; then
    APP_BACKUP_PATH=""
    warn "previous $APP_BUNDLE_NAME restored"
    return 0
  fi
  warn "could not restore $backup automatically; restore it manually to $dest"
  return 1
}

install_app() {
  local src_app="$1"
  local dest="$APP_DIR/$APP_BUNDLE_NAME"
  info "Installing $APP_BUNDLE_NAME to $dest"
  prepare_writable_dir "$APP_DIR"
  local use_sudo="$DIR_SUDO"
  require_sudo_if_needed "$use_sudo"

  local lock_dir="$APP_DIR/.$APP_BUNDLE_NAME.install.lock"
  if ! run_maybe_sudo "$use_sudo" mkdir "$lock_dir"; then
    die "another $APP_BUNDLE_NAME install appears to be in progress (lock: $lock_dir); wait for it to finish or remove the stale lock directory"
  fi
  APP_LOCK_DIR="$lock_dir"
  APP_LOCK_SUDO="$use_sudo"

  local staging_copy="$APP_DIR/.$APP_BUNDLE_NAME.staging.$$"
  local staging_name
  staging_name="$(basename "$staging_copy")"
  local backup="$APP_DIR/.$APP_BUNDLE_NAME.backup.$$"
  if [[ -e "$staging_copy" || -L "$staging_copy" ]]; then
    die "temporary staging path already exists: $staging_copy"
  fi
  if [[ -e "$backup" || -L "$backup" ]]; then
    die "temporary backup path already exists: $backup"
  fi
  APP_SUDO="$use_sudo"
  APP_DEST_PATH="$dest"
  APP_STAGING_COPY="$staging_copy"

  info "Copying $APP_BUNDLE_NAME into $APP_DIR"
  if ! run_maybe_sudo "$use_sudo" ditto "$src_app" "$staging_copy"; then
    die "failed to stage $APP_BUNDLE_NAME in $APP_DIR"
  fi

  local had_previous=0
  if [[ -e "$dest" || -L "$dest" ]]; then
    had_previous=1
    # Record rollback state BEFORE moving the existing bundle so EXIT/HUP/INT/TERM
    # traps can restore it even if the move or a later step is interrupted.
    APP_BACKUP_PATH="$backup"
    info "Backing up existing $dest"
    if ! run_maybe_sudo "$use_sudo" mv "$dest" "$backup"; then
      die "failed to move existing $dest aside; nothing was replaced"
    fi
  fi

  if [[ "$had_previous" == "1" && ! -e "$backup" && ! -L "$backup" ]]; then
    die "expected backup $backup to exist after moving $dest aside"
  fi
  if [[ -e "$dest" || -L "$dest" ]]; then
    warn "destination $dest unexpectedly exists; refusing to overwrite it"
    restore_app_backup "$use_sudo" "$dest" "$backup" "$had_previous" || true
    die "failed to install $APP_BUNDLE_NAME to $dest"
  fi

  info "Replacing $dest"
  local move_ok=0
  if run_maybe_sudo "$use_sudo" mv -n "$staging_copy" "$dest"; then
    if [[ ! -e "$staging_copy" && ! -L "$staging_copy" && -d "$dest" && -f "$dest/Contents/Info.plist" && ! -e "$dest/$staging_name" && ! -L "$dest/$staging_name" ]]; then
      move_ok=1
    fi
  fi
  if [[ "$move_ok" != "1" ]]; then
    warn "replacing $dest failed; restoring the previous bundle"
    local nested="$dest/$staging_name"
    if [[ -e "$nested" || -L "$nested" ]]; then
      run_maybe_sudo "$use_sudo" rm -rf "$nested" || true
    fi
    restore_app_backup "$use_sudo" "$dest" "$backup" "$had_previous" || true
    if [[ -e "$staging_copy" || -L "$staging_copy" ]]; then
      run_maybe_sudo "$use_sudo" rm -rf "$staging_copy" || true
    fi
    if [[ ! -e "$staging_copy" && ! -L "$staging_copy" ]]; then
      APP_STAGING_COPY=""
    fi
    die "failed to install $APP_BUNDLE_NAME to $dest"
  fi

  APP_STAGING_COPY=""
  if [[ "$had_previous" == "1" ]]; then
    if run_maybe_sudo "$use_sudo" rm -rf "$backup"; then
      APP_BACKUP_PATH=""
    else
      APP_BACKUP_PATH=""
      warn "installed $APP_BUNDLE_NAME, but could not remove backup $backup"
    fi
  fi
  APP_DEST_PATH=""
  APP_SUDO=0
  release_app_lock "$use_sudo" "$lock_dir"
}

remove_path() {
  local path="$1"
  local dir="$2"
  prepare_writable_dir "$dir"
  local use_sudo="$DIR_SUDO"
  require_sudo_if_needed "$use_sudo"
  run_maybe_sudo "$use_sudo" rm -rf "$path"
}

remove_installed_file() {
  local path="$1"
  local dir="$2"
  prepare_writable_dir "$dir"
  local use_sudo="$DIR_SUDO"
  require_sudo_if_needed "$use_sudo"
  run_maybe_sudo "$use_sudo" rm -f "$path"
}

print_dry_run() {
  local mode="$1"
  printf 'DDUP %s (commit %s)\n' "$VERSION" "$COMMIT"
  if [[ "$mode" == "uninstall" ]]; then
    local cli_target="$CLI_DIR/ddup"
    if [[ -d "$cli_target" && ! -L "$cli_target" ]]; then
      printf '  would refuse to remove directory at %s (expected the ddup CLI file)\n' "$cli_target"
    elif [[ -f "$cli_target" || -L "$cli_target" ]]; then
      printf '  would remove CLI: %s\n' "$cli_target"
    else
      printf '  CLI not installed at %s (nothing to remove)\n' "$cli_target"
    fi
    if [[ "$WANT_APP" == "1" ]]; then
      local app_target="$APP_DIR/$APP_BUNDLE_NAME"
      if [[ -e "$app_target" || -L "$app_target" ]]; then
        if dir_writable_for_plan "$APP_DIR"; then
          printf '  would remove app: %s\n' "$app_target"
        else
          printf '  would remove app with sudo: %s\n' "$app_target"
        fi
        if command -v pgrep >/dev/null 2>&1 && [[ -n "$(pgrep -x "$APP_EXECUTABLE" 2>/dev/null || true)" ]]; then
          printf '  would stop running %s first\n' "$APP_BUNDLE_NAME"
        fi
      else
        printf '  app not installed at %s (nothing to remove)\n' "$app_target"
      fi
    fi
    printf '  user config (~/.config/ddup) and state (~/.ddup) would be preserved\n'
    printf 'dry-run: no files were changed\n'
    return 0
  fi

  if [[ "$mode" == "build-only" ]]; then
    printf '  mode: build-only (nothing is installed; running apps are untouched)\n'
    printf '  staging dir: %s\n' "$STAGE_DISPLAY"
    printf '  would build CLI: %s/ddup\n' "$STAGE_DISPLAY"
    if [[ "$WANT_APP" == "1" ]]; then
      printf '  would build app: %s/%s (version %s, id %s, min macOS %s)\n' \
        "$STAGE_DISPLAY" "$APP_BUNDLE_NAME" "$APP_VERSION" "$APP_IDENTIFIER" "$MIN_MACOS"
    fi
    printf 'dry-run: no files were changed\n'
    return 0
  fi

  printf '  mode: install\n'
  printf '  staging dir: %s\n' "$STAGE_DISPLAY"
  printf '  would build CLI and install to: %s/ddup\n' "$CLI_DIR"
  if [[ "$WANT_APP" == "1" ]]; then
    printf '  would build app and install to: %s/%s (version %s, id %s, min macOS %s)\n' \
      "$APP_DIR" "$APP_BUNDLE_NAME" "$APP_VERSION" "$APP_IDENTIFIER" "$MIN_MACOS"
    if ! dir_writable_for_plan "$APP_DIR"; then
      printf '  note: %s is not writable; replacement would use sudo\n' "$APP_DIR"
    fi
    printf '  would quit any running %s before replacing the bundle (no relaunch)\n' "$APP_BUNDLE_NAME"
  fi
  if ! dir_writable_for_plan "$CLI_DIR"; then
    printf '  note: %s is not writable; install would use sudo\n' "$CLI_DIR"
  fi
  case ":${PATH:-}:" in
    *":$CLI_DIR:"*) ;;
    *) printf '  note: %s is not on PATH (a warning would be printed)\n' "$CLI_DIR" ;;
  esac
  printf 'dry-run: no files were changed\n'
}

parse_args() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      -h | --help)
        usage
        exit 0
        ;;
      --build-only)
        BUILD_ONLY=1
        shift
        ;;
      --cli-only | --no-app)
        CLI_ONLY=1
        shift
        ;;
      --dry-run)
        DRY_RUN=1
        shift
        ;;
      --uninstall)
        UNINSTALL=1
        shift
        ;;
      --staging-dir)
        [[ $# -ge 2 ]] || die "option --staging-dir requires a directory"
        STAGING_DIR="$2"
        STAGING_DIR_SET=1
        shift 2
        ;;
      --staging-dir=*)
        STAGING_DIR="${1#*=}"
        STAGING_DIR_SET=1
        shift
        ;;
      --cli-dir)
        [[ $# -ge 2 ]] || die "option --cli-dir requires a directory"
        CLI_DIR="$2"
        CLI_DIR_SET=1
        shift 2
        ;;
      --cli-dir=*)
        CLI_DIR="${1#*=}"
        CLI_DIR_SET=1
        shift
        ;;
      --prefix)
        [[ $# -ge 2 ]] || die "option --prefix requires a directory"
        PREFIX="$2"
        PREFIX_SET=1
        shift 2
        ;;
      --prefix=*)
        PREFIX="${1#*=}"
        PREFIX_SET=1
        shift
        ;;
      --app-dir)
        [[ $# -ge 2 ]] || die "option --app-dir requires a directory"
        APP_DIR="$2"
        APP_DIR_SET=1
        shift 2
        ;;
      --app-dir=*)
        APP_DIR="${1#*=}"
        APP_DIR_SET=1
        shift
        ;;
      --)
        shift
        if [[ $# -gt 0 ]]; then
          die "unexpected argument: $1"
        fi
        ;;
      -*)
        die "unknown option: $1 (run with --help for usage)"
        ;;
      *)
        die "unexpected argument: $1 (run with --help for usage)"
        ;;
    esac
  done
}

main() {
  parse_args "$@"

  if [[ "$BUILD_ONLY" == "1" && "$UNINSTALL" == "1" ]]; then
    die "--build-only and --uninstall cannot be used together"
  fi
  if [[ "$CLI_DIR_SET" == "1" && "$PREFIX_SET" == "1" ]]; then
    die "--cli-dir and --prefix cannot be used together"
  fi
  if [[ "$STAGING_DIR_SET" == "1" && -z "$STAGING_DIR" ]]; then
    die "--staging-dir requires a non-empty directory"
  fi
  if [[ "$CLI_DIR_SET" == "1" && -z "$CLI_DIR" ]]; then
    die "--cli-dir requires a non-empty directory"
  fi
  if [[ "$PREFIX_SET" == "1" && -z "$PREFIX" ]]; then
    die "--prefix requires a non-empty directory"
  fi
  if [[ "$APP_DIR_SET" == "1" && -z "$APP_DIR" ]]; then
    die "--app-dir requires a non-empty directory"
  fi

  WANT_APP=1
  if [[ "$CLI_ONLY" == "1" ]]; then
    WANT_APP=0
  fi

  if [[ "$CLI_DIR_SET" == "1" ]]; then
    CLI_DIR="$(strip_trailing_slash "$(normalize_dir "$(expand_tilde "$CLI_DIR")")")"
  elif [[ "$PREFIX_SET" == "1" ]]; then
    PREFIX="$(strip_trailing_slash "$(normalize_dir "$(expand_tilde "$PREFIX")")")"
    CLI_DIR="$PREFIX/bin"
  else
    if [[ -z "${HOME:-}" ]]; then
      die "HOME is not set; pass --cli-dir or --prefix"
    fi
    CLI_DIR="${HOME%/}/.local/bin"
  fi

  if [[ "$APP_DIR_SET" == "1" ]]; then
    APP_DIR="$(strip_trailing_slash "$(normalize_dir "$(expand_tilde "$APP_DIR")")")"
  else
    APP_DIR="$DEFAULT_APP_DIR"
  fi

  if [[ "$STAGING_DIR_SET" == "1" ]]; then
    STAGING_DIR="$(strip_trailing_slash "$(normalize_dir "$(expand_tilde "$STAGING_DIR")")")"
  fi

  load_git_version
  if [[ "$WANT_APP" == "1" ]]; then
    load_app_metadata
  fi

  if [[ "$BUILD_ONLY" == "0" && "$UNINSTALL" == "0" && "$STAGING_DIR_SET" == "1" ]]; then
    local staging_canon cli_canon app_canon
    staging_canon="$(canonicalize_path "$STAGING_DIR")"
    cli_canon="$(canonicalize_path "$CLI_DIR")"
    if [[ "$staging_canon" == "$cli_canon" ]]; then
      die "--staging-dir must be distinct from --app-dir and --cli-dir during installation (staging and --cli-dir both resolve to $cli_canon)"
    fi
    app_canon="$(canonicalize_path "$APP_DIR")"
    if [[ "$staging_canon" == "$app_canon" ]]; then
      die "--staging-dir must be distinct from --app-dir and --cli-dir during installation (staging and --app-dir both resolve to $app_canon)"
    fi
  fi

  if [[ "$UNINSTALL" == "1" ]]; then
    if [[ "$STAGING_DIR_SET" == "1" ]]; then
      warn "--staging-dir is ignored with --uninstall"
    fi
    if [[ "$DRY_RUN" == "1" ]]; then
      print_dry_run uninstall
      return 0
    fi
    run_uninstall
    return 0
  fi

  if [[ "$BUILD_ONLY" == "1" ]]; then
    if [[ "$STAGING_DIR_SET" == "1" ]]; then
      STAGE_DIR="$STAGING_DIR"
    else
      STAGE_DIR="$DEFAULT_STAGING_DIR"
    fi
    STAGE_DISPLAY="$STAGE_DIR"
    if [[ "$DRY_RUN" == "1" ]]; then
      print_dry_run build-only
      return 0
    fi
    check_toolchains "$WANT_APP"
    build_artifacts "$STAGE_DIR" "$WANT_APP"
    info "Built CLI: $STAGE_DIR/ddup"
    if [[ "$WANT_APP" == "1" ]]; then
      info "Built app: $STAGE_DIR/$APP_BUNDLE_NAME"
    fi
    info "Build artifacts kept in $STAGE_DIR"
    return 0
  fi

  # Regular install mode.
  if [[ "$STAGING_DIR_SET" == "1" ]]; then
    STAGE_DIR="$STAGING_DIR"
    STAGE_DISPLAY="$STAGE_DIR"
  else
    STAGE_DIR=""
    STAGE_DISPLAY="<temporary directory, removed on exit>"
  fi

  if [[ "$DRY_RUN" == "1" ]]; then
    print_dry_run install
    return 0
  fi

  check_toolchains "$WANT_APP"
  if [[ -z "$STAGE_DIR" ]]; then
    ensure_tmp_root
    STAGE_DIR="$TMP_ROOT/stage"
    STAGE_DISPLAY="$STAGE_DIR"
  fi

  build_artifacts "$STAGE_DIR" "$WANT_APP"

  if [[ "$WANT_APP" == "1" ]]; then
    stop_running_app
  fi

  install_cli "$STAGE_DIR/ddup"
  if [[ "$WANT_APP" == "1" ]]; then
    install_app "$STAGE_DIR/$APP_BUNDLE_NAME"
  fi

  warn_if_not_on_path "$CLI_DIR"

  info "Installed CLI: $CLI_DIR/ddup"
  if [[ "$WANT_APP" == "1" ]]; then
    info "Installed app: $APP_DIR/$APP_BUNDLE_NAME"
    info "$APP_BUNDLE_NAME was not launched; open it from $APP_DIR when ready"
  fi
  if [[ "$STAGING_DIR_SET" == "1" ]]; then
    info "Build artifacts preserved in $STAGE_DIR"
  fi
}

run_uninstall() {
  local cli_target="$CLI_DIR/ddup"
  if [[ -d "$cli_target" && ! -L "$cli_target" ]]; then
    warn "refusing to remove directory at $cli_target (expected the ddup CLI file)"
  elif [[ -f "$cli_target" || -L "$cli_target" ]]; then
    info "Removing $cli_target"
    remove_installed_file "$cli_target" "$CLI_DIR"
  else
    info "CLI not installed at $cli_target; skipping"
  fi

  if [[ "$WANT_APP" == "1" ]]; then
    local app_target="$APP_DIR/$APP_BUNDLE_NAME"
    if [[ -e "$app_target" || -L "$app_target" ]]; then
      stop_running_app
      info "Removing $app_target"
      remove_path "$app_target" "$APP_DIR"
    else
      info "$app_target is not installed; skipping"
    fi
  fi

  info "User config (~/.config/ddup) and ~/.ddup state were left untouched"
}

trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT TERM

main "$@"
