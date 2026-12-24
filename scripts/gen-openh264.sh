#!/bin/sh
# Generate openh264 with LLVM 22.1.8.
set -eu
name=openh264
pkg=copenh264
url=https://codeload.github.com/cisco/openh264/tar.gz/refs/tags/v2.7.0
sha=5178775c8b440073e70920e97d195efff721c0e56d0a78cc82c919e95d54924d
license=LICENSE
. "$(dirname "$0")/gen-cxx.sh"
for p in "$dest"/patches/*.patch; do (cd src && git apply "$p"); done
o=src/codec
srcs=stubs=csrc/stubs.c,glue=csrc/glue.cpp,log=csrc/log.cpp,"$o/decoder/core/src/*.cpp",$o/decoder/plus/src/welsDecoderExt.cpp
for f in common_tables copy_mb cpu crt_util_safe_x deblocking_common expand_pic intra_pred_common mc memory_align \
	welsCodecTrace WelsThreadLib; do
	srcs=$srcs,$o/common/src/$f.cpp
done
srcs=$srcs,"libc=$libc/cxxabi.cpp","libc=$libc/string/*.c","libc=$libc/math/*.c","libc=$libc/math.c"
inc="-DNDEBUG -U__linux__ -U__linux -Ulinux -U__gnu_linux__ -I csrc/include -I $o/api/wels -I $o/api -I $o/common/inc -I $o/decoder/core/inc -I $o/decoder/plus/inc"
for arch in amd64 arm64; do
	./goasm -release -llvm "$llvm" -pass "$tmp/shadow.so" -arch "$arch" -mode pn -varargs-block \
	-engine csrc -libc "$libc" -src "$srcs" -cflags "-std=c99 $inc" -cxxflags "-std=c++11 $inc" \
	-allow malloc,realloc,free \
	-shadow-size-log2 22 -pkg copenh264 -work "w-$arch" -out out -j "${GEN_JOBS:-8}" -build-tag "(linux || darwin || windows) && !mediacodec_no$name" >/dev/null
done
publish
