package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func ForgetArchived(dir string, m Match, apply bool) (dropped, tombstoned int, err error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.ndjson.gz"))
	if err != nil {
		return 0, 0, err
	}
	for _, path := range files {
		log, ok := archiveLog(filepath.Base(path))
		if !ok {
			continue
		}
		d, t, err := forgetArchive(path, log == SecurityLog, m, apply)
		if err != nil {
			return dropped, tombstoned, err
		}
		dropped += d
		tombstoned += t
	}
	return dropped, tombstoned, nil
}

func archiveLog(name string) (string, bool) {
	name, ok := strings.CutSuffix(name, ".ndjson.gz")
	if i := strings.LastIndexByte(name, '-'); ok && i > 0 {
		if j := strings.LastIndexByte(name[:i], '-'); j > 0 {
			return name[:j], true
		}
	}
	return "", false
}

func forgetArchive(path string, security bool, m Match, apply bool) (dropped, tombstoned int, err error) {
	var kept [][]byte
	err = readLines(path, func(line []byte) error {
		var obj map[string]json.RawMessage
		var session, trace string
		if json.Unmarshal(line, &obj) == nil {
			_ = json.Unmarshal(obj["session_id"], &session)
			_ = json.Unmarshal(obj["trace_id"], &trace)
		}
		switch {
		case !m.Selects(session, trace):
		case !security:
			dropped++
			return nil
		default:
			tomb, _ := json.Marshal(Tombstone)
			if string(obj["msg"]) == string(tomb) {
				break
			}
			obj["msg"] = tomb
			for _, k := range []string{"data", "dtypes", "salt"} {
				delete(obj, k)
			}
			line, _ = json.Marshal(obj)
			tombstoned++
		}
		kept = append(kept, bytes.Clone(line))
		return nil
	})
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return 0, 0, nil
	case err != nil:
		return 0, 0, err
	case !apply || dropped+tombstoned == 0:
		return dropped, tombstoned, nil
	case len(kept) == 0:
		return dropped, tombstoned, os.Remove(path)
	}
	if err := writeArchive(path, kept); err != nil {
		return 0, 0, err
	}
	return dropped, tombstoned, nil
}
