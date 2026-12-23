package mediacodec

// Session returns the backend session behind an encoder's SetBitrate
// layer, which changes when SetBitrate opens a new one.
var Session = session
