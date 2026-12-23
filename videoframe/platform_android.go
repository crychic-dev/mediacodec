//go:build android

package videoframe

// platformBackends lists the NDK media extractor.
func platformBackends() []backend { return []backend{{extractorName, extractMediaExtractor}} }
