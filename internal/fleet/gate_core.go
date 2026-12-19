// +gobra

package fleet

type Ceiling string

const (
	CeilingFull     Ceiling = "full"
	CeilingNoExec   Ceiling = "no-exec"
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

type forMaster struct{ ceiling Ceiling }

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

// @ requires m != nil ==> acc(m, 1/2)
// @ ensures m != nil ==> acc(m, 1/2)
// @ ensures res == (m != nil && master)
// @ decreases
func gateAnswer(m *forMaster, master bool) (res bool) {
	return m != nil && master
}
