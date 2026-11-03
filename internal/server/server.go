package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"nz/internal/config"
	"nz/internal/identity"
	"nz/internal/logx"
	"nz/internal/protocol"
	"nz/internal/state"
	"nz/internal/tun"
)

type Server struct {
	cfg  *config.Config
	st   *state.State
	id   *identity.Identity
	tun  tun.Device
	conn *net.UDPConn

	mu          sync.Mutex
	nonces      map[string][]byte
	endpoints   map[string]netip.AddrPort
	ipEndpoints map[netip.Addr]netip.AddrPort
	flows       map[string]time.Time
}

// New creates a server for the given config, state and identity.
func New(cfg *config.Config, st *state.State, id *identity.Identity) *Server {
	return &Server{
		cfg:         cfg,
		st:          st,
		id:          id,
		nonces:      make(map[string][]byte),
		endpoints:   make(map[string]netip.AddrPort),
		ipEndpoints: make(map[netip.Addr]netip.AddrPort),
		flows:       make(map[string]time.Time),
	}
}

// SetTUN attaches the local TUN device for traffic to the server itself.
func (s *Server) SetTUN(dev tun.Device) {
	s.tun = dev
	go s.readFromTUN()
}

// SetConfig swaps in a reloaded config.
func (s *Server) SetConfig(cfg *config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// Run serves the UDP protocol until the socket fails.
func (s *Server) Run() error {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: s.cfg.Port})
	if err != nil {
		return fmt.Errorf("failed to listen on udp %d: %w", s.cfg.Port, err)
	}
	return s.ServeConn(conn)
}

// ServeConn runs the protocol loop on an existing UDP socket.
func (s *Server) ServeConn(conn *net.UDPConn) error {
	s.conn = conn
	logx.Success("server listening on udp %d", conn.LocalAddr().(*net.UDPAddr).Port)
	buf := make([]byte, 65536)
	for {
		n, remote, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		env, err := protocol.Unmarshal(buf[:n])
		if err != nil {
			continue
		}
		s.handle(env, remote)
	}
}

func (s *Server) handle(env protocol.Envelope, remote netip.AddrPort) {
	switch env.Type {
	case protocol.TypeJoinRequest:
		s.handleJoinRequest(env.Body, remote)
	case protocol.TypeJoinProof:
		s.handleJoinProof(env.Body, remote)
	case protocol.TypeData, protocol.TypeRelayData, protocol.TypePeerQuery,
		protocol.TypeMachineList, protocol.TypeKeepAlive, protocol.TypeAdminRequest:
		s.handleSigned(env, remote)
	}
}

func (s *Server) handleJoinRequest(body []byte, remote netip.AddrPort) {
	var req protocol.JoinRequest
	if err := protocol.DecodeJSON(body, &req); err != nil {
		return
	}
	if req.User == "" || req.Machine == "" || len(req.Public) == 0 {
		s.sendJoinReply(remote, protocol.JoinReply{
			Result: protocol.ResultRejected,
			Error:  "user, machine and public key are required",
		})
		return
	}
	s.rememberEndpoint(req.User, req.Machine, remote)

	if _, found := s.st.GetUser(req.User); !found {
		if err := s.st.Register(req.User, req.Machine,
			keyString(req.Public), identity.Fingerprint(req.Public), req.Salt, req.Verifier, req.DesiredIP); err != nil {
			s.sendJoinReply(remote, protocol.JoinReply{
				Result: protocol.ResultRejected, Error: err.Error(),
			})
			return
		}
		s.finishJoin(req.User, req.Machine, remote)
		return
	}

	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	s.mu.Lock()
	s.nonces[joinKey(req.User, req.Machine)] = nonce
	s.mu.Unlock()
	s.sendEnvelope(remote, protocol.TypeJoinChallenge,
		protocol.EncodeJSON(protocol.JoinChallenge{Nonce: nonce}))
}

func (s *Server) handleJoinProof(body []byte, remote netip.AddrPort) {
	var msg protocol.JoinProof
	if err := protocol.DecodeJSON(body, &msg); err != nil {
		return
	}
	user, found := s.st.GetUser(msg.User)
	if !found {
		s.sendJoinReply(remote, protocol.JoinReply{
			Result: protocol.ResultRejected, Error: "unknown user",
		})
		return
	}
	s.mu.Lock()
	nonce := s.nonces[joinKey(msg.User, msg.Machine)]
	delete(s.nonces, joinKey(msg.User, msg.Machine))
	s.mu.Unlock()
	if nonce == nil {
		s.sendJoinReply(remote, protocol.JoinReply{
			Result: protocol.ResultRejected, Error: "no challenge to answer",
		})
		return
	}
	verifier := decodeVerifier(user)
	if !protocol.VerifyProof(verifier, msg.Proof, nonce, msg.User, msg.Machine, msg.Public) {
		logx.Warn("join proof rejected for %s/%s", msg.User, msg.Machine)
		s.sendJoinReply(remote, protocol.JoinReply{
			Result: protocol.ResultRejected, Error: "proof verification failed",
		})
		return
	}
	s.rememberEndpoint(msg.User, msg.Machine, remote)
	if err := s.st.Register(msg.User, msg.Machine,
		keyString(msg.Public), identity.Fingerprint(msg.Public), nil, nil, msg.DesiredIP); err != nil {
		s.sendJoinReply(remote, protocol.JoinReply{
			Result: protocol.ResultRejected, Error: err.Error(),
		})
		return
	}
	s.finishJoin(msg.User, msg.Machine, remote)
}

