package server

import (
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"nz/internal/config"
	"nz/internal/identity"
	"nz/internal/protocol"
	"nz/internal/state"
)

type testEnv struct {
	srv    *Server
	st     *state.State
	conn   *net.UDPConn
	client *net.UDPConn
	addr   netip.AddrPort
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	statePath := filepath.Join(t.TempDir(), "n0-state.json")
	st, err := state.Load(statePath)
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	cfg := &config.Config{
		Mode:   "server",
		Port:   0,
		Subnet: "192.168.200.0/24",
		Admin:  config.Account{Name: "me", Password: "pw"},
	}
	id, err := identity.Generate()
	if err != nil {
		t.Fatalf("generate identity: %v", err)
	}
	srv := New(cfg, st, id)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go srv.ServeConn(conn)
	t.Cleanup(func() { conn.Close() })

	client, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("client listen: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return &testEnv{
		srv:    srv,
		st:     st,
		conn:   conn,
		client: client,
		addr: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"),
			uint16(conn.LocalAddr().(*net.UDPAddr).Port)),
	}
}

func (e *testEnv) send(t *testing.T, env protocol.Envelope) {
	t.Helper()
	e.client.WriteToUDPAddrPort(protocol.Marshal(env), e.addr)
}

func (e *testEnv) recv(t *testing.T) protocol.Envelope {
	t.Helper()
	buf := make([]byte, 65536)
	e.client.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := e.client.ReadFromUDPAddrPort(buf)
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	env, err := protocol.Unmarshal(buf[:n])
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return env
}

func (e *testEnv) join(t *testing.T, user, machine string, pub []byte) protocol.JoinReply {
	t.Helper()
	e.send(t, protocol.Envelope{
		Type: protocol.TypeJoinRequest,
		Body: protocol.EncodeJSON(protocol.JoinRequest{
			User: user, Machine: machine, Public: pub,
			Salt: []byte("salt"), Verifier: []byte("verifier"),
		}),
	})
	return e.recvJoinReply(t)
}

func (e *testEnv) joinExisting(t *testing.T, user, machine string, pub, verifier []byte) protocol.JoinReply {
	t.Helper()
	e.send(t, protocol.Envelope{
		Type: protocol.TypeJoinRequest,
		Body: protocol.EncodeJSON(protocol.JoinRequest{
			User: user, Machine: machine, Public: pub,
		}),
	})
	env := e.recv(t)
	if env.Type == protocol.TypeJoinChallenge {
		var challenge protocol.JoinChallenge
		protocol.DecodeJSON(env.Body, &challenge)
		proof := protocol.Proof(verifier, challenge.Nonce, user, machine, pub)
		e.send(t, protocol.Envelope{
			Type: protocol.TypeJoinProof,
			Body: protocol.EncodeJSON(protocol.JoinProof{
				User: user, Machine: machine, Public: pub, Proof: proof,
			}),
		})
		env = e.recv(t)
	}
	if env.Type != protocol.TypeJoinReply {
		t.Fatalf("reply type %02x, want join reply", env.Type)
	}
	var reply protocol.JoinReply
	protocol.DecodeJSON(env.Body, &reply)
	return reply
}

func (e *testEnv) recvJoinReply(t *testing.T) protocol.JoinReply {
	t.Helper()
	env := e.recv(t)
	if env.Type != protocol.TypeJoinReply {
		t.Fatalf("reply type %02x, want join reply", env.Type)
	}
	var reply protocol.JoinReply
	protocol.DecodeJSON(env.Body, &reply)
	return reply
}

func TestJoinNewUserRegistered(t *testing.T) {
	e := newTestEnv(t)
	pub := []byte("public-key-1")
	reply := e.join(t, "friend", "laptop", pub)
	if reply.Result != protocol.ResultOK {
		t.Fatalf("result %q, want ok", reply.Result)
	}
	if reply.VPNIP == "" {
		t.Fatalf("join reply carries no vpn ip")
	}
	if _, ok := e.st.GetUser("friend"); !ok {
		t.Errorf("user friend not registered")
	}
	m, ok := e.st.GetMachine("friend", "laptop")
	if !ok {
		t.Fatalf("machine not registered")
	}
	if !m.Allowed() {
		t.Errorf("fresh machine must start allowed: %+v", m)
	}
}

