package fsperm

import "strings"

var sqliteURIPath = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")

func SQLiteURIPath(path string) string { return sqliteURIPath.Replace(path) }
