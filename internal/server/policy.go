package server

import (
	"encoding/base64"
	"fmt"

	"nz/internal/state"
)

// AllowRelay reports whether src may send traffic to dst over relay.
// The server machine may reach everyone as the network gateway, and
// machines reach the server through their relations like any target.
func (s *Server) AllowRelay(src, dst state.Machine) bool {
	if s.isServerMachine(src) {
		return true
	}
	return s.st.CanCall(src.User, src.Name, dst.User, dst.Name)
}

// AllowP2P reports whether the pair may connect directly.
// A one-way allowance forces relay so the weaker side never learns addresses.
func (s *Server) AllowP2P(a, b state.Machine) bool {
	return s.AllowRelay(a, b) && s.AllowRelay(b, a)
}

// AllowAddressExchange reports whether real addresses may be shared for the pair.
func (s *Server) AllowAddressExchange(a, b state.Machine) bool {
	return s.AllowP2P(a, b)
}

// ServerMachine returns the pseudo machine entry for the server itself.
func (s *Server) ServerMachine() state.Machine {
	return state.Machine{User: s.adminName(), Name: "server"}
}

// isServerMachine reports whether the entry is the server itself.
func (s *Server) isServerMachine(m state.Machine) bool {
	return m.Name == "server" && m.User == s.adminName()
}

func (s *Server) adminName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Admin.Name
}

func decodeB64(s string) ([]byte, error) {
	if s == "" {
		return nil, fmt.Errorf("empty value")
	}
	return base64.StdEncoding.DecodeString(s)
}
