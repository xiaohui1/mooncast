#!/usr/bin/env bash
set -euo pipefail

# Prepares a self-contained macOS mpv Sidecar binary via Homebrew + dylibbundler,
# signs all bundled binaries/dylibs for Apple Silicon, and emits tauri.bundle.macos.json.
# Usage: ./fetch-mpv-macos.sh [aarch64-apple-darwin|x86_64-apple-darwin]

TARGET_TRIPLE="${1:-}"
if [ -z "$TARGET_TRIPLE" ]; then
  if [ "$(uname -m)" = "arm64" ]; then
    TARGET_TRIPLE="aarch64-apple-darwin"
  else
    TARGET_TRIPLE="x86_64-apple-darwin"
  fi
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT_DIR="${SCRIPT_DIR}/../binaries"
FRAMEWORKS_DIR="${OUT_DIR}/Frameworks"
BUNDLE_CFG="${SCRIPT_DIR}/../src-tauri/tauri.bundle.macos.json"
mkdir -p "$OUT_DIR" "$FRAMEWORKS_DIR"

OUT_BIN="${OUT_DIR}/mpv-${TARGET_TRIPLE}"
if [ ! -f "$OUT_BIN" ]; then
  if ! command -v brew >/dev/null 2>&1; then
    echo "Homebrew is required on macOS" >&2
    exit 1
  fi
  brew install mpv dylibbundler
  MPV_BIN="$(command -v mpv)"
  cp -L "$MPV_BIN" "$OUT_BIN"
  chmod +x "$OUT_BIN"
fi

dylibbundler -of -b -x "$OUT_BIN" -d "$FRAMEWORKS_DIR" -p "@executable_path/../Frameworks/"

# libvulkan loads libMoltenVK.dylib dynamically via dlopen (MoltenVK_icd.json), so dylibbundler misses it.
MOLTENVK_SRC=""
if command -v brew >/dev/null 2>&1; then
  MVK_PREFIX="$(brew --prefix molten-vk 2>/dev/null || true)"
  if [ -n "$MVK_PREFIX" ] && [ -f "${MVK_PREFIX}/lib/libMoltenVK.dylib" ]; then
    MOLTENVK_SRC="${MVK_PREFIX}/lib/libMoltenVK.dylib"
  fi
fi
if [ -z "$MOLTENVK_SRC" ]; then
  for cand in "/opt/homebrew/opt/molten-vk/lib/libMoltenVK.dylib" "/usr/local/opt/molten-vk/lib/libMoltenVK.dylib"; do
    if [ -f "$cand" ]; then
      MOLTENVK_SRC="$cand"
      break
    fi
  done
fi
if [ -z "$MOLTENVK_SRC" ]; then
  echo "ERROR: libMoltenVK.dylib not found (required for macOS vo=gpu-next Metal rendering)" >&2
  exit 1
fi
echo "Bundling MoltenVK driver from ${MOLTENVK_SRC}..."
cp -L "$MOLTENVK_SRC" "${FRAMEWORKS_DIR}/libMoltenVK.dylib"
chmod u+w "${FRAMEWORKS_DIR}/libMoltenVK.dylib"
install_name_tool -id "@executable_path/../Frameworks/libMoltenVK.dylib" "${FRAMEWORKS_DIR}/libMoltenVK.dylib"

python3 - "$OUT_BIN" "$FRAMEWORKS_DIR" <<'PY'
import glob, os, re, subprocess, sys
out_bin, fw_dir = sys.argv[1], sys.argv[2]
targets = [out_bin] + sorted(glob.glob(os.path.join(fw_dir, "*.dylib")))
for path in targets:
    if not os.path.isfile(path):
        continue
    os.chmod(path, os.stat(path).st_mode | 0o200)
    out = subprocess.check_output(["otool", "-l", path], text=True)
    rpaths = []
    in_rpath = False
    for line in out.splitlines():
        s = line.strip()
        if s == "cmd LC_RPATH":
            in_rpath = True
        elif in_rpath and s.startswith("path "):
            m = re.match(r"path\s+(.*?)\s+\(offset\s+\d+\)", s)
            if m:
                rpaths.append(m.group(1))
            in_rpath = False
    seen = set()
    for rp in rpaths:
        if rp in seen or rp.startswith("/opt/homebrew") or rp.startswith("/usr/local"):
            subprocess.check_call(["install_name_tool", "-delete_rpath", rp, path])
        else:
            seen.add(rp)
