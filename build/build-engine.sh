#!/usr/bin/env bash
# Builds the llama.cpp server that Haven embeds, into engine/engine.zip.
#   build/build-engine.sh windows   (cross-compiles with mingw-w64; needs: cmake ninja-build mingw-w64 zip)
#   build/build-engine.sh linux     (native build, for running Haven on Linux)
set -euo pipefail
TARGET="${1:-windows}"
LLAMA_COMMIT="ad73927e693c85b2141fc29ae85bb068f4f772f9"   # pinned: Qwen3.5 + Gemma 4 support
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(dirname "$HERE")"
WORK="${WORK:-$ROOT/.cache}"
mkdir -p "$WORK"
if [ ! -d "$WORK/llama.cpp/.git" ]; then
  git clone --filter=blob:none https://github.com/ggml-org/llama.cpp "$WORK/llama.cpp"
fi
git -C "$WORK/llama.cpp" fetch --depth 1 origin "$LLAMA_COMMIT" 2>/dev/null || true
git -C "$WORK/llama.cpp" checkout -q "$LLAMA_COMMIT"

COMMON=(-G Ninja -DCMAKE_BUILD_TYPE=Release -DLLAMA_CURL=OFF -DLLAMA_OPENSSL=OFF -DLLAMA_BUILD_TESTS=OFF
        -DLLAMA_BUILD_EXAMPLES=OFF -DGGML_NATIVE=OFF -DGGML_BACKEND_DL=ON -DGGML_CPU_ALL_VARIANTS=ON
        -DBUILD_SHARED_LIBS=ON -DGGML_OPENMP=OFF)
OUT="$WORK/engine-$TARGET"
rm -rf "$OUT" && mkdir -p "$OUT"
if [ "$TARGET" = windows ]; then
  FLAGS="-include $HERE/win-compat.h -D_WIN32_WINNT=0x0A00"
  cmake -S "$WORK/llama.cpp" -B "$WORK/build-win" "${COMMON[@]}" -DCMAKE_TOOLCHAIN_FILE="$HERE/mingw.cmake" \
    -DCMAKE_C_FLAGS="$FLAGS" -DCMAKE_CXX_FLAGS="$FLAGS"
  cmake --build "$WORK/build-win" --target llama-server -j"$(nproc)"
  cp "$WORK/build-win/bin/"*.dll "$WORK/build-win/bin/llama-server.exe" "$OUT/"
  x86_64-w64-mingw32-strip "$OUT"/*
else
  cmake -S "$WORK/llama.cpp" -B "$WORK/build-linux" "${COMMON[@]}" -DCMAKE_INSTALL_RPATH='$ORIGIN' -DCMAKE_BUILD_WITH_INSTALL_RPATH=ON
  cmake --build "$WORK/build-linux" --target llama-server -j"$(nproc)"
  cp -P "$WORK/build-linux/bin/"*.so* "$WORK/build-linux/bin/llama-server" "$OUT/"
  strip "$OUT"/llama-server "$OUT"/*.so* 2>/dev/null || true
fi
cp "$WORK/llama.cpp/LICENSE" "$OUT/LICENSE-llama.cpp.txt"
mkdir -p "$ROOT/engine"
rm -f "$ROOT/engine/engine.zip"
(cd "$OUT" && zip -q -9 -y "$ROOT/engine/engine.zip" ./*)
echo "$TARGET" > "$ROOT/engine/TARGET"
ls -la "$ROOT/engine/engine.zip"