// finishJoin binds the machine address when missing and answers the
// join with the address the node needs to bring the tunnel up.
func (s *Server) finishJoin(user, machine string, remote netip.AddrPort) {
	m, ok := s.st.GetMachine(user, machine)
	if !ok {
		return
	}
	if m.VPNIP == "" {
		ip, err := s.st.AllocateIP(s.cfg.Subnet, m.DesiredIP)
		if err != nil {
			logx.Warn("ip allocation for %s/%s failed: %v", user, machine, err)
		} else if err := s.st.SetMachineIP(user, machine, ip); err == nil {
			logx.Info("allocated %s for %s/%s", ip, user, machine)
		}
	}
	s.ensureInSubnet(user, machine)
	s.rebindDesired(user, machine, m.DesiredIP)
	reply := protocol.JoinReply{Result: protocol.ResultOK}
	if m, ok := s.st.GetMachine(user, machine); ok && m.VPNIP != "" {
		reply.VPNIP = m.VPNIP
	}
	logx.Success("%s/%s joined as %s", user, machine, reply.VPNIP)
	s.sendJoinReply(remote, reply)
}

// AdminCommand executes a management operation for the calling user.
// An empty to means a machine permission, a non empty to means a
// relation between the subject and to.
func (s *Server) AdminCommand(command, subject, to, selfUser string, byAdmin bool) error {
	user, machine, err := state.ParseTarget(subject)
	if err != nil {
		return err
	}
	if to == "" {
		err = s.machineCommand(command, user, machine, selfUser, byAdmin)
	} else {
		err = s.relationCommand(command, user, machine, to, selfUser, byAdmin)
	}
	if err == nil {
		s.broadcastPolicyChanged()
	}
	return err
}

// machineCommand flips the machine permission. A user may deny its own
// machines and lift its own deny, the admin manages every machine.
func (s *Server) machineCommand(command, user, machine, selfUser string, byAdmin bool) error {
	if !byAdmin && user != selfUser {
		return fmt.Errorf("only the admin manages machines of %s", user)
	}
	switch command {
	case "allow":
		return s.st.ClearDenied(user, machine, byAdmin)
	case "deny":
		who := state.DenyByUser
		if byAdmin {
			who = state.DenyByAdmin
		}
		return s.st.SetDenied(user, machine, who)
	}
	return fmt.Errorf("unknown command %s", command)
}

// relationCommand flips a relation. Opening a cross user relation needs
// the admin, blacklisting needs the admin or one side of the pair, and
// relations inside one user belong to that user alone.
func (s *Server) relationCommand(command, user, machine, to, selfUser string, byAdmin bool) error {
	subject := user
	if machine != "" {
		subject = user + "/" + machine
	}
	toUser, _, err := state.ParseTarget(to)
	if err != nil {
		return err
	}
	sameUser := toUser == user
	if sameUser && user != selfUser {
		return fmt.Errorf("relations inside %s belong to that user", user)
	}
	switch command {
	case "allow":
		if sameUser {
			return s.st.LiftRelation(subject, to, byAdmin)
		}
		if byAdmin {
			return s.st.OpenRelation(subject, to)
		}
		if user != selfUser && toUser != selfUser {
			return fmt.Errorf("only the admin opens relations between other users")
		}
		return s.st.LiftRelation(subject, to, false)
	case "deny":
		if !sameUser && !byAdmin && user != selfUser && toUser != selfUser {
			return fmt.Errorf("only the admin or one side of the pair denies a relation")
		}
		return s.st.BlacklistRelation(subject, to, byAdmin)
	}
	return fmt.Errorf("unknown command %s", command)
}

// broadcastPolicyChanged tells every machine to refresh its cached
// policy and carries its own current status so a denied machine stops
// sending at once.
func (s *Server) broadcastPolicyChanged() {
	_, machines := s.st.Snapshot()
	for _, m := range machines {
		ip, err := netip.ParseAddr(m.VPNIP)
		if err != nil {
			continue
		}
		addr := s.ipEndpoint(ip)
		if !addr.IsValid() {
			continue
		}
		status := "allow"
		if m.Denied != "" {
			status = "deny"
		}
		payload := protocol.EncodeJSON(map[string]string{"status": status})
		msg := protocol.SignedMessage{
			Type:    protocol.TypePolicyChanged,
			SrcIP:   s.serverIP(),
			Payload: payload,
		}
		body := protocol.MarshalSigned(msg, s.id.Sign)
		s.sendRaw(protocol.Envelope{Type: protocol.TypePolicyChanged, Body: body}, addr)
	}
}

