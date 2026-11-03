package state

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// OnlineWindow is how long after the last keepalive a machine still
// counts as online.
const OnlineWindow = 10 * time.Second

// Deny sources recorded on a machine or a relation.
const (
	DenyByUser  = "user"
	DenyByAdmin = "admin"
)

// User is an account that owns machines. The user state shown in the
// list is derived from the machine denies.
type User struct {
	Name     string    `json:"name"`
	Salt     string    `json:"salt"`
	Verifier string    `json:"verifier"`
	JoinedAt time.Time `json:"joined_at"`
}

// Machine is a registered device. Denied is empty while the machine may
// use the network, DenyByUser when the owning user denied it and
// DenyByAdmin when the admin denied it.
type Machine struct {
	User        string    `json:"user"`
	Name        string    `json:"name"`
	DesiredIP   int       `json:"desired_ip,omitempty"`
	Public      string    `json:"public"`
	Fingerprint string    `json:"fingerprint"`
	VPNIP       string    `json:"vpn_ip"`
	Denied      string    `json:"denied,omitempty"`
	LastSeen    time.Time `json:"last_seen"`
	JoinedAt    time.Time `json:"joined_at"`
}

// Allowed reports whether the machine may use the network.
func (m Machine) Allowed() bool { return m.Denied == "" }

// Relation is a call permission between two users or machines. Allow
// opens Subject toward Target. Deny blacklists the pair in both
// directions. Pairs without a record default to allow inside one user
// and to deny across users.
type Relation struct {
	Subject string `json:"subject"`
	Target  string `json:"target"`
	Allow   bool   `json:"allow"`
	ByAdmin bool   `json:"by_admin,omitempty"`
}

// IdentityData holds the machine key material.
type IdentityData struct {
	SignPublic  string `json:"sign_public"`
	SignPrivate string `json:"sign_private"`
	ExchPublic  string `json:"exch_public"`
	ExchPrivate string `json:"exch_private"`
}

// ServerAuth holds the cached server public keys.
type ServerAuth struct {
	SignPub []byte `json:"sign_pub,omitempty"`
	ExchPub []byte `json:"exch_pub,omitempty"`
}

// MachineView is a machine marked for the querying machine itself. The
// online flag is derived on the server clock at query time.
type MachineView struct {
	Machine
	Self   bool `json:"self,omitempty"`
	Online bool `json:"online,omitempty"`
}

type State struct {
	mu        sync.Mutex
	path      string
	Identity  *IdentityData `json:"identity,omitempty"`
	ServerAuth *ServerAuth  `json:"server_auth,omitempty"`
	Users     []User        `json:"users"`
	Machines  []Machine     `json:"machines"`
	Relations []Relation    `json:"relations,omitempty"`
}

