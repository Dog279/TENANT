//go:build darwin || linux

package osys

import (
	"errors"
	"fmt"
	"syscall"
)

func linkAppeared(path string, err error) error {
	if errors.Is(err, syscall.ELOOP) {
		return fmt.Errorf("refused: a symbolic link appeared on %s after it was checked, and the "+
			"file tools only open the exact path they checked. This is a hard boundary — it is not approvable", path)
	}
	return err
}