PY

for dylib in "$FRAMEWORKS_DIR"/*.dylib; do
  [ -f "$dylib" ] || continue
  chmod u+w "$dylib" || true
  codesign --force --sign - "$dylib"
done
codesign --force --sign - "$OUT_BIN"

echo "Checking otool -L and minos for $OUT_BIN and $FRAMEWORKS_DIR..."
python3 - "$OUT_BIN" "$FRAMEWORKS_DIR" <<'PY'
import os, re, subprocess, sys

out_bin, fw_dir = sys.argv[1], sys.argv[2]
targets = [out_bin]
for root, _dirs, files in os.walk(fw_dir):
    for name in sorted(files):
        if name.endswith(".dylib"):
            targets.append(os.path.join(root, name))

forbidden_prefixes = ("/opt/homebrew", "/usr/local")
forbidden_exact = ("/usr/lib/libhvf.dylib",)

for path in targets:
    if not os.path.isfile(path):
        continue

    otool_l_deps = subprocess.check_output(["otool", "-L", path], text=True)
    for line in otool_l_deps.splitlines()[1:]:
        dep = line.strip().split(" (", 1)[0].strip()
        if not dep:
            continue
        if any(dep.startswith(p) for p in forbidden_prefixes) or dep in forbidden_exact:
            print(f"ERROR: Forbidden dylib dependency in {path}: {dep}", file=sys.stderr)
            print(otool_l_deps, file=sys.stderr)
            sys.exit(1)

    otool_load = subprocess.check_output(["otool", "-l", path], text=True)
    minos_vals = re.findall(r"\bminos\s+(\d+)\.(\d+)", otool_load)
    if not minos_vals:
        vtool_res = subprocess.run(["vtool", "-show-build", path], capture_output=True, text=True)
        if vtool_res.returncode == 0:
            minos_vals = re.findall(r"\bminos\s+(\d+)\.(\d+)", vtool_res.stdout)
    for maj_s, min_s in minos_vals:
        maj, minor = int(maj_s), int(min_s)
        if (maj, minor) > (15, 9):
            print(
                f"ERROR: Binary {path} has minos {maj}.{minor} > 15.9 (incompatible with macOS <= 15)",
                file=sys.stderr,
            )
            sys.exit(1)

print(f"Verified {len(targets)} binaries/dylibs (otool -L clean, minos <= 15.9)")
PY

python3 - "$FRAMEWORKS_DIR" "$BUNDLE_CFG" <<'PY'
import glob, json, os, sys
fw_dir, out_cfg = sys.argv[1], sys.argv[2]
dylibs = sorted(glob.glob(os.path.join(fw_dir, "*.dylib")))
frameworks = [f"../binaries/Frameworks/{os.path.basename(p)}" for p in dylibs]
if not frameworks:
    raise SystemExit("ERROR: No bundled dylibs found in " + fw_dir)
cfg = {
    "bundle": {
        "externalBin": ["../binaries/mpv"],
        "macOS": {
            "frameworks": frameworks
        },
    }
}
with open(out_cfg, "w", encoding="utf-8") as f:
    json.dump(cfg, f, indent=2)
    f.write("\n")
print(f"Wrote {out_cfg} with {len(frameworks)} frameworks")
PY

echo "Prepared $OUT_BIN"
otool -L "$OUT_BIN" || true
