package verifykit

import "net/http"

// RefuseRedirect is the shared CheckRedirect for verification CLIs. It keeps a
// trusted proxy from silently following a redirect to another origin.
func RefuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
