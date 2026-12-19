package distill

import "tenant/internal/memory/cosine"

func cosineSim(a, b []float32) float64 {
	return cosine.Similarity(a, b)
}
