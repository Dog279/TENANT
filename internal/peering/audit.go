package peering

import (
	"context"

	"tenant/internal/logs/catalog"
)

func paired(peer, instance string, dial bool) {
	direction := "inbound"
	if dial {
		direction = "outbound"
	}
	_ = catalog.PeerPaired.Audit(context.Background(),
		"peer", peer, "instance", instance, "direction", direction, "actor", "operator", "surface", "peering")
}

func unpaired(peer, how string) {
	_ = catalog.PeerUnpaired.Audit(context.Background(), "peer", peer, "how", how, "actor", "operator", "surface", "peering")
}
