package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tenant/internal/mcp"
)

// The corners: what happens when the thing that usually notices is not the
// one that does.

// With nothing watching fleet.json, the machine's own next message is what
// finds it paused or revoked: the state is checked on every one.
func TestLinkStateIsCheckedOnEveryMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Store, string) error
		notice bool
	}{
		{"paused", (*Store).Pause, false},
		{"revoked", (*Store).Revoke, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHostile(t, func(m *Manager) { m.store.watchEvery = time.Hour })
			c, id := h.raw(t, "bad")
			if err := tc.change(h.store, id); err != nil {
				t.Fatal(err)
			}
			// Nothing has looked: the socket is still held. But no call is made.
			time.Sleep(4 * testWatch)
			if m := h.status(t, id); !m.Online {
				t.Fatal("something closed the link without a watch and without a message")
			}
			if _, err := h.call(t, id, "echo", `1`); err == nil {
				t.Fatal("a call was made to a machine that is no longer confirmed")
			}
			// Its next message, whatever it is, ends the link instead of being answered.
			if err := c.send(`{"jsonrpc":"2.0","id":1,"method":"ping"}`); err != nil {
				t.Fatal(err)
			}
			c.ended()
			if m := h.awaitOnline(t, id, false); !strings.Contains(m.LastError, tc.name) {
				t.Errorf("last error = %q", m.LastError)
			}
			told := false
			for len(c.in) > 0 {
				msg := <-c.in
				told = told || (msg.Method == noticeRevoked && msg.IsNotification())
				if msg.IsResponse() {
					t.Errorf("the message was answered: %+v", msg)
				}
			}
			if told != tc.notice {
				t.Errorf("told it was revoked: %v", told)
			}
			h.intact(t)
		})
	}
}

// A machine whose record is gone from fleet.json is told it is revoked by its
// own next message, as one that is revoked is: with nothing watching, the
// reader is what finds it, and a machine fleet.json does not know is owed the
// notice like any other that was not removed.
func TestLinkAMachineWithNoRecordIsToldByItsOwnMessage(t *testing.T) {
	h := newHostile(t, func(m *Manager) { m.store.watchEvery = time.Hour })
	c, id := h.raw(t, "gone")
	var d fileData
	if err := json.Unmarshal(must(os.ReadFile(StorePath(h.dir)))(t), &d); err != nil {
		t.Fatal(err)
	}
	delete(d.Machines, id)
	writeRaw(t, StorePath(h.dir), must(json.Marshal(d))(t))
	if err := c.send(`{"jsonrpc":"2.0","id":1,"method":"ping"}`); err != nil {
		t.Fatal(err)
	}
	c.ended()
	told := 0
	for len(c.in) > 0 {
		msg := <-c.in
		if msg.Method == noticeRevoked && msg.IsNotification() {
			told++
		}
		if msg.IsResponse() {
			t.Errorf("the message was answered: %+v", msg)
		}
	}
	if told != 1 {
		t.Errorf("told it is revoked %d times, want once", told)
	}
	h.intact(t)
}

// The "revoked" notice stops a child for good, so it is not sent on a guess.
// A machine the operator removed is not told it; it dials again and is told
// "removed". Whether a machine was removed is in its record, and a refusal
// that cannot read the record at that moment could not know: it sent the
// notice, and a removed machine stopped with all its files and was never
// told to wipe them. Such a refusal now closes the link and says nothing; the
// machine's next dial is answered from a fleet.json that reads.
func TestLinkARefusalThatCannotReadTheRecordTellsNothing(t *testing.T) {
	told := make(removals, 1)
	r := newRig(t, told.hook, func(m *Manager) { m.store.watchEvery = time.Hour })
	k := r.up(t, "box")
	id := k.mach.ID
	l := r.link(t, id)
	path := StorePath(r.dir)
	// fleet.json as it is after the removal, made in a copy of it.
	side := t.TempDir()
	if err := os.WriteFile(StorePath(side), must(os.ReadFile(path))(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Open(side).Wipe(id); err != nil {
		t.Fatal(err)
	}
	removed := must(os.ReadFile(StorePath(side)))(t)

	// A refusal for a machine that is revoked, made at a moment when its
	// record cannot be read: one of the master's checks found it revoked, and
	// the file broke before refuse asked for the record.
	writeRaw(t, path, []byte("{"))
	go l.refuse(ErrRevoked)
	for deadline := time.Now().Add(waitLong); l.sess.Err() == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the link was not closed")
		}
	}
	writeRaw(t, path, removed)
	if err := k.ended("the removed child's Run"); !errors.Is(err, ErrRemoved) {
		t.Fatalf("Run returned %v, want ErrRemoved", err)
	}
	if !soon(t, told, "the manager's word that the machine was told") {
		t.Error("the machine was not told to wipe itself")
	}
}

