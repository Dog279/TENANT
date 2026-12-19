package privacy

import (
	"bufio"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"time"

	"tenant/internal/fsperm"
)

const ledgerFile = "privacy-ledger.jsonl"

type ledgerLine struct {
	At     time.Time `json:"at"`
	Backup string    `json:"backup,omitempty"`
	Forget bool      `json:"forget,omitempty"`
}

func NoteBackup(d Data, path string, at time.Time) error {
	return appendLedger(d, ledgerLine{At: at.UTC(), Backup: path})
}

func appendLedger(d Data, l ledgerLine) error {
	b, _ := json.Marshal(l)
	f, err := fsperm.OpenFile(d.path(ledgerFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func BackupsBeforeForget(d Data) (last time.Time, backups []string, err error) {
	f, err := os.Open(d.path(ledgerFile))
	if errors.Is(err, fs.ErrNotExist) {
		return last, nil, nil
	}
	if err != nil {
		return last, nil, err
	}
	defer f.Close()
	var made []ledgerLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l ledgerLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Forget && l.At.After(last) {
			last = l.At
		}
		if l.Backup != "" {
			made = append(made, l)
		}
	}
	for _, l := range made {
		if l.At.Before(last) && exists(l.Backup) {
			backups = append(backups, l.Backup)
		}
	}
	return last, backups, sc.Err()
}
