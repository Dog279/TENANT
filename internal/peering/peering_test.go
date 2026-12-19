package peering

import (
	"strings"
	"testing"
	"time"

	"tenant/internal/secrets"
)

func TestNewInstanceID(t *testing.T) {
	a, err := NewInstanceID()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewInstanceID()
	if a == b {
		t.Error("instance IDs must be unique")
	}
	parts := strings.Split(a, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[2]) != 4 || parts[2][0] != '4' {
		t.Errorf("not a v4 UUID: %q", a)
	}
}

func TestInviteCodec(t *testing.T) {
	iv := Invite{Name: "hub", URL: "https://h:9100", Secret: "s3cr3t", InstanceID: "id-1", Fingerprint: "fp", Expiry: nowUnix() + 3600}
	code, err := iv.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, invitePrefix) {
		t.Errorf("missing prefix: %q", code)
	}
	got, err := ParseInvite(code)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "hub" || got.URL != "https://h:9100" || got.Secret != "s3cr3t" || got.InstanceID != "id-1" || got.Fingerprint != "fp" {
		t.Errorf("roundtrip mismatch: %+v", got)
	}

	if _, err := ParseInvite("garbage"); err == nil {
		t.Error("non-prefixed code should be rejected")
	}
	if _, err := ParseInvite(invitePrefix + "!!!notbase64!!!"); err == nil {
		t.Error("corrupt base64 should be rejected")
	}
	expired := Invite{Name: "h", URL: "u", Secret: "s", InstanceID: "i", Expiry: nowUnix() - 10}
	ec, _ := expired.Encode()
	if _, err := ParseInvite(ec); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired code should be rejected, got %v", err)
	}
	missing := Invite{Name: "h", Expiry: nowUnix() + 99}
	mc, _ := missing.Encode()
	if _, err := ParseInvite(mc); err == nil {
		t.Error("invite missing required fields should be rejected")
	}
}

