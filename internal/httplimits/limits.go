package httplimits

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"
)

const (
	ReadHeaderTimeout    = 5 * time.Second
	IdleTimeout          = 90 * time.Second
	ResponseWriteTimeout = 30 * time.Second
	MaxHeaderBytes       = 64 << 10
)

func Configure(srv *http.Server) {
	srv.ReadHeaderTimeout = ReadHeaderTimeout
	srv.IdleTimeout = IdleTimeout
	srv.MaxHeaderBytes = MaxHeaderBytes
	srv.ErrorLog = slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn)
}

func Protect(next http.Handler, maxBodyBytes int64, writeTimeout time.Duration, isStreaming func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if maxBodyBytes > 0 && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
			if r.ContentLength > maxBodyBytes {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
					return
				}
				http.Error(w, "could not read request body", http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
		}

		streaming := isStreaming != nil && isStreaming(r)
		if writeTimeout > 0 && !streaming {
			controller := http.NewResponseController(w)
			if err := controller.SetWriteDeadline(time.Now().Add(writeTimeout)); err == nil {
				defer controller.SetWriteDeadline(time.Time{})
			}
		}
		next.ServeHTTP(w, r)
	})
}