// A machine paused or revoked between its upgrade and the end of its hello
// gets no link: the hello's answer is a message like any other.
func TestLinkStateChangesDuringTheHello(t *testing.T) {
	h := newHostile(t, func(m *Manager) { m.store.watchEvery = time.Hour })
	for name, change := range map[string]func(*Store, string) error{"paused": (*Store).Pause, "revoked": (*Store).Revoke} {
		mach, id := h.add(t, name, StateConfirmed)
		c, err := h.dialRaw(t, id, func(c *rawChild, msg mcp.Message) bool {
			if msg.Method != methodHello {
				return false
			}
			if err := change(h.store, mach.ID); err != nil {
				t.Error(err)
			}
			c.reply(msg, `{"link":1,"os":"linux","ceiling":"full"}`)
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		c.ended()
		for deadline := time.Now().Add(waitLong); ; time.Sleep(5 * time.Millisecond) {
			m := h.status(t, mach.ID)
			if m.Online {
				t.Fatalf("a machine %s during its hello has a link", name)
			}
			if strings.Contains(m.LastError, name) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s during the hello: last error = %q", name, m.LastError)
			}
		}
	}
	h.intact(t)
}

// A revoked machine that does not hang up on the notice is given a second
// and then cut off.
func TestLinkRevokedMachineThatWillNotHangUp(t *testing.T) {
	h := newHostile(t)
	c, id := h.raw(t, "bad")
	start := time.Now()
	if err := h.store.Revoke(id); err != nil {
		t.Fatal(err)
	}
	c.ended()
	if took := time.Since(start); took < 900*time.Millisecond || took > 3*time.Second {
		t.Errorf("cut off after %v, want about a second", took)
	}
	told := 0
	for len(c.in) > 0 {
		if msg := <-c.in; msg.Method == noticeRevoked {
			told++
		}
	}
	if told != 1 {
		t.Errorf("it was told %d times", told)
	}
	h.awaitOnline(t, id, false)
	h.intact(t)
}

// A machine is told it is revoked once, whoever finds it out next. The watch
// tells it and gives it a second to hang up; what it sends in that second
// finds it revoked as well, the state being checked on every message, and
// ends the link without a second notice.
func TestLinkARevokedMachineIsToldOnce(t *testing.T) {
	h := newHostile(t)
	c, id := h.raw(t, "talks-on")
	if err := h.store.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if msg := c.next(); msg.Method != noticeRevoked || !msg.IsNotification() {
		t.Fatalf("the master sent %+v, want the notice that the machine is revoked", msg)
	}
	if err := c.send(`{"jsonrpc":"2.0","id":1,"method":"ping"}`); err != nil {
		t.Fatal(err)
	}
	c.ended()
	for len(c.in) > 0 {
		if msg := <-c.in; msg.Method == noticeRevoked {
			t.Error("it was told a second time that it is revoked")
		}
	}
	h.awaitOnline(t, id, false)
	h.intact(t)
}

// A machine that is sending when it is found revoked is still told (TEN-663).
// What finds it here is its own next message, with nothing watching
// fleet.json. The master used to send the notice from the goroutine that
// reads and close the connection in the same instant, on whatever the
// machine had sent after that message. A connection closed on data nobody
// read can be reset, and a reset discards what the other side has not read
// yet: the notice. The machine was then never told, dialed again, was refused
// in the handshake and dialed on for good.
//
// The machine here holds its reader still, sends a burst and only then reads:
// the notice has to be there.
func TestLinkARevokedMachineThatIsSendingIsStillTold(t *testing.T) {
	h := newHostile(t, func(m *Manager) { m.store.watchEvery = time.Hour })
	mach, id := h.add(t, "busy", StateConfirmed)
	addressed, hold := make(chan struct{}), make(chan struct{})
	c, err := h.dialRaw(t, id, func(c *rawChild, msg mcp.Message) bool {
		switch msg.Method {
		case methodHello:
			c.reply(msg, `{"link":1,"os":"linux","ceiling":"full"}`)
		case methodAddresses:
			c.reply(msg, `{}`)
			close(addressed)
			<-hold // the reader reads nothing more until the test lets it
		default:
			return false
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	h.awaitOnline(t, mach.ID, true)
	select {
	case <-addressed:
	case <-time.After(waitLong):
		t.Fatal("the master never sent its address list")
	}
	l := h.link(t, mach.ID)
	for deadline := time.Now().Add(waitLong); l.credit.Load() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the master is still waiting for %d answers", l.credit.Load())
		}
	}

	if err := h.store.Revoke(mach.ID); err != nil {
		t.Fatal(err)
	}
	// The burst: the first frame finds the machine revoked, and the rest is
	// what the master has not read when it deals with that.
	frame := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", 8<<10) + `"}}`
	sent := make(chan int, 1)
	go func() {
		n := 0
		for ; n < 2048 && c.send(frame) == nil; n++ {
		}
		sent <- n
	}()
	time.Sleep(300 * time.Millisecond)
	close(hold)

	c.ended()
	told := 0
	for len(c.in) > 0 {
		if msg := <-c.in; msg.Method == noticeRevoked && msg.IsNotification() {
			told++
		}
	}
	if told != 1 {
		t.Errorf("a machine that was sending when it was revoked was told %d times, want once (it sent %d frames; its link ended with: %v)", told, <-sent, c.err)
	}
	if m := h.awaitOnline(t, mach.ID, false); !strings.Contains(m.LastError, "revoked") {
		t.Errorf("last error = %q", m.LastError)
	}
	h.intact(t)
}

// A machine revoked or paused while its hello is still out loses the
// connection it has, there and then, and a revoked one is told first. The
// watch reports a change once: if it found nothing to close because the
// connection was not a link yet, the master would give the hello up in its own
// time without a word, and a machine that was never told it is revoked dials
// on for good (its next handshake is refused, which it takes for a master
// that lost its fleet).
func TestLinkStateChangesWhileTheHelloIsOut(t *testing.T) {
	remove := func(s *Store, id string) error {
		if err := s.Revoke(id); err != nil {
			return err
		}
		return s.Remove(id)
	}
	for _, tc := range []struct {
		name   string
		watch  time.Duration
		change func(*Store, string) error
		notice int
	}{
		{"paused", testWatch, (*Store).Pause, 0},
		{"revoked", testWatch, (*Store).Revoke, 1},
		{"revoked and its record removed", testWatch, remove, 1},
		// A watch slow enough that the record's whole life falls between two
		// of its reads: it never reads the record, and has no change to tell
		// of. The connection is what it goes by then (Manager.sockets).
		{"its record written and removed between two reads", 20 * testWatch, remove, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The hello is given far longer than the test waits: what ends the
			// connection here is the change, not the hello's deadline.
			h := newHostile(t, func(m *Manager) { m.helloTime, m.store.watchEvery = 10*waitLong, tc.watch })
			mach, id := h.add(t, "slow", StateConfirmed)
			asked := make(chan struct{}, 1)
			c, err := h.dialRaw(t, id, func(_ *rawChild, msg mcp.Message) bool {
				if msg.Method != methodHello {
					return false
				}
				asked <- struct{}{}
				return true // and it does not answer
			})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-asked:
			case <-time.After(waitLong):
				t.Fatal("the master never said hello")
			}
			if err := tc.change(h.store, mach.ID); err != nil {
				t.Fatal(err)
			}
			c.ended()
			told := 0
			for len(c.in) > 0 {
				if msg := <-c.in; msg.Method == noticeRevoked && msg.IsNotification() {
					told++
				}
			}
			if told != tc.notice {
				t.Errorf("told it is revoked %d times, want %d", told, tc.notice)
			}
			h.mgr.mu.Lock()
			l, greeting := h.mgr.links[mach.ID], len(h.mgr.greeting)
			h.mgr.mu.Unlock()
			if l != nil {
				t.Error("the machine has a link")
			}
			// Its place among the connections that are saying hello comes back.
			for deadline := time.Now().Add(waitLong); greeting != 0; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%d connections are still saying hello", greeting)
				}
				h.mgr.mu.Lock()
				greeting = len(h.mgr.greeting)
				h.mgr.mu.Unlock()
			}
			h.intact(t)
		})
	}
}

// The same for a machine that has its link: the watch never read its record,
// which was written and removed between two of its reads, and the link is
// closed all the same, the machine told first. It sends nothing, so nothing
// else would find it out.
func TestLinkOfAMachineTheWatchNeverRead(t *testing.T) {
	h := newHostile(t, func(m *Manager) { m.store.watchEvery = 20 * testWatch })
	c, id := h.raw(t, "brief")
	if err := h.store.Revoke(id); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Remove(id); err != nil {
		t.Fatal(err)
	}
	c.ended()
	told := 0
	for len(c.in) > 0 {
		if msg := <-c.in; msg.Method == noticeRevoked && msg.IsNotification() {
			told++
		}
	}
	if told != 1 {
		t.Errorf("told it is revoked %d times, want 1", told)
	}
	// Waited for: the machine sees its connection closed a moment before the
	// master has taken the link out of its table (guard.Close closes the
	// transport, then records the end), and a removed machine is in no list
	// awaitOnline could ask.
	h.mgr.mu.Lock()
	l := h.mgr.links[id]
	h.mgr.mu.Unlock()
	for deadline := time.Now().Add(waitLong); l != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the machine still has its link")
		}
		h.mgr.mu.Lock()
		l = h.mgr.links[id]
		h.mgr.mu.Unlock()
	}
	h.intact(t)
}

// The same, seen from the machine: its child is told, stops, and does not
// dial again. Its own answer to the hello is what is slow here.
func TestLinkChildRevokedWhileItsHelloIsOut(t *testing.T) {
	r := newRig(t, func(m *Manager) { m.helloTime = 10 * waitLong })
	k := r.kid(t, "box", StateConfirmed)
	answering, release := make(chan struct{}, 1), make(chan struct{})
	t.Cleanup(func() { close(release) })
	k.c.cfg.Hello = func() *UpdateReport {
		answering <- struct{}{}
		<-release
		return nil
	}
	k.start()
	select {
	case <-answering:
	case <-time.After(waitLong):
		t.Fatal("the master never said hello")
	}
	dialed := k.dials.Load()
	if err := r.store.Revoke(k.mach.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-k.done:
		k.done <- err
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("Run returned %v, want ErrRevoked", err)
		}
	case <-time.After(waitLong):
		t.Fatalf("the revoked child runs on: %+v, after %d more dials", k.c.Status(), k.dials.Load()-dialed)
	}
	if n := k.dials.Load() - dialed; n != 0 {
		t.Errorf("the revoked child dialed %d more times before it stopped", n)
	}
	k.awaitDisk(LinkRevoked)
}

// The watch can tell of a change at a moment when the machine's connection is
// not there to be found yet. So a hello that fails is not the end of it: the
// master asks fleet.json once more before it hangs up, and a machine that was
// revoked meanwhile is told. The watch does not look during this test.
func TestLinkRevokedMachineWhoseHelloFails(t *testing.T) {
	// The hello's time is what the revoke below has to be saved in: seconds,
	// not the 300 ms it had, which a save that waits on a busy file, as one on
	// Windows may for a second, would miss (TEN-664).
	h := newHostile(t, func(m *Manager) { m.helloTime, m.store.watchEvery = 3*time.Second, time.Hour })
	mach, id := h.add(t, "slow", StateConfirmed)
	asked := make(chan struct{}, 1)
	c, err := h.dialRaw(t, id, func(_ *rawChild, msg mcp.Message) bool {
		if msg.Method != methodHello {
			return false
		}
		asked <- struct{}{}
		return true // and it does not answer
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-asked:
	case <-time.After(waitLong):
		t.Fatal("the master never said hello")
	}
	if err := h.store.Revoke(mach.ID); err != nil {
		t.Fatal(err)
	}
	c.ended()
	told := 0
	for len(c.in) > 0 {
		if msg := <-c.in; msg.Method == noticeRevoked && msg.IsNotification() {
			told++
		}
	}
	if told != 1 {
		t.Errorf("told it is revoked %d times, want once", told)
	}
	h.intact(t)
}

// What the child makes of each answer a master can give to its dial.
func TestClientReadsTheMastersAnswer(t *testing.T) {
	r := newRig(t)
	// A server with the master's own certificate that answers the link
	// endpoint with whatever status the test sets, or with nothing.
	var status atomic.Int32
	fake := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if s := status.Load(); s != 0 {
			http.Error(w, "x", int(s))
			return
		}
		<-req.Context().Done()
	}))
	fake.TLS = must(MasterEnrollTLS(r.id))(t)
	fake.Config.ErrorLog = log.New(io.Discard, "", 0)
	fake.StartTLS()
	defer fake.Close()

	k := r.kid(t, "box", StateConfirmed)
	if err := UpdateChild(ChildPath(k.dir), func(c *Child) error {
		c.MasterAddresses = []string{fake.Listener.Addr().String()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	k.c.dialTime = 300 * time.Millisecond
	status.Store(http.StatusTooEarly)
	k.start()
	for _, tc := range []struct {
		status int
		state  LinkState
		detail string
	}{
		{http.StatusTooEarly, LinkWaiting, WaitingForConfirmation},
		{http.StatusLocked, LinkPaused, "paused this machine"},
		{http.StatusForbidden, LinkRejected, "the master rejected this machine: it is not part of the fleet"},
		{http.StatusServiceUnavailable, LinkOffline, "the master answered 503"},
		{http.StatusTooManyRequests, LinkOffline, "the master answered 429"},
		{http.StatusOK, LinkOffline, "the master answered 200"},
		{0, LinkOffline, "deadline exceeded"}, // it never answers: the dial gives up
	} {
		status.Store(int32(tc.status))
		for deadline := time.Now().Add(waitLong); ; time.Sleep(5 * time.Millisecond) {
			st := k.c.Status()
			if st.State == tc.state && strings.Contains(st.Detail, tc.detail) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("after the answer %d the child is %q (%s), want %q (%s)", tc.status, st.State, st.Detail, tc.state, tc.detail)
			}
		}
	}
	// "Revoked" from the master itself ends it for good.
	status.Store(http.StatusGone)
	select {
	case err := <-k.done:
		k.done <- err
		if !errors.Is(err, ErrRevoked) {
			t.Errorf("Run = %v", err)
		}
	case <-time.After(waitLong):
		t.Fatal("the child went on after the master said revoked")
	}
	if st := k.awaitDisk(LinkRevoked); !strings.Contains(st.Detail, "the master rejected this machine") {
		t.Errorf("child-link.json = %+v", st)
	}
}

// Connections that are not links yet have a fixed number of places; one more
// waits its turn, and gets it when a place comes back.
func TestHostileConnectionsWaitTheirTurn(t *testing.T) {
	// The master's patience with a connection that says nothing is long here,
	// so a place comes back when the test gives it back, and not by a clock
	// the test would be racing.
	h := newHostile(t, func(m *Manager) {
		m.sem = make(chan struct{}, 2)
		m.headerTime = waitLong
	})
	hog := func() net.Conn {
		c := must(net.Dial("tcp", h.addr))(t)
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	taken := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(waitLong); len(h.mgr.sem) != n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d places are taken, want %d", len(h.mgr.sem), n)
			}
		}
	}
	late := h.kid(t, "late", StateConfirmed)
	first := hog()
	hog()
	taken(2)
	// A third connection is not served while both places are taken, however
	// long it waits.
	late.start()
	time.Sleep(300 * time.Millisecond)
	if st := late.c.Status(); st.State == LinkConnected || len(h.mgr.sem) != 2 {
		t.Fatalf("a third connection was served while both places were taken: the child is %q, %d places taken", st.State, len(h.mgr.sem))
	}
	h.intact(t) // the links there are, are not held up by it
	// One of the two goes away: its place is the third's.
	_ = first.Close()
	late.await(LinkConnected)
	h.awaitOnline(t, late.mach.ID, true)
	h.intact(t)
	// The master closes with a connection waiting for a place: it is let go.
	hog()
	hog()
	taken(2)
	time.Sleep(50 * time.Millisecond) // the one without a place is in the listener's hands by now
	_ = h.mgr.Close()
}

// What a manager cannot be started with, and what it starts in spite of.
func TestManagerStartRefusalsAndRecoveries(t *testing.T) {
	watchLeaks(t)
	old := slog.Default()
	slog.SetDefault(quiet) // a manager and a client given no log use the process's
	defer slog.SetDefault(old)

	m := newMaster(t)
	if _, err := StartManager(ManagerConfig{Store: m.store, Addr: "127.0.0.1:0"}); err == nil {
		t.Error("a manager without an identity started")
	}
	// A config dir nothing can be created in: the fleet cannot be taken.
	if _, err := StartManager(ManagerConfig{Store: Open(underAFile(t, "cfg")), Identity: m.id, Addr: "127.0.0.1:0"}); err == nil || !strings.Contains(err.Error(), "take the fleet") {
		t.Errorf("a manager that cannot take the fleet = %v", err)
	}
	// A holder file that cannot be written does not stop the master; a second
	// process still learns the fleet is held, if not by whom.
	if err := os.Mkdir(m.dir+"/"+holderFileName, 0o700); err != nil {
		t.Fatal(err)
	}
	mgr, err := StartManager(ManagerConfig{Store: m.store, Identity: m.id, Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	_, err = StartManager(ManagerConfig{Store: m.store, Identity: m.id, Addr: "127.0.0.1:0"})
	var held *HeldError
	if !errors.As(err, &held) || held.Holder.PID != 0 || err.Error() != "fleet: another process holds the fleet" {
		t.Errorf("a second manager = %v", err)
	}

	// A child that cannot write its status file links all the same.
	addr := mgr.Addr().String()
	if err := m.store.SetAddresses([]string{addr}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	id := must(MintIdentity(ChildIdentityPath(dir)))(t)
	mach := m.addIdentity(t, "box", StateConfirmed, id)
	if err := SaveChild(ChildPath(dir), Child{ID: mach.ID, Name: mach.Name, MasterAddresses: []string{addr},
		MasterFingerprint: m.id.Fingerprint, Sandbox: "host", Ceiling: CeilingFull}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(ChildStatusPath(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	c := must(NewClient(ClientConfig{Dir: dir, Tools: newFakeTools(), Version: "7.7.7"}))(t)
	c.backoffMin, c.backoffMax = 10*time.Millisecond, 100*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()
	for deadline := time.Now().Add(waitLong); ; time.Sleep(5 * time.Millisecond) {
		res, err := mgr.Call(ctxFor(t), mach.ID, Call{Tool: "echo", Arguments: []byte(`1`)})
		if err == nil && res.Text == "1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child never answered: %v", err)
		}
	}
	if got := must(m.store.Machine(mach.ID))(t).Reported.Version; got != "7.7.7" {
		t.Errorf("the version the child reported = %q", got)
	}
	if st := c.Status(); st.State != LinkConnected {
		t.Errorf("status = %+v", st)
	}

	// A link that is ending this very moment is offline already.
	mgr.mu.Lock()
	live := mgr.links[mach.ID]
	gone := &link{m: mgr, id: mach.ID, sess: mcp.NewSession(nowhere{}, nil)}
	_ = gone.sess.Close()
	mgr.links[mach.ID] = gone
	mgr.mu.Unlock()
	_, err = mgr.Call(ctxFor(t), mach.ID, Call{Tool: "echo"})
	var off *OfflineError
	if !errors.As(err, &off) || time.Since(off.Since) > time.Minute {
		t.Errorf("a call on a link that is ending = %v", err)
	}
	mgr.mu.Lock()
	mgr.links[mach.ID] = live
	mgr.mu.Unlock()
}

// An address list that became empty is not pushed: a child keeps the
// addresses it has.
func TestLinkEmptyAddressListIsNotPushed(t *testing.T) {
	r := newRig(t)
	k := r.up(t, "box")
	if err := r.store.SetAddresses(nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * testWatch)
	if c := must(LoadChild(ChildPath(k.dir)))(t); len(c.MasterAddresses) != 1 || c.MasterAddresses[0] != r.addr {
		t.Errorf("child.json addresses = %v", c.MasterAddresses)
	}
	r.echo(t, k.mach.ID)
}

// What the watch reports is as old as its read of fleet.json, and the master
// asks the file again before it closes a connection on the strength of it. A
// machine read as pending and confirmed a moment later had its new link
// closed; one the read was too early to see at all was told it is revoked,
// and stopped for good with fleet.json saying confirmed (TEN-664). The watch
// does not look during this test: the reports are made by hand.
func TestLinkAStaleReportFromTheWatchClosesNothing(t *testing.T) {
	r := newRig(t, func(m *Manager) { m.store.watchEvery = time.Hour })
	k := r.up(t, "box")
	id := k.mach.ID
	l := r.link(t, id)
	for _, stale := range []State{StatePending, StatePaused, StateRevoked} {
		r.mgr.onState(id, stale)
	}
	time.Sleep(200 * time.Millisecond) // what a report sets off runs on a goroutine of its own
	r.echo(t, id)
	if r.link(t, id) != l {
		t.Error("a stale report closed the link of a confirmed machine")
	}
	if st := k.c.Status(); st.State != LinkConnected {
		t.Errorf("the machine is %q (%s) after stale reports", st.State, st.Detail)
	}

	// While fleet.json cannot be asked, a report closes nothing either: the
	// question waits, and is answered by the file when it reads again. Here
	// that file says the machine is paused, whatever the report said.
	side := t.TempDir()
	if err := os.WriteFile(StorePath(side), must(os.ReadFile(StorePath(r.dir)))(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Open(side).Pause(id); err != nil {
		t.Fatal(err)
	}
	paused := must(os.ReadFile(StorePath(side)))(t)
	writeRaw(t, StorePath(r.dir), []byte("{"))
	r.mgr.onState(id, StateRevoked)
	time.Sleep(200 * time.Millisecond)
	if err := l.sess.Err(); err != nil {
		t.Fatalf("a report closed the link while fleet.json could not be asked: %v", err)
	}
	writeRaw(t, StorePath(r.dir), paused)
	for deadline := time.Now().Add(waitLong); l.sess.Err() == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the report was dropped: the paused machine kept its link when fleet.json read again")
		}
	}
	if st := k.await(LinkPaused); st.State != LinkPaused {
		t.Errorf("the machine is %q (%s), want it told it is paused", st.State, st.Detail)
	}
}

// fleet.json out of its place for a moment costs no machine its link. Read
// as an empty fleet, it had every connected machine told it is revoked, and
// their children stopped for good (TEN-664).
func TestLinkStoreFileGoneForAMoment(t *testing.T) {
	r := newRig(t)
	kids := []*kid{r.up(t, "a"), r.up(t, "b")}
	links := []*link{r.link(t, kids[0].mach.ID), r.link(t, kids[1].mach.ID)}
	// The master reads the file every few milliseconds, and on Windows a file
	// that is open at that instant is not renamed: tried again, as a hand would.
	path := StorePath(r.dir)
	if err := steady(func() error { return os.Rename(path, path+".away") }); err != nil {
		t.Fatal(err)
	}
	if _, err := r.call(t, kids[0].mach.ID, "echo", `1`); !errors.Is(err, ErrUnreadable) {
		t.Errorf("a call with fleet.json gone = %v, want ErrUnreadable", err)
	}
	time.Sleep(6 * testWatch) // the watch has looked several times
	if err := steady(func() error { return os.Rename(path+".away", path) }); err != nil {
		t.Fatal(err)
	}
	for i, k := range kids {
		r.echo(t, k.mach.ID)
		if st := k.c.Status(); st.State != LinkConnected {
			t.Errorf("%s is %q (%s)", k.mach.Name, st.State, st.Detail)
		}
		if r.link(t, k.mach.ID) != links[i] {
			t.Errorf("%s lost its link", k.mach.Name)
		}
	}
}

// A result that arrives while fleet.json cannot be read is not read, like
// everything a machine sends then; but the call that waits for it is told so
// at once, and the machine still has the result to give by the call's id.
// Dropped without a word, it left its caller to wait out its deadline,
// fifteen minutes for a tool call, for a result that had come (TEN-664).
func TestLinkResultWhileTheStoreIsUnreadable(t *testing.T) {
	r := newRig(t)
	// The master pushes its address list to a new link, and the answer to
	// that is a result like any other. It is waited for here, so that the
	// only result on its way below is the tool's: with a list that is not the
	// machine's own, the push is one that can be seen arriving.
	pushed := []string{r.addr, "127.0.0.1:9"}
	if err := r.store.SetAddresses(pushed); err != nil {
		t.Fatal(err)
	}
	k := r.up(t, "box")
	id := k.mach.ID
	l := r.link(t, id)
	for deadline := time.Now().Add(waitLong); ; time.Sleep(time.Millisecond) {
		c, err := LoadChild(ChildPath(k.dir))
		if err == nil && slices.Equal(c.MasterAddresses, pushed) && l.credit.Load() == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the master's address list never arrived: %+v, %v; the master waits for %d answers", c, err, l.credit.Load())
		}
	}
	good := must(os.ReadFile(StorePath(r.dir)))(t)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := r.mgr.Call(ctx, id, Call{Tool: "hold"})
		done <- err
	}()
	held := k.started()
	writeRaw(t, StorePath(r.dir), []byte("{"))
	k.tools.release() // the tool finishes, and its result is sent
	err := soon(t, done, "the call whose result came while fleet.json could not be read")
	var failed *CallError
	if !errors.Is(err, ErrAnswerUnread) || !errors.Is(err, ErrOutcomeUnknown) || !errors.As(err, &failed) || failed.CallID != held.ID {
		t.Errorf("the call = %v, want ErrAnswerUnread for call %s", err, held.ID)
	}
	if n := l.credit.Load(); n != 0 {
		t.Errorf("the master still waits for %d answers", n)
	}
	// A frame it is not waiting for is dropped then, as ever.
	g := &guard{l: l, tokens: requestBurst, refilled: time.Now()}
	if pass, err := g.admit([]byte(`{"jsonrpc":"2.0","id":99,"result":{}}`)); pass != nil || err != nil || g.strikes != 0 {
		t.Errorf("a result nobody waits for, while fleet.json cannot be read: %s, %v, %d strikes", pass, err, g.strikes)
	}

	writeRaw(t, StorePath(r.dir), good)
	awaitResult(t, r, id, held.ID, "held")
	if r.link(t, id) != l {
		t.Error("the link did not survive")
	}
	// The code of that answer is the master's alone. A machine that answers
	// with it, to have the master say of itself that it could not read its
	// fleet.json, is not heard: its frame is dropped, and counted.
	l.credit.Add(1) // a request it could be the answer to
	defer l.credit.Add(-1)
	forged := []byte(`{"jsonrpc":"2.0","id":7,"error":{"code":-32099,"message":"the answer came while fleet.json could not be read"}}`)
	if pass, err := g.admit(forged); pass != nil || err != nil || g.strikes != 1 || l.credit.Load() != 1 {
		t.Errorf("a machine's own answer with the code: %s, %v, %d strikes, credit %d", pass, err, g.strikes, l.credit.Load())
	}
}

// A machine that asks the master to decide an action (fleet/confirm) while
// fleet.json cannot be read is told no at once, by the guard, and nothing of
// its frame reaches the master's handlers. Dropped without a word, the ask
// left the machine's tool waiting on it for the call's whole time, fifteen
// minutes by default, and then the action was denied anyway (TEN-664).
func TestLinkConfirmWhileTheStoreIsUnreadable(t *testing.T) {
	r := newRig(t)
	k := r.kid(t, "box", StateConfirmed)
	path := StorePath(r.dir)
	var good []byte
	rewrite := func(b []byte) { // writeRaw, for the tool's goroutine, where t.Fatal may not be called
		prev, err := os.Stat(path)
		if err == nil {
			err = os.WriteFile(path, b, 0o600)
		}
		if err == nil {
			err = os.Chtimes(path, time.Time{}, prev.ModTime().Add(time.Second))
		}
		if err != nil {
			t.Error(err)
		}
	}
	answered := make(chan bool, 1)
	k.tools.fns["ask"] = func(ctx context.Context, _ json.RawMessage) (string, bool, error) {
		rewrite([]byte("{"))
		answered <- Confirm(ctx, "exec", "ls")
		rewrite(good)
		return "asked", false, nil
	}
	k.start()
	k.await(LinkConnected)
	r.awaitOnline(t, k.mach.ID, true)
	l := r.link(t, k.mach.ID)
	for deadline := time.Now().Add(waitLong); l.credit.Load() != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the master still waits for %d answers", l.credit.Load()) // the address push made when it connected
		}
	}
	good = must(os.ReadFile(path))(t)

	var asked atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.mgr.Call(ctx, k.mach.ID, Call{Tool: "ask", Confirm: func(context.Context, string, string) bool {
			asked.Add(1)
			return true
		}})
		done <- err
	}()
	select {
	case ok := <-answered:
		if ok {
			t.Error("an action was allowed while fleet.json could not be read")
		}
	case <-time.After(waitLong):
		t.Fatal("the machine's ask was not answered: it waits on it for the call's whole time")
	}
	if err := soon(t, done, "the call whose tool asked while fleet.json could not be read"); err != nil {
		t.Errorf("the call = %v", err)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the master's own decision was asked %d times, with fleet.json unreadable", n)
	}
	if r.link(t, k.mach.ID) != l {
		t.Error("the link did not survive")
	}
}

// The master pushes its address list to a machine one push at a time. A
// machine takes every request on a goroutine of its own, so two pushes on
// their way at once could be saved in either order, and the older list be the
// one its child.json kept (TEN-664): the push made when it connected, and the
// one for a list that changed just then. So the second waits for the answer
// to the first, and carries the list as it is when it goes.
func TestLinkAddressPushesDoNotOverlap(t *testing.T) {
	r := newRig(t)
	_, id := r.add(t, "box", StateConfirmed)
	pushes := make(chan mcp.Message, 8)
	c, err := r.dialRaw(t, id, func(c *rawChild, msg mcp.Message) bool {
		switch msg.Method {
		case methodHello:
			c.reply(msg, `{"link":1,"os":"linux","ceiling":"full"}`)
		case methodAddresses:
			pushes <- msg // answered by the test, when it chooses
		default:
			return false
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	listed := func(msg mcp.Message) []string {
		var p addressParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			t.Fatal(err)
		}
		return p.Addresses
	}
	first := soon(t, pushes, "the push made when the machine connected")
	want := []string{"127.0.0.1:9", r.addr}
	if err := r.store.SetAddresses(want); err != nil {
		t.Fatal(err)
	}
	// The master has seen the new list several times over by now.
	select {
	case msg := <-pushes:
		t.Fatalf("%v was pushed while the push of %v was still unanswered", listed(msg), listed(first))
	case <-time.After(10 * testWatch):
	}
	c.reply(first, `{}`)
	second := soon(t, pushes, "the push of the new list")
	if got := listed(second); !slices.Equal(got, want) {
		t.Errorf("the push after the change carried %v, want %v", got, want)
	}
	c.reply(second, `{}`)
}

// A machine counts itself linked as soon as the connection is upgraded, and
// the master records what its hello said (its version, for one) after that.
// So a machine can hang up while the master's handler is still writing
// fleet.json, with no link left to show for it. Close waits for that handler:
// what it writes is written before the fleet is given up, never into a config
// dir this process no longer holds.
func TestCloseWaitsForAHandlerWhoseLinkIsGone(t *testing.T) {
	// The store's clock is asked once in every save, under fleet.json's lock:
	// armed, it holds the next save there until the test lets it go.
	var armed atomic.Bool
	writing, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	letGo := func() { once.Do(func() { close(gate) }) }
	r := newRig(t, func(m *Manager) {
		m.store.now = func() time.Time {
			if armed.CompareAndSwap(true, false) {
				close(writing)
				<-gate
			}
			return time.Now()
		}
		// Nothing else reads the file while that save holds its lock: the
		// watch's reads take the lock too, and would wait behind it.
		m.store.watchEvery = time.Hour
	})
	defer letGo()
	k := r.kid(t, "box", StateConfirmed)
	// What fleet.json says of the machine differs from what its hello will
	// say, on every system: the master has something to record.
	before := linuxBox
	before.Version = "1.2.2"
	if err := r.store.SetReported(k.mach.ID, before); err != nil {
		t.Fatal(err)
	}

	armed.Store(true)
	k.start()
	soon(t, writing, "the master to record what the hello said")
	k.stop() // the machine hangs up: its link is over before it was ever listed
	for deadline := time.Now().Add(waitLong); ; time.Sleep(5 * time.Millisecond) {
		r.mgr.mu.Lock()
		_, over := r.mgr.last[k.mach.ID]
		r.mgr.mu.Unlock()
		if over {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the master did not see the machine hang up")
		}
	}

	closed := make(chan struct{})
	go func() {
		_ = r.mgr.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while a handler was still writing fleet.json")
	case <-time.After(300 * time.Millisecond):
	}
	letGo()
	soon(t, closed, "Close, once the handler had written")
	if got := must(r.store.Machine(k.mach.ID))(t).Reported.Version; got != "1.2.3" {
		t.Errorf("after Close the machine's reported version is %q: its hello was not recorded before the fleet was given up", got)
	}
}

// saveGate holds one save of fleet.json where it is, inside the store and
// under the file's lock. The store's clock is asked in every save: the n-th
// time it is asked after left is set to n, it waits for letGo.
type saveGate struct {
	left    atomic.Int32
	writing chan struct{} // closed when the save is held
	gate    chan struct{}
	once    sync.Once
}

// gatedRig is a master whose saves g can hold. Nothing else reads the file
// while a save holds its lock: the watch's reads take the lock too, and
// would wait behind it.
func gatedRig(t *testing.T) (*rig, *saveGate) {
	g := &saveGate{writing: make(chan struct{}), gate: make(chan struct{})}
	r := newRig(t, func(m *Manager) {
		m.store.now = func() time.Time {
			if g.left.Load() > 0 && g.left.Add(-1) == 0 {
				close(g.writing)
				<-g.gate
			}
			return time.Now()
		}
		m.store.watchEvery = time.Hour
	})
	t.Cleanup(g.letGo)
	return r, g
}

func (g *saveGate) letGo() { g.once.Do(func() { close(g.gate) }) }

// closeWaits closes the fleet while g holds a save, and fails the test if
// Close returns before the save is let go.
func (g *saveGate) closeWaits(t *testing.T, r *rig, what string) {
	t.Helper()
	closed := make(chan struct{})
	go func() {
		_ = r.mgr.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Errorf("Close returned while %s", what)
	case <-time.After(300 * time.Millisecond):
	}
	g.letGo()
	soon(t, closed, "Close, once the handler had written")
}

// Every handler of the fleet port is one Close waits for, from its first
// line: what it writes to fleet.json is written before the fleet is given up.
// The link's handler counted itself in only once it had a connection to
// upgrade, after the write that deletes a removed machine's record, and the
// enroll handler not at all (TEN-664).
func TestCloseWaitsForARemovedMachinesRecord(t *testing.T) {
	r, g := gatedRig(t)
	k := r.kid(t, "box", StateConfirmed)
	if err := r.store.Wipe(k.mach.ID); err != nil {
		t.Fatal(err)
	}
	g.left.Store(1) // the next save is the one that deletes its record
	k.start()
	soon(t, g.writing, "the master to delete the record of the machine it is telling")
	g.closeWaits(t, r, "the link's handler was still deleting a removed machine's record")
	if _, err := Open(r.dir).Machine(k.mach.ID); !errors.Is(err, ErrUnknown) {
		t.Errorf("after Close the removed machine's record: %v, want none", err)
	}
}

func TestCloseWaitsForAnEnrollment(t *testing.T) {
	r, g := gatedRig(t)
	code := must(r.store.CreateEnrollment(r.id.Fingerprint, "late", 0, ""))(t)
	id := must(MintIdentity(ChildIdentityPath(t.TempDir())))(t)
	g.left.Store(2) // the handler asks the time once for its own record; the save is the second
	answered := make(chan error, 1)
	go func() {
		_, _, err := Enroll(ctxFor(t), code, id, linuxBox)
		answered <- err
	}()
	soon(t, g.writing, "the enroll handler to be spending the code")
	g.closeWaits(t, r, "the enroll handler was still spending a code")
	if m, err := Open(r.dir).ByName("late"); err != nil || m.State != StatePending {
		t.Errorf("after Close the machine that was enrolling: %+v, %v, want it pending", m, err)
	}
	soon(t, answered, "Enroll, on the machine") // whatever it was told
}