// UsersView returns the user table and the machine table with the row
// of the querying machine marked. A plain machine only sees its own
// user group.
func (s *Server) UsersView(selfUser, selfMachine string) ([]state.User, []state.MachineView) {
	users, _ := s.st.Snapshot()
	views := s.machineViewLocked(selfUser, selfMachine)
	if selfUser == s.adminName() {
		return users, views
	}
	filteredUsers := make([]state.User, 0, 1)
	for _, u := range users {
		if u.Name == selfUser {
			filteredUsers = append(filteredUsers, u)
		}
	}
	filteredViews := make([]state.MachineView, 0, len(views))
	for _, v := range views {
		if v.User == selfUser {
			filteredViews = append(filteredViews, v)
		}
	}
	return filteredUsers, filteredViews
}

func (s *Server) machineViewLocked(selfUser, selfMachine string) []state.MachineView {
	_, machines := s.st.Snapshot()
	views := make([]state.MachineView, 0, len(machines)+1)
	views = append(views, state.MachineView{
		Machine: state.Machine{
			User:  s.cfg.Admin.Name,
			Name:  "server",
			VPNIP: s.serverIP().String(),
		},
		Self:   selfMachine == "server" && selfUser == s.cfg.Admin.Name,
		Online: true,
	})
	for _, m := range machines {
		views = append(views, state.MachineView{
			Machine: m,
			Self:    m.User == selfUser && m.Name == selfMachine,
			Online:  !m.LastSeen.IsZero() && time.Since(m.LastSeen) < state.OnlineWindow,
		})
	}
	return views
}

// UsersData returns the full user and machine table as JSON, marking
// the row that belongs to the querying machine.
func (s *Server) UsersData(selfUser, selfMachine string) (string, error) {
	users, views := s.UsersView(selfUser, selfMachine)
	data, err := json.Marshal(struct {
		Users    []state.User        `json:"users"`
		Machines []state.MachineView `json:"machines"`
	}{users, views})
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ensureInSubnet reallocates the address when the machine address fell
// out of the configured subnet, for example after a subnet change.
func (s *Server) ensureInSubnet(user, machine string) {
	m, ok := s.st.GetMachine(user, machine)
	if !ok || m.VPNIP == "" {
		return
	}
	prefix, err := netip.ParsePrefix(s.cfg.Subnet)
	if err != nil {
		return
	}
	ip, err := netip.ParseAddr(m.VPNIP)
	if err == nil && prefix.Contains(ip) {
		return
	}
	newIP, err := s.st.AllocateIP(s.cfg.Subnet, m.DesiredIP)
	if err != nil {
		logx.Warn("subnet reallocation for %s/%s failed: %v", user, machine, err)
		return
	}
	if err := s.st.SetMachineIP(user, machine, newIP); err == nil {
		logx.Success("%s/%s moved to %s for the new subnet", user, machine, newIP)
	}
}

// rebindDesired moves a machine when its pinned ip changed.
func (s *Server) rebindDesired(user, machine string, desired int) {
	if desired == 0 {
		return
	}
	m, ok := s.st.GetMachine(user, machine)
	if !ok || m.VPNIP == "" {
		return
	}
	ip, err := netip.ParseAddr(m.VPNIP)
	if err != nil || int(ip.As4()[3]) == desired {
		return
	}
	newIP, err := s.st.AllocateIP(s.cfg.Subnet, desired)
	if err != nil {
		logx.Warn("pin change for %s/%s failed: %v", user, machine, err)
		return
	}
	if err := s.st.SetMachineIP(user, machine, newIP); err == nil {
		logx.Success("%s/%s moved to %s", user, machine, newIP)
	}
}

func (s *Server) rememberEndpoint(user, machine string, addr netip.AddrPort) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endpoints[joinKey(user, machine)] = addr
}

func (s *Server) sendJoinReply(addr netip.AddrPort, reply protocol.JoinReply) {
	reply.ServerPub = s.id.PublicBlob()
	if reply.VPNIP != "" {
		if ip, err := netip.ParseAddr(reply.VPNIP); err == nil {
			s.rememberIPEndpoint(ip, addr)
		}
	}
	s.sendEnvelope(addr, protocol.TypeJoinReply, protocol.EncodeJSON(reply))
}

func (s *Server) sendRaw(env protocol.Envelope, addr netip.AddrPort) {
	if s.conn == nil {
		return
	}
	s.conn.WriteToUDPAddrPort(protocol.Marshal(env), addr)
}

func (s *Server) sendEnvelope(addr netip.AddrPort, typ protocol.MsgType, body []byte) {
	if s.conn == nil {
		return
	}
	s.conn.WriteToUDPAddrPort(protocol.Marshal(protocol.Envelope{Type: typ, Body: body}), addr)
}

func joinKey(user, machine string) string {
	return user + "/" + machine
}

func keyString(pub []byte) string {
	return base64.StdEncoding.EncodeToString(pub)
}

func decodeVerifier(u state.User) []byte {
	verifier, err := decodeB64(u.Verifier)
	if err != nil {
		return nil
	}
	return verifier
}
