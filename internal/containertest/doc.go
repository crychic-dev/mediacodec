// Package containertest holds the tests that run the codecs into and out
// of the containers of github.com/crychic-dev/mediacodec/mediaformat: the
// hardware video encoders and the audio codecs
// of github.com/crychic-dev/mediacodec/audiocodec. The container packages
// test themselves against ffmpeg alone; these need the codecs, which that
// module does not depend on.
package containertest
