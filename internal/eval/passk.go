package eval

func passK(rollouts []TaskResult) (passed int, total int) {
	for _, r := range rollouts {
		if r.Passed {
			passed++
		}
	}
	return passed, len(rollouts)
}

func PassFraction(passed, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(passed) / float64(total)
}
