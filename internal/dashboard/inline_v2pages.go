package dashboard

import "net/http"

func (s *Server) createDone(w http.ResponseWriter, r *http.Request, page, msg string, region func() (string, error)) {
	s.createReply(w, r, page, msg, "", region)
}

func (s *Server) createWarn(w http.ResponseWriter, r *http.Request, page, warn string, region func() (string, error)) {
	s.createReply(w, r, page, "", warn, region)
}

func (s *Server) createReply(w http.ResponseWriter, r *http.Request, page, msg, warn string, region func() (string, error)) {
	s.formReply(w, r, page, msg, warn, func() (string, error) { return "", nil })
	if r.Header.Get("Datastar-Request") == "" {
		return
	}
	body, err := region()
	if err != nil {
		RenderFailed.Log(r.Context(), "page", page, "err", err)
		return
	}
	if body != "" {
		_, _ = w.Write(patchElements("", "replace", body))
		flush(w)
	}
}
