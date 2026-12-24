#!/bin/sh
# Generate libde265 with LLVM 22.1.8 and LIBCXX pointing at libc++ 22 include/c++/v1.
set -eu
name=libde265
pkg=cde265
url=https://codeload.github.com/strukturag/libde265/tar.gz/refs/tags/v1.1.3
sha=189baa08fd6d2dd34db099de411bd6b2e6bd5eb88e81236a3d0fa3826b9715c4
license=COPYING
. "$(dirname "$0")/gen-cxx.sh"
for p in "$dest"/patches/*.patch; do (cd src && git apply "$p"); done
d=src/libde265
srcs=stubs=csrc/stubs.c,glue=csrc/glue.c,cxxrt=csrc/cxxrt.cpp
for f in alloc_pool bitstream cabac contextmodel de265 deblock decctx dpb fallback-dct fallback-deblk \
	fallback-intrapred fallback-motion fallback image intrapred md5 motion nal-parser nal pps quality refpic sao \
	scan sei slice sps threads transform util visualize vps vui; do
	srcs=$srcs,$d/$f.cc
done
srcs=$srcs,"libc=$libc/cxxabi.cpp","libc=$libc/string/*.c","libc=$libc/math/*.c","libc=$libc/math.c"
inc="-DNDEBUG -DHAVE_ALLOCA_H -DDE265_NO_CABAC_ASM -U__linux__ -U__linux -Ulinux -U__gnu_linux__ -I csrc/include -I src -I $d"
for arch in amd64 arm64; do
	./goasm -release -llvm "$llvm" -pass "$tmp/shadow.so" -arch "$arch" -mode pn -varargs-block \
	-engine csrc -libc "$libc" -src "$srcs" -cflags "-std=c99 $inc" \
	-cxxflags "-std=c++17 -I csrc/cxxconfig -I $LIBCXX $inc" \
	-allow malloc,realloc,free -export 'go_de265_*' \
	-shadow-size-log2 22 -pkg cde265 -work "w-$arch" -out out -j "${GEN_JOBS:-8}" -build-tag "(linux || darwin || windows) && !mediacodec_no$name" >/dev/null
done
publish
