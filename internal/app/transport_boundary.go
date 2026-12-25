package app

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// transport_boundary.go holds the guards every local transport needs. Stdio,
// unix sockets, loopback HTTP and the dashboard share the same framing cap,
// deadline budget and browser-origin checks so one surface cannot be hardened
// while another silently keeps the old hole.

// transportOriginAllowedParsed applies the loopback-host and exact-origin
// checks to an already parsed Origin. The caller keeps the URL parser local so
// its accepted schemes stay explicit.
func transportOriginAllowedParsed(r *http.Request, u *url.URL) bool {
	return transportLoopbackHost(r) && u.Host == r.Host
}

// transportLoopbackHost rejects DNS rebinding: a hostile name resolving to
// 127.0.0.1 would otherwise pass an Origin==Host comparison.
func transportLoopbackHost(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return isLoopbackHost(strings.Trim(host, "[]"))
}

// transportSameOrigin requires Origin to equal r.Host exactly. A different
// localhost port is still a different origin. Requests without Origin (curl,
// CLI clients) are allowed.
func transportSameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return u.Host == r.Host
}

// armTransportWriteDeadline bounds one socket write. Stdio writers do not
// expose SetWriteDeadline and stay exempt.
func armTransportWriteDeadline(w io.Writer, timeout time.Duration) {
	if c, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = c.SetWriteDeadline(time.Now().Add(timeout))
	}
}

// armTransportReadDeadline refreshes the read clock before one frame read.
func armTransportReadDeadline(c net.Conn, timeout time.Duration) {
	_ = c.SetReadDeadline(time.Now().Add(timeout))
}

// readTransportFrame enforces the shared frame cap on one buffered reader.
func readTransportFrame(br *bufio.Reader) ([]byte, error) {
	return readFrame(br)
}

// boundTransportBody applies the shared request-body cap to one connection.
func boundTransportBody(w http.ResponseWriter, r *http.Request, limit int64) io.ReadCloser {
	return http.MaxBytesReader(w, r.Body, limit)
}

type httpDeadlineWriter struct {
	http.ResponseWriter
	armed bool
}

func (w *httpDeadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *httpDeadlineWriter) arm() {
	if w.armed {
		return
	}
	w.armed = true
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(httpWriteTimeout))
}

func (w *httpDeadlineWriter) WriteHeader(status int) {
	w.arm()
	w.ResponseWriter.WriteHeader(status)
}

func (w *httpDeadlineWriter) Write(p []byte) (int, error) {
	w.arm()
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		routerAudit("http", "reason", "write-failed", "err", err.Error())
	}
	return n, err
}

// newTransportServer builds every loopback HTTP server with one timeout set.
func newTransportServer(addr string, handler http.Handler, writeTimeout time.Duration) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       httpIdleTimeout,
	}
}

// transportRefuseRedirect keeps an x-api-key from replaying to a 30x target.
func transportRefuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
