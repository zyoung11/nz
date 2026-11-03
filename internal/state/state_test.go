package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRegisterKeepsDesiredIP(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Register("u", "m", "pub", "fp", []byte("s"), []byte("v"), 7); err != nil {
		t.Fatal(err)
	}
	m, ok := st.GetMachine("u", "m")
	if !ok || m.DesiredIP != 7 {
		t.Fatalf("desired = %d, want 7", m.DesiredIP)
	}
	if !m.Allowed() {
		t.Fatalf("fresh machine must start allowed")
	}
}

func TestCanCallDefaults(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !st.CanCall("u", "a", "u", "b") {
		t.Error("same user machines must call each other by default")
	}
	if st.CanCall("u", "a", "v", "b") {
		t.Error("cross user pairs must deny by default")
	}
}

func TestCanCallDenyWins(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.OpenRelation("u/a", "v/b"); err != nil {
		t.Fatal(err)
	}
	if !st.CanCall("u", "a", "v", "b") {
		t.Fatal("opened relation must allow the call")
	}
	if err := st.BlacklistRelation("u/a", "v/b", false); err != nil {
		t.Fatal(err)
	}
	if st.CanCall("u", "a", "v", "b") {
		t.Error("user blacklist must win over the open relation")
	}
	if st.CanCall("v", "b", "u", "a") {
		t.Error("blacklist must close both directions")
	}
	if err := st.LiftRelation("u/a", "v/b", false); err != nil {
		t.Fatal(err)
	}
	if !st.CanCall("u", "a", "v", "b") {
		t.Error("lifting the blacklist must revive the open relation")
	}
}

func TestCanCallOneWayForcesRelay(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.OpenRelation("u/a", "v/b"); err != nil {
		t.Fatal(err)
	}
	if st.CanCall("v", "b", "u", "a") {
		t.Error("an open relation must stay one way")
	}
}

func TestCanCallSpecificity(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BlacklistRelation("u", "v/b", true); err != nil {
		t.Fatal(err)
	}
	if st.CanCall("u", "a", "v", "b") {
		t.Error("user level deny must close every machine")
	}
	if err := st.OpenRelation("u/a", "v/b"); err != nil {
		t.Fatal(err)
	}
	if !st.CanCall("u", "a", "v", "b") {
		t.Error("machine level allow must win over a user level deny")
	}
	if st.CanCall("u", "c", "v", "b") {
		t.Error("the user level deny must keep covering sibling machines")
	}
}

func TestClearDeniedRespectsAdmin(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Register("u", "m", "pub", "fp", []byte("s"), []byte("v"), 0); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDenied("u", "m", DenyByAdmin); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearDenied("u", "m", false); err == nil {
		t.Error("a user must not lift an admin deny")
	}
	if err := st.ClearDenied("u", "m", true); err != nil {
		t.Errorf("the admin must lift its own deny: %v", err)
	}
	if err := st.SetDenied("u", "m", DenyByUser); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearDenied("u", "m", false); err != nil {
		t.Errorf("a user must lift its own deny: %v", err)
	}
}

func TestUserState(t *testing.T) {
	machines := []Machine{
		{User: "u", Name: "a"},
		{User: "u", Name: "b"},
	}
	if got := UserState(machines, "u"); got != "authorized" {
		t.Errorf("all allowed = %q, want authorized", got)
	}
	machines[1].Denied = DenyByUser
	if got := UserState(machines, "u"); got != "partial" {
		t.Errorf("mixed = %q, want partial", got)
	}
	machines[0].Denied = DenyByAdmin
	if got := UserState(machines, "u"); got != "deny" {
		t.Errorf("all denied = %q, want deny", got)
	}
	if got := UserState(machines, "ghost"); got != "deny" {
		t.Errorf("no machines = %q, want deny", got)
	}
}

func TestMigrateLegacyState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	legacy := map[string]any{
		"users":    []map[string]any{{"name": "u", "salt": "s", "verifier": "v", "status": "active"}},
		"machines": []map[string]any{
			{"user": "u", "name": "a", "status": "active"},
			{"user": "u", "name": "b", "status": "blocked"},
		},
		"grants": []map[string]any{{"subject": "u/a", "target": "v/c"}},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := st.GetMachine("u", "a")
	if !a.Allowed() {
		t.Error("active machine must stay allowed")
	}
	b, _ := st.GetMachine("u", "b")
	if b.Denied != DenyByAdmin {
		t.Errorf("blocked machine denied = %q, want %q", b.Denied, DenyByAdmin)
	}
	if !st.CanCall("u", "a", "v", "c") {
		t.Error("legacy grant must become an open relation")
	}
}
