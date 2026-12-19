package dashboard

import (
	"bytes"
	"net/http"
	"strings"
)

func setSSEHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
}

func flush(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func patchElements(selector, mode, elements string) []byte {
	elements = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(elements)
	var b bytes.Buffer
	b.WriteString("event: datastar-patch-elements\n")
	if mode != "" {
		b.WriteString("data: mode " + mode + "\n")
	}
	if selector != "" {
		b.WriteString("data: selector " + selector + "\n")
	}
	for _, line := range strings.Split(strings.TrimRight(elements, "\n"), "\n") {
		b.WriteString("data: elements ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	return b.Bytes()
}

func writeDatastarPatch(w http.ResponseWriter, elements string) error {
	setSSEHeaders(w)
	_, err := w.Write(patchElements("", "", elements))
	flush(w)
	return err
}