func TestJoinReplyCarriesIP(t *testing.T) {
	e := newTestEnv(t)
	pub := []byte("public-key-2")
	reply := e.join(t, "friend", "laptop", pub)
	m, ok := e.st.GetMachine("friend", "laptop")
	if !ok {
		t.Fatalf("machine not registered")
	}
	if reply.VPNIP != m.VPNIP {
		t.Errorf("reply ip %q, want %q", reply.VPNIP, m.VPNIP)
	}
}

func TestJoinExistingUserNeedsProof(t *testing.T) {
	e := newTestEnv(t)
	pub := []byte("public-key-3")
	e.join(t, "friend", "laptop", pub)

	salt, _ := identity.NewSalt()
	verifier := identity.Verifier("pw", salt)
	if err := e.st.SetVerifier("friend", salt, verifier); err != nil {
		t.Fatalf("set verifier: %v", err)
	}

	e.send(t, protocol.Envelope{
		Type: protocol.TypeJoinRequest,
		Body: protocol.EncodeJSON(protocol.JoinRequest{
			User: "friend", Machine: "desktop", Public: []byte("public-key-4"),
		}),
	})
	env := e.recv(t)
	if env.Type != protocol.TypeJoinChallenge {
		t.Fatalf("type %02x, want challenge", env.Type)
	}
	var challenge protocol.JoinChallenge
	protocol.DecodeJSON(env.Body, &challenge)

	proof := protocol.Proof(verifier, challenge.Nonce, "friend", "desktop", []byte("public-key-4"))
	e.send(t, protocol.Envelope{
		Type: protocol.TypeJoinProof,
		Body: protocol.EncodeJSON(protocol.JoinProof{
			User: "friend", Machine: "desktop", Public: []byte("public-key-4"), Proof: proof,
		}),
	})
	env = e.recv(t)
	var reply protocol.JoinReply
	protocol.DecodeJSON(env.Body, &reply)
	if reply.Result != protocol.ResultOK {
		t.Fatalf("result %q, want ok", reply.Result)
	}
	if _, ok := e.st.GetMachine("friend", "desktop"); !ok {
		t.Errorf("machine desktop not registered")
	}
}

func TestJoinRejectsBadProof(t *testing.T) {
	e := newTestEnv(t)
	e.join(t, "friend", "laptop", []byte("public-key-5"))
	salt, _ := identity.NewSalt()
	verifier := identity.Verifier("pw", salt)
	e.st.SetVerifier("friend", salt, verifier)

	e.send(t, protocol.Envelope{
		Type: protocol.TypeJoinRequest,
		Body: protocol.EncodeJSON(protocol.JoinRequest{
			User: "friend", Machine: "evil", Public: []byte("public-key-6"),
		}),
	})
	env := e.recv(t)
	var challenge protocol.JoinChallenge
	protocol.DecodeJSON(env.Body, &challenge)
	e.send(t, protocol.Envelope{
		Type: protocol.TypeJoinProof,
		Body: protocol.EncodeJSON(protocol.JoinProof{
			User: "friend", Machine: "evil", Public: []byte("public-key-6"),
			Proof: []byte("forged"),
		}),
	})
	env = e.recv(t)
	var reply protocol.JoinReply
	protocol.DecodeJSON(env.Body, &reply)
	if reply.Result != protocol.ResultRejected {
		t.Fatalf("result %q, want rejected", reply.Result)
	}
	if _, ok := e.st.GetMachine("friend", "evil"); ok {
		t.Errorf("forged machine got registered")
	}
}

func TestMachineNameConflict(t *testing.T) {
	e := newTestEnv(t)
	e.join(t, "friend", "laptop", []byte("key-a"))
	reply := e.joinExisting(t, "friend", "laptop", []byte("key-b"), []byte("verifier"))
	if reply.Result != protocol.ResultRejected {
		t.Fatalf("result %q, want rejected for duplicate name", reply.Result)
	}
}

