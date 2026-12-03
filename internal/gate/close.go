package gate

// CloseOrder is the order in which the gate ends access: on "fertig", her
// Sperren or Trennen, a deaf watch, an unreachable helper and at every
// re-assert of "zu".
//
// Measured in prototype row P8 (support-gate.md r5, States, "Trennen"):
// the block rule ON cuts live sessions and refuses new ones within about
// 2 s; ending jules-support's processes takes about 1 s and also takes
// orphans; then sshd stopped; then a second sweep of the processes. Stopping
// sshd alone ends nothing. Each step has its own deadline, and a hung step
// never holds the next one back (the engine's closeStep, GuardClose).
var CloseOrder = []ActionKind{ActBlockOn, ActEndSupportProcesses, ActSshdStop, ActSweep}

// OpenOrder is the order in which the gate opens access: sshd first, so the
// port answers by the time the block rule lets Jules reach it.
var OpenOrder = []ActionKind{ActSshdStart, ActBlockOff}

// isCloseStep reports whether an effect is one of CloseOrder's steps.
func isCloseStep(k ActionKind) bool { return contains(CloseOrder, k) }

// isOpenStep reports whether an effect is one of OpenOrder's steps.
func isOpenStep(k ActionKind) bool { return contains(OpenOrder, k) }

func closeActions() []Action { return kinds(CloseOrder) }

func openActions() []Action { return kinds(OpenOrder) }

func kinds(ks []ActionKind) []Action {
	out := make([]Action, 0, len(ks))
	for _, k := range ks {
		out = append(out, Action{Kind: k})
	}
	return out
}
