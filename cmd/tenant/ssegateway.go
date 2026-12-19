package main

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func guardSSEGateway(addr, token string, next http.Handler) http.Handler {
	bindHost, bindPort, err := net.SplitHostPort(addr)
	if err != nil {
		bindHost, bindPort = addr, ""
	}
	loopbackOnly := isLoopbackAddr(bindHost)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopbackOnly && !loopbackGatewayHost(r.Host, bindPort) {
			http.Error(w, "unrecognized gateway host: use 127.0.0.1 or localhost", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !gatewayOriginAllowed(origin, r.Host) {
			http.Error(w, "cross-origin request rejected", http.StatusForbidden)
			return
		}
		if !gatewayTokenMatches(r.Header.Get("Authorization"), token) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "missing or invalid bearer token: send the gateway's token as \"Authorization: Bearer <token>\"", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func gatewayTokenMatches(header, token string) bool {
	got, ok := strings.CutPrefix(header, "Bearer ")
	return ok && got != "" && token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func loopbackGatewayHost(hostHeader, bindPort string) bool {
	host, port, err := net.SplitHostPort(hostHeader)
	if err != nil {
		host, port = hostHeader, "80"
	}
	if bindPort != "" && bindPort != "0" && port != bindPort {
		return false
	}
	return isLoopbackAddr(strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")))
}

func gatewayOriginAllowed(origin, hostHeader string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return strings.EqualFold(u.Host, hostHeader)
}
