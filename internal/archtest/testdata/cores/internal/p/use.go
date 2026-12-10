package p

func allowed(n int) *pass { return prove(n) }

func forged() *pass { return &pass{ok: true} }

func fresh() *pass { return new(pass) }

func several() []*pass { return []*pass{{ok: true}} }

func rewritten(p *pass) { p.ok = true }

func sneaky(n int) *pass {
	f := prove
	return f(n)
}

// None of these is the function prove: a field, a key and a method's name.
func reads(p *pass, o other) bool { return p.ok && o.prove && (other{prove: true}).prove }

type other struct{ prove bool }

var zero pass

type holder struct{ p pass }

// A method with an allowed function's name is another function.
type keeper struct{}

func (keeper) allowed(n int) *pass { return prove(n) }
