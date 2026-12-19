package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"tenant/internal/logs/catalog"
	"tenant/internal/logs/event"
	"tenant/internal/plugins/discord"
)

var (
	extNSRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,15}$`)
	extIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

func (r *relay) handleExtApprove(in discord.Interaction) {
	verdict, ns, id, ok := parseExtButtonID(in.CustomID)
	if !ok {
		return
	}
	ack := func(msg string) {
		if r.approver == nil || r.approver.io == nil {
			return
		}
		if err := r.approver.io.RespondInteraction(context.Background(), in.ID, in.Token, msg); err != nil {
			discord.AckFailed.Log(context.Background(), "click", "external approval "+ns+"/"+id, "err", err)
		}
	}
	if r.dataDir == "" {
		ack("⚠️ " + id + ": no data dir configured — verdict not recorded.")
		return
	}
	dir := filepath.Join(r.dataDir, "approvals", ns)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		ack("⚠️ " + id + ": couldn't record the verdict (" + ns + " dir unavailable).")
		return
	}
	ctx := event.WithApproval(context.Background(), "ext:"+ns+":"+id)
	kv := []any{"category", "external", "action", ns + "/" + id, "origin", "discord", "via", "operator",
		"actor", "discord:" + in.UserID, "surface", "discord"}
	if verdict != "approve" {
		_ = catalog.ApprovalNo.Audit(ctx, kv...)
	} else if catalog.ApprovalYes.Gate(ctx, append(kv, "grant", "once")...) != nil {
		ack("⚠️ " + id + ": the Security log can't be written, so the approval was not given.")
		return
	}
	marker := filepath.Join(dir, id+"."+verdict)
	if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+" via button by "+in.UserID+"\n"), 0o644); err != nil {
		ack("⚠️ " + id + ": couldn't record the verdict.")
		return
	}
	if verdict == "approve" {
		ack("✅ **" + id + "** approved — recorded; the requesting automation will act and report.")
	} else {
		ack("⛔ **" + id + "** dismissed.")
	}
}

func parseExtButtonID(custom string) (verdict, ns, id string, ok bool) {
	var rest string
	switch {
	case strings.HasPrefix(custom, "ext-approve:"):
		verdict, rest = "approve", strings.TrimPrefix(custom, "ext-approve:")
	case strings.HasPrefix(custom, "ext-deny:"):
		verdict, rest = "deny", strings.TrimPrefix(custom, "ext-deny:")
	default:
		return "", "", "", false
	}
	ns, id, found := strings.Cut(rest, ":")
	if !found || !extNSRe.MatchString(ns) || !extIDRe.MatchString(id) {
		return "", "", "", false
	}
	return verdict, ns, id, true
}
