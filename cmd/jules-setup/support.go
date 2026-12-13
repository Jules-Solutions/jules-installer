package main

import "github.com/Jules-Solutions/jules-installer/internal/support"

// The support setup ("support") runs in the elevated phase (internal/support).
func init() {
	machineTasks = append(machineTasks, support.Setup{})
}
