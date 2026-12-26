package compress

import "tenant/internal/memory/archive"

const (
	elidedBytes  = 100
	summaryBytes = 1200 * 4
)

func Reopened(msgs []archive.Replayed) int {
	kept, exchange, exchanges, results := 0, 0, 0, 0
	for i := len(msgs) - 1; i >= 0; i-- {
		n := msgs[i].Bytes
		if msgs[i].Role == "tool" {
			results++
			if results > microcompactProtect && n >= microcompactMinBytes {
				n = elidedBytes
			}
		}
		exchange += n
		if msgs[i].Role != "user" || i == 0 {
			continue
		}
		if exchanges >= floorExchanges && (kept+exchange)/4 > defaultTailTokens {
			break
		}
		kept, exchange, exchanges = kept+exchange, 0, exchanges+1
	}
	if exchanges == 0 || len(msgs) < defaultMinMessages {
		return kept + exchange
	}
	return kept + summaryBytes
}
