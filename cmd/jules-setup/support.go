package main

import "github.com/Jules-Solutions/jules-installer/internal/support"

// The support setup ("support") and its removal ("support-entfernen") run in the elevated phase
// (internal/support).
func init() {
	machineTasks = append(machineTasks, support.Setup{}, support.Removal{})
}
