package main

import (
	"net/http"
	"strings"
)

func newHTTPServer(address string, router, rpc http.Handler, tlsEnabled bool) *http.Server {
	protocols := &http.Protocols{}
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(tlsEnabled)
	protocols.SetUnencryptedHTTP2(!tlsEnabled)

	return &http.Server{
		Addr:      address,
		Protocols: protocols,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			contentType, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
			if r.ProtoMajor == 2 && (contentType == "application/grpc" || strings.HasPrefix(contentType, "application/grpc+")) {
				rpc.ServeHTTP(w, r)
				return
			}
			router.ServeHTTP(w, r)
		}),
	}
}
