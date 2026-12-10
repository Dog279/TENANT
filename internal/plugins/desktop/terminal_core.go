// +gobra

package desktop

// terminal_core.go: what the Desk sends to a program that runs what it is
// given (a terminal, a code editor, the Run dialog), as a verified core
// (docs/VERIFIED-CORES.md). The drivers say which program is one
// (Target.Shell), desktop.go words the refusal, and this file decides.
//
// The file has no imports. The lines that start with "// @", and the text
// between "/*@" and "@*/", are specifications: Go reads them as comments, and
// the Gobra verifier checks them against the code beside them for every input.
// The claims built on this function are in terminal_claims.gobra.

// What an action does, for what a Target allows.
type kind int

const (
	plain   kind = iota // a left click with no key held, or the wheel
	pointer             // anything else the pointer does
	keys                // keys and text
)

// terminalRule is what the Desk does with one kind of action for one target.
type terminalRule int

const (
	passes     terminalRule = iota // nothing here is against it: the operator is asked next
	noKeys                         // a terminal has the keyboard: no keys and no text
	onlyAClick                     // a terminal takes a plain left click and the wheel, and nothing else of the pointer
)

// ruleFor decides what the Desk does with an action of kind k for a target.
// shell says the target is a terminal to the Desk, and onMenuBar that the
// action lands on the menu bar, which is the front program's.
//
// claim: a target that is no terminal passes everything; a terminal passes
// only a plain action off the menu bar, refuses keys and text as noKeys, and
// refuses the rest, a kind this file does not know included, as onlyAClick.
// Checked by Gobra.
//
// @ ensures !shell ==> r == passes
// @ ensures shell ==> (r == passes) == (k == plain && !onMenuBar)
// @ ensures shell && k == keys ==> r == noKeys
// @ ensures shell && k != keys && !(k == plain && !onMenuBar) ==> r == onlyAClick
// @ decreases
func ruleFor(shell bool, k kind, onMenuBar bool) (r terminalRule) {
	switch {
	case !shell:
		return passes
	case k == keys:
		return noKeys
	case k == plain && !onMenuBar:
		return passes
	}
	return onlyAClick
}
