package agent

import "time"

func SetJudgeCooldownForTest(d time.Duration) func() {
	old := judgeCooldown
	judgeCooldown = d
	return func() { judgeCooldown = old }
}
