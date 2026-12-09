package thesvcs

import (
	"crypto/tls"
	"net/http"
	"valluvapp/logging"
)

func wrapTLSDebugHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && logger != nil && logger.IsEnabled(MODULE_NAME, logging.LevelDebug) {
			cn := ""
			if len(r.TLS.VerifiedChains) > 0 && len(r.TLS.VerifiedChains[0]) > 0 {
				cn = r.TLS.VerifiedChains[0][0].Subject.CommonName
			} else if len(r.TLS.PeerCertificates) > 0 {
				cn = r.TLS.PeerCertificates[0].Subject.CommonName
			}
			logger.Debug(MODULE_NAME, "tls.request", r.Context(),
				tls.VersionName(r.TLS.Version), r.TLS.CurveID.String(), cn, r.Method, r.URL.Path)
		}
		next.ServeHTTP(w, r)
	})
}
