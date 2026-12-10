// +gobra

package fleet

// gate_core.go: what a fleet machine leaves to its master and what it refuses
// by itself, as a verified core (docs/VERIFIED-CORES.md). gate.go reads the
// machine's state, asks the master and writes the audit record; this file
// decides.
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments, and
// the Gobra verifier checks them against the code beside them for every input.
// The claims built on these functions are in gate_claims.gobra.

// Ceiling is the limit a machine sets on itself, in its own child.json,
// which its master cannot lift.
type Ceiling string

const (
	// CeilingFull: the machine does whatever its master approves.
	CeilingFull Ceiling = "full"
	// CeilingNoExec: the machine refuses every action that runs a command.
	CeilingNoExec Ceiling = "no-exec"
	// CeilingReadOnly: the machine refuses every action that needs approval.
	CeilingReadOnly Ceiling = "read-only"
)

/*@
// within is what a machine's own limits leave to its master: the machine is
// serving (not paused, its child.json readable), and its ceiling is full, or
// it is no-exec and the action runs no command. Every other ceiling, a word
// that is none of the three included, leaves nothing.
ghost
decreases
pure func within(serving bool, c Ceiling, runsCommand bool) bool {
	return serving && (c == CeilingFull || (c == CeilingNoExec && !runsCommand))
}
@*/

// forMaster is evidence that the machine's own limits leave an action to its
// master. Only leaveToMaster makes one, and the gate asks the master only
// when it holds one.
type forMaster struct{ ceiling Ceiling }

// leaveToMaster decides, for one action a tool asks approval for, whether the
// machine's own limits leave it to the master. serving is false while the
// machine is paused or its child.json cannot be read; runsCommand says
// whether allowing the action runs a command on the machine.
//
// claim: the result is evidence exactly when within(serving, c, runsCommand).
// Checked by Gobra.
//
// @ ensures m != nil ==> acc(m) && m.ceiling == c && within(serving, c, runsCommand)
// @ ensures m == nil ==> !within(serving, c, runsCommand)
// @ decreases
func leaveToMaster(serving bool, c Ceiling, runsCommand bool) (m *forMaster) {
	if !serving {
		return nil
	}
	if c == CeilingFull || (c == CeilingNoExec && !runsCommand) {
		return &forMaster{ceiling: c}
	}
	return nil
}

// gateAnswer is the gate's answer to the tool: yes only with the evidence
// that the action was the master's to decide, and only when the master said
// yes. master is the master's answer, which the gate has only when it asked.
//
// claim: the result is m != nil && master. Checked by Gobra.
//
// @ requires m != nil ==> acc(m, 1/2)
// @ ensures m != nil ==> acc(m, 1/2)
// @ ensures res == (m != nil && master)
// @ decreases
func gateAnswer(m *forMaster, master bool) (res bool) {
	return m != nil && master
}