func TestMachineViewOnlineFlag(t *testing.T) {
	e := newTestEnv(t)
	e.join(t, "friend", "laptop", []byte("k1"))
	online := func() bool {
		_, views := e.srv.UsersView("me", "server")
		for _, v := range views {
			if v.Name == "laptop" {
				return v.Online
			}
		}
		t.Fatal("laptop not in view")
		return false
	}
	if !online() {
		t.Error("fresh join must show online")
	}
	for i := range e.st.Machines {
		e.st.Machines[i].LastSeen = time.Now().Add(-time.Hour)
	}
	if online() {
		t.Error("stale last seen must show offline")
	}
}

func TestPolicyMatrix(t *testing.T) {
	e := newTestEnv(t)
	server := e.srv.ServerMachine()
	admin := state.Machine{User: "me", Name: "desktop"}
	mine := state.Machine{User: "friend", Name: "laptop"}
	friends := state.Machine{User: "friend", Name: "desktop"}
	other := state.Machine{User: "bob", Name: "pc"}
	trusted := state.Machine{User: "bob", Name: "trusted"}

	if !e.srv.AllowRelay(server, mine) {
		t.Error("the server machine must reach everyone as the gateway")
	}
	if !e.srv.AllowRelay(admin, server) {
		t.Error("admin machines must reach the server")
	}
	if e.srv.AllowRelay(mine, server) {
		t.Error("plain machines must reach the server only through a relation")
	}
	if err := e.st.OpenRelation("friend", "me/server"); err != nil {
		t.Fatal(err)
	}
	if !e.srv.AllowRelay(mine, server) {
		t.Error("a user level relation must open the server for the user")
	}
	if !e.srv.AllowRelay(mine, friends) {
		t.Error("same user machines must reach each other")
	}
	if !e.srv.AllowP2P(mine, friends) {
		t.Error("same user pair must allow p2p")
	}
	if e.srv.AllowRelay(mine, admin) {
		t.Error("cross user pairs must deny by default")
	}
	if e.srv.AllowRelay(trusted, admin) {
		t.Error("an unopened relation must deny")
	}
	if err := e.st.OpenRelation("bob/trusted", "me/desktop"); err != nil {
		t.Fatal(err)
	}
	if !e.srv.AllowRelay(trusted, admin) {
		t.Error("an open relation must allow the call")
	}
	if e.srv.AllowRelay(state.Machine{User: "bob", Name: "other"}, admin) {
		t.Error("a relation must not cover sibling machines")
	}
	if e.srv.AllowRelay(mine, other) {
		t.Error("different users must not reach each other")
	}
	if e.srv.AllowP2P(trusted, admin) {
		t.Error("one-way allowance must force relay")
	}
	if e.srv.AllowAddressExchange(trusted, admin) {
		t.Error("one-way pair must not exchange addresses")
	}
	if err := e.st.OpenRelation("me/desktop", "bob/trusted"); err != nil {
		t.Fatal(err)
	}
	if !e.srv.AllowP2P(trusted, admin) {
		t.Error("two way relations must allow p2p")
	}
	if err := e.st.BlacklistRelation("bob/trusted", "me/desktop", true); err != nil {
		t.Fatal(err)
	}
	if e.srv.AllowRelay(trusted, admin) || e.srv.AllowRelay(admin, trusted) {
		t.Error("a blacklist must close both directions")
	}
}

func TestJoinAllocatesSkipsUsed(t *testing.T) {
	e := newTestEnv(t)
	e.join(t, "friend", "laptop", []byte("k1"))
	first, _ := e.st.GetMachine("friend", "laptop")
	if first.VPNIP != "192.168.200.2" {
		t.Errorf("first ip %q, want 192.168.200.2", first.VPNIP)
	}
	e.joinExisting(t, "friend", "desktop", []byte("k2"), []byte("verifier"))
	second, _ := e.st.GetMachine("friend", "desktop")
	if second.VPNIP != "192.168.200.3" {
		t.Errorf("second ip %q, want 192.168.200.3", second.VPNIP)
	}
}