// legacyState holds approval era fields used for migration only.
type legacyState struct {
	Machines []struct {
		User   string `json:"user"`
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"machines"`
	Grants []struct {
		Subject string `json:"subject"`
		Target  string `json:"target"`
	} `json:"grants"`
}

func ParseTarget(target string) (string, string, error) {
	if target == "" {
		return "", "", fmt.Errorf("target is empty")
	}
	user, machine, _ := strings.Cut(target, "/")
	if user == "" {
		return "", "", fmt.Errorf("target %q has no user part", target)
	}
	return user, machine, nil
}

// Load reads the state file at path, returning an empty state if absent.
// Approval era fields are migrated: machines that were not active get an
// admin deny and grants become allow relations.
func Load(path string) (*State, error) {
	s := &State{path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("failed to read state file %s: %w", path, err)
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("failed to parse state file %s: %w", path, err)
	}
	var legacy legacyState
	if err := json.Unmarshal(data, &legacy); err == nil && s.migrate(legacy) {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// migrate folds legacy fields into the relation model. It reports
// whether anything changed.
func (s *State) migrate(legacy legacyState) bool {
	changed := false
	byName := make(map[string]string, len(legacy.Machines))
	for _, lm := range legacy.Machines {
		byName[lm.User+"/"+lm.Name] = lm.Status
	}
	for i := range s.Machines {
		m := &s.Machines[i]
		if m.Denied != "" {
			continue
		}
		if st := byName[m.User+"/"+m.Name]; st != "" && st != "active" {
			m.Denied = DenyByAdmin
			changed = true
		}
	}
	for _, g := range legacy.Grants {
		s.Relations = append(s.Relations, Relation{
			Subject: g.Subject, Target: g.Target, Allow: true, ByAdmin: true,
		})
		changed = true
	}
	return changed
}

// Save writes the state file atomically.
func (s *State) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *State) saveLocked() error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode state: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("failed to write state file %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("failed to replace state file %s: %w", s.path, err)
	}
	return nil
}

// Snapshot returns a copy of all users and machines.
func (s *State) Snapshot() ([]User, []Machine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]User(nil), s.Users...), append([]Machine(nil), s.Machines...)
}

// SetDenied denies the machine, or every machine of the user when
// machine is empty. who is DenyByUser or DenyByAdmin.
func (s *State) SetDenied(user, machine, who string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if machine == "" {
		if s.findUserLocked(user) == nil {
			return fmt.Errorf("user %s not found", user)
		}
		for i := range s.Machines {
			if s.Machines[i].User == user {
				s.Machines[i].Denied = who
			}
		}
		return s.saveLocked()
	}
	m := s.findMachineLocked(user, machine)
	if m == nil {
		return fmt.Errorf("machine %s/%s not found", user, machine)
	}
	m.Denied = who
	return s.saveLocked()
}

// ClearDenied allows the machine again, or every machine of the user
// when machine is empty. A non admin caller may clear only user denies
// and a bulk clear skips machines the admin denied.
func (s *State) ClearDenied(user, machine string, byAdmin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if machine == "" {
		if s.findUserLocked(user) == nil {
			return fmt.Errorf("user %s not found", user)
		}
		for i := range s.Machines {
			m := &s.Machines[i]
			if m.User == user && (byAdmin || m.Denied != DenyByAdmin) {
				m.Denied = ""
			}
		}
		return s.saveLocked()
	}
	m := s.findMachineLocked(user, machine)
	if m == nil {
		return fmt.Errorf("machine %s/%s not found", user, machine)
	}
	if m.Denied == DenyByAdmin && !byAdmin {
		return fmt.Errorf("machine %s/%s is denied by the admin, ask the admin", user, machine)
	}
	m.Denied = ""
	return s.saveLocked()
}

// OpenRelation records that subject may actively call target. Only the
// admin may open a relation. Opening clears every deny record on the
// pair first and replaces an earlier record in the same direction, so
// the opposite direction keeps its own record.
func (s *State) OpenRelation(subject, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.Relations[:0:0]
	for _, r := range s.Relations {
		deny := !r.Allow && relPairMatch(r, subject, target)
		sameDir := r.Allow && r.Subject == subject && r.Target == target
		if deny || sameDir {
			continue
		}
		out = append(out, r)
	}
	s.Relations = append(out, Relation{Subject: subject, Target: target, Allow: true, ByAdmin: true})
	return s.saveLocked()
}

// BlacklistRelation records a mutual deny for the pair of subject and
// target. The records carry the caller source so a user blacklist can
// be lifted by the user and an admin deny only by the admin.
func (s *State) BlacklistRelation(subject, target string, byAdmin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Relations = append(s.Relations,
		Relation{Subject: subject, Target: target, Allow: false, ByAdmin: byAdmin},
		Relation{Subject: target, Target: subject, Allow: false, ByAdmin: byAdmin},
	)
	return s.saveLocked()
}

// LiftRelation removes deny records on the pair. A non admin caller
// removes only the records the user set, and lifting is allowed only
// when at least one removable record exists.
func (s *State) LiftRelation(subject, target string, byAdmin bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.Relations[:0:0]
	removed := 0
	for _, r := range s.Relations {
		if r.Allow || !relPairMatch(r, subject, target) {
			out = append(out, r)
			continue
		}
		if !byAdmin && r.ByAdmin {
			out = append(out, r)
			continue
		}
		removed++
	}
	if removed == 0 {
		return fmt.Errorf("no removable deny between %s and %s", subject, target)
	}
	s.Relations = out
	return s.saveLocked()
}

// CanCall reports whether user's machine may actively call the target
// machine. The most specific record wins and an explicit deny beats an
// allow of the same scope. Pairs without a record default to allow
// inside one user and to deny across users.
func (s *State) CanCall(srcUser, srcMachine, dstUser, dstMachine string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	best := -1
	allow := false
	for _, r := range s.Relations {
		match := relPoints(r, srcUser, srcMachine, dstUser, dstMachine)
		if !match && !r.Allow {
			match = relPoints(r, dstUser, dstMachine, srcUser, srcMachine)
		}
		if !match {
			continue
		}
		score := relScore(r)
		if score > best || (score == best && !r.Allow) {
			best = score
			allow = r.Allow
		}
	}
	if best >= 0 {
		return allow
	}
	return srcUser == dstUser
}

// relScore grades how specific a record is. A machine name on a side is
// more specific than a bare user name, so machine level records win
// over user level records.
func relScore(r Relation) int {
	score := 0
	if strings.Contains(r.Subject, "/") {
		score++
	}
	if strings.Contains(r.Target, "/") {
		score++
	}
	return score
}

// relPairMatch reports whether the record addresses the unordered pair,
// whatever its direction and allow flag.
func relPairMatch(r Relation, subject, target string) bool {
	return (r.Subject == subject && r.Target == target) ||
		(r.Subject == target && r.Target == subject)
}

// relPoints reports whether the record addresses the pair from the
// subject side toward the target side, where a bare user name covers
// every machine of that user.
func relPoints(r Relation, subUser, subMachine, tgtUser, tgtMachine string) bool {
	subOK := r.Subject == subUser || r.Subject == subUser+"/"+subMachine
	tgtOK := r.Target == tgtUser || r.Target == tgtUser+"/"+tgtMachine
	return subOK && tgtOK
}

// UserState derives the authorization state of a user from its
// machines: authorized when every machine is allowed, deny when none is
// and partial otherwise. A user without machines shows deny.
func UserState(machines []Machine, user string) string {
	total, allowed := 0, 0
	for _, m := range machines {
		if m.User != user {
			continue
		}
		total++
		if m.Allowed() {
			allowed++
		}
	}
	if allowed == 0 {
		return "deny"
	}
	if allowed == total {
		return "authorized"
	}
	return "partial"
}

func (s *State) findUserLocked(name string) *User {
	for i := range s.Users {
		if s.Users[i].Name == name {
			return &s.Users[i]
		}
	}
	return nil
}

func (s *State) findMachineLocked(user, name string) *Machine {
	for i := range s.Machines {
		if s.Machines[i].User == user && s.Machines[i].Name == name {
			return &s.Machines[i]
		}
	}
	return nil
}

// GetUser returns a copy of the named user.
func (s *State) GetUser(name string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.findUserLocked(name)
	if u == nil {
		return User{}, false
	}
	return *u, true
}

// GetMachine returns a copy of the named machine.
func (s *State) GetMachine(user, machine string) (Machine, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.findMachineLocked(user, machine)
	if m == nil {
		return Machine{}, false
	}
	return *m, true
}

// FindMachineByPublic returns the machine holding the public key.
func (s *State) FindMachineByPublic(public string) (Machine, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Machines {
		if s.Machines[i].Public == public {
			return s.Machines[i], true
		}
	}
	return Machine{}, false
}

// FindMachineByIP returns the machine bound to the VPN address.
func (s *State) FindMachineByIP(ip string) (Machine, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Machines {
		if s.Machines[i].VPNIP == ip {
			return s.Machines[i], true
		}
	}
	return Machine{}, false
}

// AllowedMachines returns a copy of all machines that may use the
// network.
func (s *State) AllowedMachines() []Machine {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Machine, 0, len(s.Machines))
	for _, m := range s.Machines {
		if m.Allowed() {
			out = append(out, m)
		}
	}
	return out
}

// Touch records machine activity for the online flag.
func (s *State) Touch(user, machine string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.findMachineLocked(user, machine); m != nil {
		m.LastSeen = time.Now()
	}
}

// Register records a joining machine and creates the user on first
// join. Known machines keep their deny state across rejoins.
func (s *State) Register(user, machine, public, fingerprint string, salt, verifier []byte, desired int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.findUserLocked(user)
	if u == nil {
		if len(salt) == 0 || len(verifier) == 0 {
			return fmt.Errorf("new user %s must send salt and verifier", user)
		}
		s.Users = append(s.Users, User{
			Name: user, Salt: base64.StdEncoding.EncodeToString(salt),
			Verifier: base64.StdEncoding.EncodeToString(verifier),
			JoinedAt: time.Now(),
		})
		s.Machines = append(s.Machines, Machine{
			User: user, Name: machine, Public: public, Fingerprint: fingerprint,
			DesiredIP: desired, LastSeen: time.Now(), JoinedAt: time.Now(),
		})
		return s.saveLocked()
	}
	for i := range s.Machines {
		m := &s.Machines[i]
		if m.Public != public {
			continue
		}
		if m.Name != machine {
			if s.machineNameUsedLocked(user, machine, public) {
				return fmt.Errorf("machine name %s/%s already used by another key", user, machine)
			}
			m.Name = machine
		}
		if desired != 0 {
			m.DesiredIP = desired
		}
		m.LastSeen = time.Now()
		return s.saveLocked()
	}
	if s.machineNameUsedLocked(user, machine, public) {
		return fmt.Errorf("machine name %s/%s already used by another key", user, machine)
	}
	s.Machines = append(s.Machines, Machine{
		User: user, Name: machine, Public: public, Fingerprint: fingerprint,
		DesiredIP: desired, LastSeen: time.Now(), JoinedAt: time.Now(),
	})
	return s.saveLocked()
}

func (s *State) machineNameUsedLocked(user, machine, public string) bool {
	for _, m := range s.Machines {
		if m.User == user && m.Name == machine && m.Public != public {
			return true
		}
	}
	return false
}

// SetVerifier stores the password verifier for an existing user.
func (s *State) SetVerifier(name string, salt, verifier []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.findUserLocked(name)
	if u == nil {
		return fmt.Errorf("user %s not found", name)
	}
	u.Salt = base64.StdEncoding.EncodeToString(salt)
	u.Verifier = base64.StdEncoding.EncodeToString(verifier)
	return s.saveLocked()
}

// SetMachineIP binds the allocated IP to the machine.
func (s *State) SetMachineIP(user, machine, ip string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.findMachineLocked(user, machine)
	if m == nil {
		return fmt.Errorf("machine %s/%s not found", user, machine)
	}
	m.VPNIP = ip
	return s.saveLocked()
}

// AllocateIP returns the desired host address when free, otherwise the
// lowest free address in subnet from .2 up. Desired is a host number
// from 2 to 254, or 0 for automatic allocation.
func (s *State) AllocateIP(subnet string, desired int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefix, err := netip.ParsePrefix(subnet)
	if err != nil {
		return "", fmt.Errorf("bad subnet %q: %w", subnet, err)
	}
	used := make(map[string]string, len(s.Machines))
	for _, m := range s.Machines {
		if m.VPNIP != "" {
			used[m.VPNIP] = m.User + "/" + m.Name
		}
	}
	serverIP := prefix.Addr().Next()
	if desired != 0 {
		if desired < 2 || desired > 254 {
			return "", fmt.Errorf("desired ip %d out of range 2 to 254", desired)
		}
		base := prefix.Addr().As4()
		addr := netip.AddrFrom4([4]byte{base[0], base[1], base[2], byte(desired)})
		if !prefix.Contains(addr) || addr == serverIP {
			return "", fmt.Errorf("desired ip %v is not usable in %s", addr, subnet)
		}
		if owner, taken := used[addr.String()]; taken {
			return "", fmt.Errorf("ip %s already used by %s", addr, owner)
		}
		return addr.String(), nil
	}
	for addr := serverIP.Next(); prefix.Contains(addr); addr = addr.Next() {
		if addr == serverIP || used[addr.String()] != "" {
			continue
		}
		return addr.String(), nil
	}
	return "", fmt.Errorf("subnet %s has no free address", subnet)
}

// EnsureAdmin keeps the admin user present. The salt and verifier are
// stored only when the admin user is created, so admin machines can
// register with password proof.
func (s *State) EnsureAdmin(name string, salt, verifier []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.findUserLocked(name)
	if u == nil {
		s.Users = append(s.Users, User{
			Name:     name,
			Salt:     base64.StdEncoding.EncodeToString(salt),
			Verifier: base64.StdEncoding.EncodeToString(verifier),
			JoinedAt: time.Now(),
		})
		return s.saveLocked()
	}
	return nil
}
