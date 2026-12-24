/* SPDX-License-Identifier: MIT */
/* In place of common/src/utils.cpp. Its WelsLog hands its va_list to the
   trace callback through a function pointer, which the shadow-stack pass
   cannot follow, and its WelsCalcPsnr (the encoder's) returns a float, which
   a Go signature cannot carry. Logging is off in this build
   (go_h264_open sets WELS_LOG_QUIET), so WelsLog drops every message. */
#include "utils.h"

void WelsLog(SLogContext *ctx, int32_t level, const char *fmt, ...) {}
