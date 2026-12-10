// +gobra

package p

type pass struct{ ok bool }

func prove(n int) *pass {
	if n != 1 {
		return nil
	}
	return &pass{ok: true}
}
