/* SPDX-License-Identifier: MIT */
/* The C side of package cde265: it drives libde265 as its dec265 does
   (push a chunk, decode while there is more, take each picture; at the end
   flush and decode again), so Go needs no layout of libde265's structs. One
   thread, the scalar code. */
#include <stdlib.h>
#include <string.h>

#include <libde265/de265.h>

typedef struct {
	de265_decoder_context *ctx;
	const struct de265_image *img;
	int more;
	unsigned char *buf;
	size_t cap;
} GoDec;

GoDec *go_de265_open(void) {
	GoDec *g = malloc(sizeof *g);
	if (!g)
		return 0;
	memset(g, 0, sizeof *g);
	g->ctx = de265_new_decoder();
	if (!g->ctx) {
		free(g);
		return 0;
	}
	de265_set_parameter_bool(g->ctx, DE265_DECODER_PARAM_BOOL_SEI_CHECK_HASH, 0);
	de265_set_parameter_bool(g->ctx, DE265_DECODER_PARAM_SUPPRESS_FAULTY_PICTURES, 1);
	de265_set_parameter_int(g->ctx, DE265_DECODER_PARAM_ACCELERATION_CODE, de265_acceleration_SCALAR);
	return g;
}

void go_de265_close(GoDec *g) {
	de265_free_decoder(g->ctx);
	free(g->buf);
	free(g);
}

/* go_de265_buf gives a buffer of n bytes for the next chunk, which Go fills
   and go_de265_push pushes. */
unsigned char *go_de265_buf(GoDec *g, size_t n) {
	if (n > g->cap) {
		free(g->buf);
		g->buf = malloc(n);
		g->cap = g->buf ? n : 0;
	}
	return g->buf;
}

int go_de265_push(GoDec *g, size_t n, int64_t pts) {
	int err = de265_push_data(g->ctx, g->buf, (int)n, pts, NULL);
	/* end_of_frame would also empty the reorder buffer on every B picture. */
	if (!err) de265_push_end_of_NAL(g->ctx);
	return err;
}

int go_de265_flush(GoDec *g) { return de265_flush_data(g->ctx); }

/* go_de265_decode decodes some more and takes the next picture, if any; it
   gives the de265_error. go_de265_more and go_de265_ready say what came of it. */
int go_de265_decode(GoDec *g) {
	g->more = 0;
	int err = de265_decode(g->ctx, &g->more);
	g->img = err == DE265_OK ? de265_get_next_picture(g->ctx) : 0;
	while (de265_get_warning(g->ctx) != DE265_OK) {
	}
	return err;
}

int go_de265_more(GoDec *g) { return g->more; }
int go_de265_ready(GoDec *g) { return g->img != 0; }

/* go_de265_pic writes width, height, chroma format, bits per pixel and the
   two strides into out[7] and the three plane pointers into planes[3]. */
void go_de265_pic(GoDec *g, int64_t *out, const uint8_t **planes) {
	int ys = 0, cs = 0;
	out[6] = de265_get_image_PTS(g->img);
	out[0] = de265_get_image_width(g->img, 0);
	out[1] = de265_get_image_height(g->img, 0);
	out[2] = de265_get_chroma_format(g->img);
	out[3] = de265_get_bits_per_pixel(g->img, 0);
	planes[0] = de265_get_image_plane(g->img, 0, &ys);
	planes[1] = de265_get_image_plane(g->img, 1, &cs);
	planes[2] = de265_get_image_plane(g->img, 2, &cs);
	out[4] = ys;
	out[5] = cs;
}
