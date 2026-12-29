//go:build !unix

package agentkit

// checkPrivate has no mode bits or owner to judge by here.
func checkPrivate(string) error { return nil }
