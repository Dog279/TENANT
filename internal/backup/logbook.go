package backup

import (
	"path"
	"path/filepath"
	"regexp"
)

var mirrorDay = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(\.\d+)?\.log$`)

func logbookFile(abs, logsDir string) (sqlite, mirror bool) {
	rel, err := filepath.Rel(canonical(logsDir), canonical(abs))
	if err != nil || !filepath.IsLocal(rel) {
		return false, false
	}
	rel = filepath.ToSlash(rel)
	dir := path.Dir(rel)
	return rel == "logbook.db", dir != "." && dir != "archive" && path.Dir(dir) == "." && mirrorDay.MatchString(path.Base(rel))
}
