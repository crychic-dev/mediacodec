/* SPDX-License-Identifier: MIT */
/* config.h of dav1d 1.5.5 as meson would write it for a C-only, 8-bit
   build, with every architecture switch off so amd64 and arm64 compile the
   same portable C. */
#ifndef GOASM_DAV1D_CONFIG_H
#define GOASM_DAV1D_CONFIG_H
#define ARCH_AARCH64 0
#define ARCH_ARM 0
#define ARCH_LOONGARCH 0
#define ARCH_LOONGARCH32 0
#define ARCH_LOONGARCH64 0
#define ARCH_PPC64LE 0
#define ARCH_RISCV 0
#define ARCH_RV32 0
#define ARCH_RV64 0
#define ARCH_X86 0
#define ARCH_X86_32 0
#define ARCH_X86_64 0
#define CONFIG_8BPC 1
#define CONFIG_16BPC 0
#define CONFIG_ASM_DEBUG 0
#define CONFIG_LOG 0
#define ENDIANNESS_BIG 0
#define HAVE_ASM 0
#define HAVE_ALIGNED_ALLOC 0
#define HAVE_C11_GENERIC 1
#define HAVE_CLOCK_GETTIME 0
#define HAVE_DLSYM 0
#define HAVE_ELF_AUX_INFO 0
#define HAVE_GETAUXVAL 0
#define HAVE_IO_H 0
#define HAVE_MEMALIGN 0
#define HAVE_POSIX_MEMALIGN 0
#define HAVE_PTHREAD_GETAFFINITY_NP 0
#define HAVE_PTHREAD_NP_H 0
#define HAVE_PTHREAD_SETAFFINITY_NP 0
#define HAVE_PTHREAD_SETNAME_NP 0
#define HAVE_PTHREAD_SET_NAME_NP 0
#define HAVE_SIGACTION 0
#define HAVE_SYS_TYPES_H 0
#define HAVE_UNISTD_H 0
#define STACK_ALIGNMENT 16
#define TRIM_DSP_FUNCTIONS 0
#endif
