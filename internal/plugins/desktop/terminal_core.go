// +gobra

package desktop

type kind int

const (
	plain kind = iota
	pointer
	keys
)

type terminalRule int

const (
	passes terminalRule = iota
	noKeys
	onlyAClick
)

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
