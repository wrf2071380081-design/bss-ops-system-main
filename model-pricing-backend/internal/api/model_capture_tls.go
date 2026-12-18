package api

import (
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"net/http"
	"sync"
)

// Public test CA. Only used for the designated capture endpoint, never installed system-wide.
//
//go:embed shared-ca.crt
var captureCA []byte

var sharedCaptureTransport = sync.OnceValue(func() *http.Transport {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(captureCA)
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return t
})
