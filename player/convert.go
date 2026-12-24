package player

// converter turns decoded samples into the output's sample rate and
// channel count: it mixes the channels first, then resamples with cubic
// (Catmull-Rom) interpolation. It keeps state across calls, so a stream
// converts without seams; reset it after a seek.
type converter struct {
	inRate, inCh   int
	outRate, outCh int
	mix            []float32 // outCh rows of inCh weights

	// hist holds mixed input frames not yet consumed. hist frame 0 is the
	// one before the interpolation interval, so output frames lie at or
	// after hist frame 1.
	hist []float32
	// phase is the position of the next output frame after hist frame 1,
	// in units of 1/outRate input frames.
	phase  int64
	primed bool
	mixed  []float32
	out    []float32
}

func newConverter(inRate, inCh, outRate, outCh int) *converter {
	return &converter{inRate: inRate, inCh: inCh, outRate: outRate, outCh: outCh, mix: mixMatrix(inCh, outCh)}
}

func (c *converter) matches(inRate, inCh int) bool { return c.inRate == inRate && c.inCh == inCh }

func (c *converter) reset() {
	c.hist, c.phase, c.primed = c.hist[:0], 0, false
}

// convert returns the output frames for in, interleaved samples at the
// input rate and channel count. The result is valid until the next call.
func (c *converter) convert(in []float32) []float32 {
	frames := len(in) / c.inCh
	c.mixed = c.mixInto(c.mixed[:0], in[:frames*c.inCh])
	if c.inRate == c.outRate {
		return c.mixed
	}
	if !c.primed && frames > 0 {
		// The first frame stands in for the one before it.
		c.hist = append(c.hist, c.mixed[:c.outCh]...)
		c.primed = true
	}
	c.hist = append(c.hist, c.mixed...)
	return c.resample()
}

// flush returns the frames the resampler still holds at the end of a
// stream.
func (c *converter) flush() []float32 {
	if c.inRate == c.outRate || !c.primed {
		return nil
	}
	n := len(c.hist) / c.outCh
	// Repeat the last frame so the interpolation reaches past it, up to
	// where the stream ends: one input frame after its last.
	end := int64(n-1) * int64(c.outRate)
	for range 2 {
		c.hist = append(c.hist, c.hist[(n-1)*c.outCh:n*c.outCh]...)
	}
	out := c.resampleUntil(end)
	c.reset()
	return out
}

func (c *converter) resample() []float32 { return c.resampleUntil(-1) }

// resampleUntil interpolates every output frame whose four input frames
// are in hist, and when limit is not negative only those before it.
func (c *converter) resampleUntil(limit int64) []float32 {
	ch := c.outCh
	n := int64(len(c.hist) / ch)
	out := c.out[:0]
	step, unit := int64(c.inRate), int64(c.outRate)
	for {
		i := c.phase / unit
		if i+3 >= n || (limit >= 0 && c.phase >= limit) {
			break
		}
		t := float32(c.phase%unit) / float32(unit)
		base := int(i) * ch
		for k := 0; k < ch; k++ {
			xm1 := c.hist[base+k]
			x0 := c.hist[base+ch+k]
			x1 := c.hist[base+2*ch+k]
			x2 := c.hist[base+3*ch+k]
			out = append(out, x0+0.5*t*(x1-xm1+t*(2*xm1-5*x0+4*x1-x2+t*(3*(x0-x1)+x2-xm1))))
		}
		c.phase += step
	}
	drop := c.phase / unit
	if drop > 0 {
		drop = min(drop, n)
		c.hist = c.hist[:copy(c.hist, c.hist[int(drop)*ch:])]
		c.phase -= drop * unit
	}
	c.out = out
	return out
}

func (c *converter) mixInto(dst, in []float32) []float32 {
	if c.inCh == c.outCh {
		return append(dst, in...)
	}
	for f := 0; f+c.inCh <= len(in); f += c.inCh {
		frame := in[f : f+c.inCh]
		for o := 0; o < c.outCh; o++ {
			row := c.mix[o*c.inCh : (o+1)*c.inCh]
			var s float32
			for i, w := range row {
				s += w * frame[i]
			}
			dst = append(dst, s)
		}
	}
	return dst
}

// mixMatrix maps inCh channels in WAV order (FL FR FC LFE BL BR SL SR,
// with the layouts of 3, 4 and 5 channels as audiocodec returns them) to
// one or two. Centre and surrounds go in at -3 dB and the low-frequency
// channel is left out; each row is scaled so the sum cannot clip.
func mixMatrix(inCh, outCh int) []float32 {
	const c = 0.70710677
	var left, right []float32
	switch inCh {
	case 1:
		left, right = []float32{1}, []float32{1}
	case 2:
		left, right = []float32{1, 0}, []float32{0, 1}
	case 3: // FL FR FC
		left, right = []float32{1, 0, c}, []float32{0, 1, c}
	case 4: // FL FR BL BR
		left, right = []float32{1, 0, c, 0}, []float32{0, 1, 0, c}
	case 5: // FL FR FC BL BR
		left, right = []float32{1, 0, c, c, 0}, []float32{0, 1, c, 0, c}
	case 6: // FL FR FC LFE BL BR
		left, right = []float32{1, 0, c, 0, c, 0}, []float32{0, 1, c, 0, 0, c}
	default: // 7.1 and anything wider: even channels left, odd right
		left, right = make([]float32, inCh), make([]float32, inCh)
		for i := range inCh {
			if i == 3 && inCh >= 8 {
				continue // LFE
			}
			if i%2 == 0 {
				left[i] = 1
			} else {
				right[i] = 1
			}
		}
		if inCh >= 8 {
			left[2], right[2] = c, c
		}
	}
	normalize(left)
	normalize(right)
	if outCh == 2 {
		return append(left, right...)
	}
	mono := make([]float32, inCh)
	for i := range mono {
		mono[i] = (left[i] + right[i]) / 2
	}
	if inCh == 1 {
		mono[0] = 1
	}
	return mono
}

func normalize(row []float32) {
	var sum float32
	for _, w := range row {
		sum += w
	}
	if sum > 1 {
		for i := range row {
			row[i] /= sum
		}
	}
}