func TestStore_PersistAndProtection(t *testing.T) {
	dir := t.TempDir()
	s, _ := LoadStore(dir)
	if err := s.Put(&Peer{Name: "edge", InstanceID: "i-edge", Token: "tok", Dial: true, URL: "https://edge:9100"}); err != nil {
		t.Fatal(err)
	}
	if report := secrets.Probe(PeersPath(dir)); !report.Protected {
		t.Errorf("peers.json is not protected: %+v", report)
	}
	s2, _ := LoadStore(dir)
	p, ok := s2.Get("edge")
	if !ok || p.InstanceID != "i-edge" || p.Token != "tok" || !p.Dial {
		t.Fatalf("reload mismatch: %+v ok=%v", p, ok)
	}
	if got := s2.List(); len(got) != 1 {
		t.Errorf("List len = %d, want 1", len(got))
	}
	if err := s2.Remove("edge"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Get("edge"); ok {
		t.Error("Remove did not delete")
	}
}

func TestPairing(t *testing.T) {
	hubDir, spokeDir := t.TempDir(), t.TempDir()
	hub, _ := LoadStore(hubDir)
	spoke, _ := LoadStore(spokeDir)

	code, err := hub.CreateInvite("hub", "hub-instance", "https://hub:9100", "fp-hub", time.Hour, "spoke")
	if err != nil {
		t.Fatal(err)
	}
	hp, _ := hub.Get("spoke")
	if hp.Dial || hp.URL != "" || hp.Token == "" {
		t.Fatalf("hub slot wrong: %+v", hp)
	}

	got, err := spoke.AcceptInvite(code, "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Dial || got.URL != "https://hub:9100" || got.InstanceID != "hub-instance" || got.Fingerprint != "fp-hub" {
		t.Fatalf("spoke record wrong: %+v", got)
	}
	if got.Token != hp.Token {
		t.Fatal("joiner token != hub-accepted token")
	}
	if _, _, ok := hub.VerifyToken(got.Token); !ok {
		t.Error("hub should accept the joiner's token")
	}
	if _, _, ok := hub.VerifyToken("wrong"); ok {
		t.Error("hub must reject a wrong token")
	}
	if _, _, ok := hub.VerifyToken(""); ok {
		t.Error("empty token must never match")
	}
}

func TestInviteExpiryGatesVerify(t *testing.T) {
	dir := t.TempDir()
	hub, _ := LoadStore(dir)
	code, _ := hub.CreateInvite("hub", "i", "https://h", "", -1*time.Second, "spoke")
	iv, _ := ParseInvite(code)
	_ = iv
	p, _ := hub.Get("spoke")
	if _, _, ok := hub.VerifyToken(p.Token); ok {
		t.Error("expired unused invite must not verify")
	}
	hub.CreateInvite("hub", "i", "https://h", "", time.Hour, "spoke")
	p, _ = hub.Get("spoke")
	if _, _, ok := hub.VerifyToken(p.Token); !ok {
		t.Fatal("live invite should verify")
	}
	if err := hub.MarkAuthenticated("spoke"); err != nil {
		t.Fatal(err)
	}
	if p, _ := hub.Get("spoke"); p.InviteExpiry != 0 {
		t.Error("MarkAuthenticated should clear InviteExpiry")
	}
}

func TestRevoke(t *testing.T) {
	dir := t.TempDir()
	hub, _ := LoadStore(dir)
	hub.CreateInvite("hub", "i", "https://h", "", time.Hour, "spoke")
	hub.MarkAuthenticated("spoke")
	p, _ := hub.Get("spoke")
	tok := p.Token
	if _, _, ok := hub.VerifyToken(tok); !ok {
		t.Fatal("precondition: token should verify")
	}
	ok, err := hub.Revoke("spoke")
	if err != nil || !ok {
		t.Fatalf("revoke failed: ok=%v err=%v", ok, err)
	}
	if _, _, ok := hub.VerifyToken(tok); ok {
		t.Error("revoked token must not verify")
	}
}

func TestRotateStagedPull(t *testing.T) {
	dir := t.TempDir()
	hub, _ := LoadStore(dir)
	hub.CreateInvite("hub", "i", "https://h", "", time.Hour, "spoke")
	hub.MarkAuthenticated("spoke")
	old := mustToken(t, hub, "spoke")

	newSec, err := hub.Rotate("spoke")
	if err != nil {
		t.Fatal(err)
	}
	if newSec == old {
		t.Fatal("rotate must mint a different secret")
	}
	if _, pending, ok := hub.VerifyToken(old); !ok || pending {
		t.Errorf("old token should still verify (not pending) during rotation: ok=%v pending=%v", ok, pending)
	}
	if _, pending, ok := hub.VerifyToken(newSec); !ok || !pending {
		t.Errorf("new token should verify AND report pending: ok=%v pending=%v", ok, pending)
	}

	reloaded, _ := LoadStore(dir)
	if _, _, ok := reloaded.VerifyToken(old); !ok {
		t.Error("after crash before confirm, OLD token must still verify (no zero-valid-token window)")
	}
	if _, _, ok := reloaded.VerifyToken(newSec); !ok {
		t.Error("after crash before confirm, NEW token must still verify")
	}

	if err := hub.ConfirmRotation("spoke"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := hub.VerifyToken(old); ok {
		t.Error("after confirm, OLD token must stop verifying")
	}
	if _, pending, ok := hub.VerifyToken(newSec); !ok || pending {
		t.Errorf("after confirm, NEW token is the active token: ok=%v pending=%v", ok, pending)
	}

	hub.Revoke("spoke")
	if _, err := hub.Rotate("spoke"); err == nil {
		t.Error("rotate on a revoked peer should error")
	}
}

func TestDoubleRotateRefused(t *testing.T) {
	dir := t.TempDir()
	hub, _ := LoadStore(dir)
	hub.CreateInvite("hub", "i", "https://h", "", time.Hour, "spoke")
	hub.MarkAuthenticated("spoke")

	sec1, err := hub.Rotate("spoke")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Rotate("spoke"); err == nil {
		t.Fatal("a second rotate before adoption must be refused")
	}
	if _, pending, ok := hub.VerifyToken(sec1); !ok || !pending {
		t.Errorf("first pending secret must survive the refused second rotate: ok=%v pending=%v", ok, pending)
	}
	if err := hub.ConfirmRotation("spoke"); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Rotate("spoke"); err != nil {
		t.Errorf("rotate after ConfirmRotation should succeed: %v", err)
	}
}

func TestSetShareDefaultsDeny(t *testing.T) {
	dir := t.TempDir()
	hub, _ := LoadStore(dir)
	hub.CreateInvite("hub", "i", "https://h", "", time.Hour, "spoke")
	p, _ := hub.Get("spoke")
	if p.Share.Wiki || p.Share.Memory || p.Share.Skills || p.Share.Exec || p.Share.LLM {
		t.Fatalf("share policy must default all-deny, got %+v", p.Share)
	}
	if err := hub.SetShare("spoke", "wiki", true); err != nil {
		t.Fatal(err)
	}
	if p, _ := hub.Get("spoke"); !p.Share.Wiki || p.Share.Memory {
		t.Errorf("only wiki should be on: %+v", p.Share)
	}
	if err := hub.SetShare("spoke", "bogus", true); err == nil {
		t.Error("unknown share key should error")
	}
	if err := hub.SetShare("nope", "wiki", true); err == nil {
		t.Error("unknown peer should error")
	}
}

func TestRename(t *testing.T) {
	dir := t.TempDir()
	s, _ := LoadStore(dir)
	s.Put(&Peer{Name: "long-hostname.local", InstanceID: "id1", Token: "tok", Dial: true, Share: SharePolicy{Wiki: true}})

	if err := s.Rename("long-hostname.local", "mac"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("long-hostname.local"); ok {
		t.Error("old name should be gone")
	}
	p, ok := s.Get("mac")
	if !ok || p.Token != "tok" || !p.Share.Wiki || p.InstanceID != "id1" || p.Name != "mac" {
		t.Fatalf("rename should preserve everything under the new name: %+v ok=%v", p, ok)
	}
	if r, _ := LoadStore(dir); func() bool { _, ok := r.Get("mac"); return ok }() == false {
		t.Error("rename should persist")
	}
	if err := s.Rename("nope", "x"); err == nil {
		t.Error("renaming an unknown peer should error")
	}
	s.Put(&Peer{Name: "other", InstanceID: "id2"})
	if err := s.Rename("mac", "other"); err == nil {
		t.Error("renaming onto an existing name should error")
	}
}

func mustToken(t *testing.T, s *Store, name string) string {
	t.Helper()
	p, ok := s.Get(name)
	if !ok {
		t.Fatalf("no peer %q", name)
	}
	return p.Token
}
