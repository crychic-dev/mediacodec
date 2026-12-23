/* SPDX-License-Identifier: MIT */
/* The C side of package cdav1d: it keeps dav1d's structs on the C side, so
   Go needs none of their layouts. One thread, no frame delay. */
#include <stdlib.h>
#include <string.h>

#include "dav1d/dav1d.h"

typedef struct {
	Dav1dContext *c;
	Dav1dData data;
	Dav1dPicture pic;
} GoDec;

/* go_dav1d_open opens a decoder that outputs only the highest spatial layer
   of operating point 0, as ffmpeg's libdav1d wrapper does, and refuses
   frames of more than frame_size_limit pixels before allocating them. */
GoDec *go_dav1d_open(unsigned frame_size_limit) {
	Dav1dSettings s;
	dav1d_default_settings(&s);
	s.n_threads = 1;
	s.max_frame_delay = 1;
	s.all_layers = 0;
	s.frame_size_limit = frame_size_limit;
	GoDec *d = malloc(sizeof *d);
	if (!d) return NULL;
	memset(d, 0, sizeof *d);
	if (dav1d_open(&d->c, &s) < 0) {
		free(d);
		return NULL;
	}
	return d;
}

void go_dav1d_close(GoDec *d) {
	dav1d_data_unref(&d->data);
	dav1d_picture_unref(&d->pic);
	dav1d_close(&d->c);
	free(d);
}

/* go_dav1d_data gives a buffer of n bytes for the next temporal unit, which
   Go fills and go_dav1d_send sends. The pictures it yields carry ts. */
uint8_t *go_dav1d_data(GoDec *d, size_t n, int64_t ts) {
	dav1d_data_unref(&d->data);
	uint8_t *p = dav1d_data_create(&d->data, n);
	if (p) d->data.m.timestamp = ts;
	return p;
}

int go_dav1d_send(GoDec *d) { return dav1d_send_data(d->c, &d->data); }

size_t go_dav1d_pending(GoDec *d) { return d->data.sz; }

int go_dav1d_get(GoDec *d) {
	dav1d_picture_unref(&d->pic);
	return dav1d_get_picture(d->c, &d->pic);
}

/* go_dav1d_pic writes width, height, layout, bits per component, the two
   strides and the timestamp into out[7] and the three plane pointers into
   planes[3]. */
void go_dav1d_pic(GoDec *d, int64_t *out, uint8_t **planes) {
	out[0] = d->pic.p.w;
	out[1] = d->pic.p.h;
	out[2] = d->pic.p.layout;
	out[3] = d->pic.p.bpc;
	out[4] = d->pic.stride[0];
	out[5] = d->pic.stride[1];
	out[6] = d->pic.m.timestamp;
	for (int i = 0; i < 3; i++) planes[i] = d->pic.data[i];
}

/* go_dav1d_flush drops the pending data, the pictures, the references and
   the sequence header. */
void go_dav1d_flush(GoDec *d) {
	dav1d_data_unref(&d->data);
	dav1d_picture_unref(&d->pic);
	dav1d_flush(d->c);
}
