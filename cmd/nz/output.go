package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"nz/internal/state"
)

const colorRedSoft = "\x1b[38;2;237;135;150m"

func statusColor(s string) string {
	switch s {
	case "local":
		return colorBlue
	case "allow", "online", "authorized":
		return colorGreen
	case "partial", "unknown":
		return colorYellow
	case "deny", "offline":
		return colorRedSoft
	default:
		return colorReset
	}
}

// machinePermission maps the machine deny state to the words shown in
// the permission column.
func machinePermission(m state.Machine) string {
	if m.Allowed() {
		return "allow"
	}
	return "deny"
}

// deviceStatus derives the device column from the online flag the
// server computed on its own clock.
func deviceStatus(m state.MachineView) string {
	if m.Self {
		return "local"
	}
	if m.Online {
		return "online"
	}
	if m.LastSeen.IsZero() {
		return "unknown"
	}
	return "offline"
}

func printUserTable(users []state.User, machines []state.MachineView) {
	plain := make([]state.Machine, 0, len(machines))
	for _, m := range machines {
		plain = append(plain, m.Machine)
	}
	type group struct {
		user     string
		status   string
		machines []state.MachineView
	}
	groups := make([]group, 0, len(users))
	for _, u := range users {
		list := make([]state.MachineView, 0)
		for _, m := range machines {
			if m.User == u.Name {
				list = append(list, m)
			}
		}
		groups = append(groups, group{user: u.Name, status: state.UserState(plain, u.Name), machines: list})
	}

	fmt.Println()
	overview := make([][]string, 0, len(groups))
	for _, g := range groups {
		overview = append(overview, []string{g.user, fmt.Sprintf("%d", len(g.machines)), g.status})
	}
	printTable([]string{"User", "Machines", "State"}, overview, func(rowIdx, colIdx int, _ string) string {
		if colIdx == 2 {
			return statusColor(overview[rowIdx][2])
		}
		return colorReset
	})

	for _, g := range groups {
		fmt.Printf("\n%s%s%s\n", colorBold, g.user, colorReset)
		if len(g.machines) == 0 {
			fmt.Println("  no machines")
			continue
		}
		header := []string{"Machine", "VPN IP", "Permission", "Status", "Key", "Last Seen"}
		rows := make([][]string, 0, len(g.machines))
		for _, m := range g.machines {
			rows = append(rows, []string{
				m.Name, dash(m.VPNIP), machinePermission(m.Machine), deviceStatus(m), dash(m.Fingerprint),
				formatSeen(m.LastSeen),
			})
		}
		printTable(header, rows, func(rowIdx, colIdx int, _ string) string {
			if colIdx == 2 || colIdx == 3 {
				return statusColor(rows[rowIdx][colIdx])
			}
			return colorReset
		})
	}
	fmt.Println()
}

func printTable(header []string, rows [][]string, color func(rowIdx, colIdx int, value string) string) {
	widths := columnWidths(header, rows)
	fmt.Println(rule(widths, "┌", "┬", "┐", "─"))
	fmt.Println(coloredRow(header, widths, func(int, string) string { return colorBlue }))
	fmt.Println(rule(widths, "├", "┼", "┤", "─"))
	for i, r := range rows {
		fmt.Println(coloredRow(r, widths, func(colIdx int, value string) string {
			return color(i, colIdx, value)
		}))
	}
	fmt.Println(rule(widths, "└", "┴", "┘", "─"))
}

func coloredRow(cells []string, widths []int, color func(colIdx int, value string) string) string {
	parts := make([]string, len(cells))
	for i, c := range cells {
		pad := max(widths[i]-runewidth.StringWidth(c), 0)
		parts[i] = " " + color(i, c) + c + strings.Repeat(" ", pad) + colorReset + " "
	}
	return "│" + strings.Join(parts, "│") + "│"
}

func rule(widths []int, left, mid, right, fill string) string {
	parts := make([]string, len(widths))
	for i, w := range widths {
		parts[i] = strings.Repeat(fill, w+2)
	}
	return left + strings.Join(parts, mid) + right
}

func columnWidths(header []string, rows [][]string) []int {
	widths := make([]int, len(header))
	for i, h := range header {
		widths[i] = runewidth.StringWidth(h)
	}
	for _, r := range rows {
		for i, c := range r {
			widths[i] = max(widths[i], runewidth.StringWidth(c))
		}
	}
	return widths
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func formatSeen(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("01-02 15:04")
}
