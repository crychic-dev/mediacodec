/* SPDX-License-Identifier: MIT */
/* The C side of package copenh264: it drives ISVCDecoder as openh264's
   h264dec does (one access unit per DecodeFrameNoDelay, then the end of the
   stream and FlushFrame for the frames still held), so Go needs no layout of
   openh264's structs. One thread, logging off. */
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "codec_api.h"

struct GoDec {
	ISVCDecoder *d;
	SBufferInfo info;
	unsigned char *buf;
	size_t cap;
};

extern "C" {

GoDec *go_h264_open(void) {
	GoDec *g = (GoDec *)malloc(sizeof *g);
	if (!g)
		return 0;
	memset(g, 0, sizeof *g);
	if (WelsCreateDecoder(&g->d) || !g->d) {
		free(g);
		return 0;
	}
	int quiet = WELS_LOG_QUIET, threads = 0;
	g->d->SetOption(DECODER_OPTION_TRACE_LEVEL, &quiet);
	g->d->SetOption(DECODER_OPTION_NUM_OF_THREADS, &threads);
	SDecodingParam p;
	memset(&p, 0, sizeof p);
	p.sVideoProperty.size = sizeof p.sVideoProperty;
	p.eEcActiveIdc = ERROR_CON_DISABLE;
	if (g->d->Initialize(&p)) {
		WelsDestroyDecoder(g->d);
		free(g);
		return 0;
	}
	return g;
}

void go_h264_close(GoDec *g) {
	g->d->Uninitialize();
	WelsDestroyDecoder(g->d);
	free(g->buf);
	free(g);
}

/* go_h264_buf gives a buffer of n bytes for the next access unit, which Go
   fills and go_h264_decode decodes. */
unsigned char *go_h264_buf(GoDec *g, size_t n) {
	if (n > g->cap) {
		free(g->buf);
		g->buf = (unsigned char *)malloc(n);
		g->cap = g->buf ? n : 0;
	}
	return g->buf;
}

/* go_h264_decode decodes the n bytes of the buffer and gives the
   DECODING_STATE. A picture is ready when go_h264_ready says so. */
int go_h264_decode(GoDec *g, size_t n, int64_t pts) {
	unsigned char *dst[3] = {0, 0, 0};
	memset(&g->info, 0, sizeof g->info);
	g->info.uiInBsTimeStamp = pts;
	return g->d->DecodeFrameNoDelay(g->buf, (int)n, dst, &g->info);
}

/* go_h264_end marks the end of the stream and gives the number of frames
   the decoder still holds, which go_h264_flush takes one at a time. */
int go_h264_end(GoDec *g) {
	int end = 1, n = 0;
	g->d->SetOption(DECODER_OPTION_END_OF_STREAM, &end);
	g->d->GetOption(DECODER_OPTION_NUM_OF_FRAMES_REMAINING_IN_BUFFER, &n);
	return n;
}

int go_h264_flush(GoDec *g) {
	unsigned char *dst[3] = {0, 0, 0};
	memset(&g->info, 0, sizeof g->info);
	return g->d->FlushFrame(dst, &g->info);
}

int go_h264_ready(GoDec *g) { return g->info.iBufferStatus == 1; }

/* go_h264_pic writes width, height and the two strides into out[5] and the
   three plane pointers into planes[3]. */
void go_h264_pic(GoDec *g, int64_t *out, unsigned char **planes) {
	SSysMEMBuffer *b = &g->info.UsrData.sSystemBuffer;
	out[4] = g->info.uiOutYuvTimeStamp;
	out[0] = b->iWidth;
	out[1] = b->iHeight;
	out[2] = b->iStride[0];
	out[3] = b->iStride[1];
	for (int i = 0; i < 3; i++)
		planes[i] = g->info.pDst[i];
}
}
