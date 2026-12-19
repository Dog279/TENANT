package shadow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

type Master struct {
	KeyID         string
	Gen           uint64
	Hash          string
	ShadowOK      bool
	ShadowForeign bool
}

type Action int

const (
	Nothing Action = iota
	Push
	Pull
	Rebuild
	NeedsRecoveryKey
	Lost
)

func (a Action) String() string {
	switch a {
	case Nothing:
		return "nothing"
	case Push:
		return "push"
	case Pull:
		return "pull"
	case Rebuild:
		return "rebuild"
	case NeedsRecoveryKey:
		return "needs recovery key"
	case Lost:
		return "lost"
	}
	return fmt.Sprintf("Action(%d)", int(a))
}

type Decision struct {
	Action   Action
	Copy     Copy
	Own      bool
	Diverged bool
}

func Decide(m Master, child []Copy) Decision {
	var newest *Copy
	for i := range child {
		if c := &child[i]; c.OK && c.valid() && (newest == nil || decidesBefore(m, c, newest)) {
			newest = c
		}
	}
	switch {
	case m.ShadowForeign:
		return Decision{Action: NeedsRecoveryKey}
	case newest == nil && !m.ShadowOK && m.Gen > 0:
		return Decision{Action: Rebuild, Own: true}
	case newest == nil && m.ShadowOK && m.Gen > 0:
		return Decision{Action: Push}
	case newest == nil && !m.ShadowOK:
		return Decision{Action: Lost}
	case newest == nil:
		return Decision{Action: Nothing}
	case newest.KeyID != m.KeyID:
		return Decision{Action: NeedsRecoveryKey}
	case !m.ShadowOK && m.Gen > newest.Gen:
		return Decision{Action: Rebuild, Own: true}
	case !m.ShadowOK:
		return Decision{Action: Rebuild, Copy: *newest}
	case m.Gen > newest.Gen:
		return Decision{Action: Push}
	case m.Gen < newest.Gen:
		return Decision{Action: Pull, Copy: *newest}
	case m.Hash != newest.Hash:
		return Decision{Action: Pull, Copy: *newest, Diverged: true}
	}
	return Decision{Action: Nothing}
}

func decidesBefore(m Master, a, b *Copy) bool {
	if a.Gen != b.Gen {
		return a.Gen > b.Gen
	}
	if x, y := a.KeyID != m.KeyID, b.KeyID != m.KeyID; x != y {
		return x
	}
	if x, y := a.Hash != m.Hash, b.Hash != m.Hash; x != y {
		return x
	}
	if a.Hash != b.Hash {
		return a.Hash < b.Hash
	}
	return a.KeyID < b.KeyID
}

const (
	maxStatement       = 64 << 10
	maxStatementCopies = 4 * maxKeys * keepCopies
)

func ParseCopies(data []byte) ([]Copy, error) {
	if len(data) > maxStatement {
		return nil, errors.New("shadow: the child's statement is too large")
	}
	var copies []Copy
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&copies); err != nil {
		return nil, fmt.Errorf("shadow: the child's statement: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("shadow: the child's statement: something follows the list")
	}
	if len(copies) > maxStatementCopies {
		return nil, errors.New("shadow: the child's statement lists too many copies")
	}
	for _, c := range copies {
		if !c.valid() {
			return nil, errors.New("shadow: the child's statement: not a valid key id, generation or hash")
		}
	}
	return copies, nil
}
